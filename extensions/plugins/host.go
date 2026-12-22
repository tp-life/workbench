package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

var (
	kvKeyRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	extIDRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,96}$`)
	linkTabRe = regexp.MustCompile(`^[A-Za-z0-9._:/-]{0,200}$`)
)

type ctxKey struct{}

func pluginFrom(r *http.Request) *Plugin {
	p, _ := r.Context().Value(ctxKey{}).(*Plugin)
	return p
}

// urlParam returns a chi route parameter after percent-decoding (browsers send encodeURIComponent,
// e.g. %3A for ":" in KV keys like "y:<device>:<year>" or task IDs "plugin:<id>:<uuid>", and chi
// leaves params raw whenever r.URL.RawPath is set).
func urlParam(r *http.Request, name string) (string, error) {
	v, err := url.PathUnescape(chi.URLParam(r, name))
	if err != nil {
		return "", errors.New("路径参数编码不合法")
	}
	return v, nil
}

// hostGuard loads the plugin for every host API call: it must exist and be enabled.
func (m *Module) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := urlParam(r, "id")
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		p, err := m.st.GetPlugin(id)
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("插件不存在"))
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if !p.Enabled {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("插件已停用"))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// need wraps h so it only runs when every perm is granted.
func need(h http.HandlerFunc, perms ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := pluginFrom(r)
		for _, perm := range perms {
			if !p.HasPerm(perm) {
				httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限", perm))
				return
			}
		}
		h(w, r)
	}
}

func (m *Module) mountHost(r chi.Router) {
	r.Use(m.hostGuard)
	r.Get("/settings", m.hostSettings)

	r.Get("/kv", need(m.hostKVList, PermStorage))
	r.Get("/kv/{key}", need(m.hostKVGet, PermStorage))
	r.Put("/kv/{key}", need(m.hostKVPut, PermStorage))
	r.Delete("/kv/{key}", need(m.hostKVDelete, PermStorage))

	r.Post("/fetch", m.hostFetch)
	r.Post("/fetch/stream", m.hostFetchStream)

	r.Post("/notify", need(m.hostNotify, PermNotify))
	r.Post("/tasks", need(m.hostTaskStart, PermTasks))
	r.Patch("/tasks/{taskId}", need(m.hostTaskUpdate, PermTasks))
	r.Post("/activity", need(m.hostActivity, PermActivity))

	r.Post("/ai/complete", need(m.hostAI, PermAIInvoke))

	r.Get("/capabilities", m.hostCapabilitiesList)
	r.Post("/capabilities/call", m.hostPluginCapabilityCall)

	for _, rt := range m.hostRoutes {
		r.Method(rt.Method, rt.Pattern, need(rt.Handler, rt.Perms...))
	}
}

// HostRoute is a host API route contributed by the host distribution (e.g. routes into its own
// modules), mounted under /api/plugin-host/v1/{id} after the plugin guard. Handlers read the
// calling plugin with PluginFrom.
type HostRoute struct {
	Method  string
	Pattern string
	// Perms must all be granted to the plugin.
	Perms   []string
	Handler http.HandlerFunc
	// PluginsOnly keeps the route off the dynamic connector host API.
	PluginsOnly bool
}

// AddHostRoutes registers host API routes; call before the router is mounted.
func (m *Module) AddHostRoutes(rs ...HostRoute) { m.hostRoutes = append(m.hostRoutes, rs...) }

// PluginFrom returns the calling plugin inside a host API handler.
func PluginFrom(r *http.Request) *Plugin { return pluginFrom(r) }

// URLParam returns a percent-decoded chi route parameter.
func URLParam(r *http.Request, name string) (string, error) { return urlParam(r, name) }

// ValidExternalID reports whether id is an acceptable external item / record ID.
func ValidExternalID(id string) bool { return extIDRe.MatchString(id) }

// Decode reads a size-limited JSON request body into v.
func Decode(w http.ResponseWriter, r *http.Request, v any) error { return decode(w, r, v) }

// Clip trims s to at most n runes.
func Clip(s string, n int) string { return clip(s, n) }

// ---------------------------------------------------------------- forwarding to host handlers

// Forward re-dispatches the request to the host API router at path (same session, so the builtin
// handler's validation, sync hooks and change events apply unchanged).
func (m *Module) Forward(w http.ResponseWriter, r *http.Request, method, path string, query url.Values) {
	if m.api == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("宿主接口未就绪"))
		return
	}
	req := r.Clone(context.WithValue(r.Context(), chi.RouteCtxKey, nil))
	req.Method = method
	req.URL = &url.URL{Path: path, RawQuery: query.Encode()}
	req.RequestURI = ""
	if method == http.MethodGet || method == http.MethodDelete {
		req.Body, req.ContentLength = http.NoBody, 0
	}
	m.api.ServeHTTP(w, req)
}

// ---------------------------------------------------------------- settings & KV

func (m *Module) hostSettings(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	mf, err := ParseManifest(p.Manifest)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	vals, _ := m.settingValues(p, mf, true)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"values": vals})
}

func validKey(w http.ResponseWriter, key string) bool {
	if !kvKeyRe.MatchString(key) || strings.HasPrefix(key, "__") {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("键名不合法（1–128 个字母、数字或 ._:-，且不能以 __ 开头）"))
		return false
	}
	return true
}

func (m *Module) hostKVList(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	list, err := m.st.ListPluginKV(p.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := []PluginKV{}
	for _, kv := range list {
		if strings.HasPrefix(kv.Key, "__") || (kv.Secret && !p.HasPerm(PermStorageSecret)) {
			continue
		}
		out = append(out, kv)
	}
	synced, local, _ := m.st.PluginKVUsage(p.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":      out,
		"used_bytes": synced, "quota_bytes": PluginKVMaxTotalBytes,
		"local_used_bytes": local, "local_quota_bytes": PluginKVMaxLocalTotalBytes,
	})
}

func (m *Module) hostKVGet(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	kv, err := m.st.GetPluginKV(p.ID, key)
	if errors.Is(err, ErrNotFound) || (err == nil && kv.Secret && !p.HasPerm(PermStorageSecret)) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "value": nil, "exists": false})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "value": kv.Value, "exists": true, "secret": kv.Secret, "local_only": kv.LocalOnly})
}

func (m *Module) hostKVPut(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	var in struct {
		Value     json.RawMessage `json:"value"`
		Secret    bool            `json:"secret"`
		LocalOnly bool            `json:"local_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, PluginKVMaxLocalValueBytes+4096)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusRequestEntityTooLarge, ErrPluginKVTooLarge)
		return
	}
	if in.Secret && !p.HasPerm(PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限", PermStorageSecret))
		return
	}
	if err := m.st.SetPluginKV(p.ID, key, in.Value, in.Secret, in.LocalOnly); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrPluginKVQuota) || errors.Is(err, ErrPluginKVTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.kvChanged(r, p.ID, []string{key})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) hostKVDelete(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	if err := m.st.DeletePluginKV(p.ID, key); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.kvChanged(r, p.ID, []string{key})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- fetch proxy

func (m *Module) hostFetch(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	if len(p.GrantedHosts) == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("插件未声明或未获授权任何 host_permissions"))
		return
	}
	var in FetchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, fetchMaxReqBody*2)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	f := &fetcher{hosts: p.GrantedHosts, allowLocal: p.AllowLocalNetwork, proxy: m.ProxyResolver, transport: m.FetchTransport}
	resp, err := f.do(r.Context(), in)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// Streaming fetch (ctx.net.fetch): the upstream status/URL/headers travel in X-Plugin-Fetch-*
// response headers and the body is streamed through unchanged, so the SDK can hand the plugin a
// standard Response. A response without X-Plugin-Fetch-Status is a host error (JSON {error}).
const (
	hdrFetchMeta    = "X-Plugin-Fetch"         // request: URL-encoded JSON {url, method, headers, timeout_ms}
	hdrFetchStatus  = "X-Plugin-Fetch-Status"  // response: upstream status code
	hdrFetchURL     = "X-Plugin-Fetch-Url"     // response: final URL after redirects
	hdrFetchHeaders = "X-Plugin-Fetch-Headers" // response: base64(JSON [[name, value], …])
)

func (m *Module) fetchError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if errors.Is(err, ErrBlockedAddress) || strings.Contains(err.Error(), "白名单") {
		code = http.StatusForbidden
	}
	httpx.WriteErr(w, code, err)
}

func (m *Module) hostFetchStream(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	if len(p.GrantedHosts) == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("插件未声明或未获授权任何 host_permissions"))
		return
	}
	var meta struct {
		URL       string            `json:"url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		TimeoutMs int               `json:"timeout_ms"`
	}
	rawMeta, err := url.PathUnescape(r.Header.Get(hdrFetchMeta))
	if err == nil {
		err = json.Unmarshal([]byte(rawMeta), &meta)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("%s 请求头格式错误", hdrFetchMeta))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, fetchMaxRawReqBody))
	if err != nil {
		httpx.WriteErr(w, http.StatusRequestEntityTooLarge, errors.New("请求体超过 32 MB 上限"))
		return
	}
	f := &fetcher{hosts: p.GrantedHosts, allowLocal: p.AllowLocalNetwork, proxy: m.ProxyResolver, transport: m.FetchTransport}
	pr, err := f.prepare(r.Context(), meta.URL, meta.Method, meta.Headers, body, meta.TimeoutMs)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	resp, release, err := f.open(r.Context(), pr)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	defer release()
	pairs := [][2]string{}
	for k, vs := range responseHeaders(resp) {
		for _, v := range vs {
			pairs = append(pairs, [2]string{strings.ToLower(k), v})
		}
	}
	enc, _ := json.Marshal(pairs)
	h := w.Header()
	h.Set(hdrFetchStatus, strconv.Itoa(resp.StatusCode))
	h.Set(hdrFetchURL, resp.Request.URL.String())
	h.Set(hdrFetchHeaders, base64.StdEncoding.EncodeToString(enc))
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.WriteHeader(http.StatusOK)
	// Flush every chunk so event streams and long polls reach the plugin as they arrive.
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			return
		}
	}
}

// ---------------------------------------------------------------- notify / tasks / activity

type feedInput struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	Tab      string `json:"tab"`
	Ref      string `json:"ref"`
}

func (in *feedInput) normalize() error {
	if in.Title == "" {
		in.Title = in.Summary
	}
	in.Title = clip(strings.TrimSpace(in.Title), 200)
	in.Detail = clip(strings.TrimSpace(in.Detail), 2000)
	if in.Title == "" {
		return errors.New("缺少标题")
	}
	switch in.Severity {
	case events.SeverityInfo, events.SeverityOK, events.SeverityWarn, events.SeverityError:
	default:
		in.Severity = events.SeverityInfo
	}
	if !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		return errors.New("tab / ref 不合法")
	}
	return nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (m *Module) feed(w http.ResponseWriter, r *http.Request, typ string, popup bool) {
	p := pluginFrom(r)
	var in feedInput
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := in.normalize(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.Events.Publish(events.Event{
		Type: typ, Source: p.ID, Severity: in.Severity, Summary: p.Name + "：" + in.Title, Detail: in.Detail,
		Link:    &events.Link{Module: p.ID, Tab: in.Tab, Ref: in.Ref},
		Payload: events.PluginChange{ID: p.ID, Popup: popup},
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) hostNotify(w http.ResponseWriter, r *http.Request) {
	m.feed(w, r, events.TypePluginNotify, true)
}

func (m *Module) hostActivity(w http.ResponseWriter, r *http.Request) {
	m.feed(w, r, events.TypePluginActivity, false)
}

func (m *Module) hostTaskStart(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	var in struct {
		Title string `json:"title"`
		Stage string `json:"stage"`
		Tab   string `json:"tab"`
		Ref   string `json:"ref"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.Title = clip(strings.TrimSpace(in.Title), 120)
	if in.Title == "" || !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("任务标题或链接不合法"))
		return
	}
	m.mu.Lock()
	running := 0
	for _, t := range m.tasks {
		if t.plugin == p.ID {
			running++
		}
	}
	m.mu.Unlock()
	if running >= 20 {
		httpx.WriteErr(w, http.StatusTooManyRequests, errors.New("插件运行中的任务过多"))
		return
	}
	t := events.Task{
		ID: "plugin:" + p.ID + ":" + uuid.NewString()[:8], Kind: "plugin", Module: p.ID, Title: in.Title,
		Status: "running", Stage: clip(in.Stage, 120), Link: &events.Link{Module: p.ID, Tab: in.Tab, Ref: in.Ref}, StartedAt: time.Now(),
	}
	m.mu.Lock()
	m.tasks[t.ID] = &pluginTask{plugin: p.ID, task: t, beat: time.Now()}
	m.mu.Unlock()
	m.Events.Publish(events.TaskEvent(t, true))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": t.ID})
}

func (m *Module) hostTaskUpdate(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	var in struct {
		Status  string `json:"status"`
		Stage   string `json:"stage"`
		Message string `json:"message"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	id, err := urlParam(r, "taskId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	pt := m.tasks[id]
	if pt == nil || pt.plugin != p.ID {
		m.mu.Unlock()
		httpx.WriteErr(w, http.StatusNotFound, errors.New("任务不存在或已结束"))
		return
	}
	t := pt.task
	if in.Stage != "" {
		t.Stage = clip(in.Stage, 120)
	}
	if in.Message != "" {
		t.Message = clip(in.Message, 500)
	}
	finished := false
	switch in.Status {
	case "", "running":
	case "success", "error", "cancelled":
		t.Status, finished = in.Status, true
		now := time.Now()
		t.FinishedAt = &now
	default:
		m.mu.Unlock()
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("status 只能是 running / success / error / cancelled"))
		return
	}
	if finished {
		delete(m.tasks, id)
	} else {
		pt.task, pt.beat = t, time.Now()
	}
	m.mu.Unlock()
	m.Events.Publish(events.TaskEvent(t, false))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// cancelTasks ends a plugin's running tasks (disable / uninstall / reload).
func (m *Module) cancelTasks(pluginID, reason string) {
	m.mu.Lock()
	var ended []events.Task
	for id, pt := range m.tasks {
		if pt.plugin == pluginID {
			t := pt.task
			now := time.Now()
			t.Status, t.Message, t.FinishedAt = "cancelled", reason, &now
			ended = append(ended, t)
			delete(m.tasks, id)
		}
	}
	m.mu.Unlock()
	for _, t := range ended {
		m.Events.Publish(events.TaskEvent(t, false))
	}
}

// reapTasks cancels tasks whose plugin stopped reporting (closed tab, crashed plugin).
func (m *Module) reapTasks(now time.Time) {
	m.mu.Lock()
	var ended []events.Task
	for id, pt := range m.tasks {
		if now.Sub(pt.beat) > taskHeartbeat {
			t := pt.task
			t.Status, t.Message, t.FinishedAt = "cancelled", "插件长时间未上报进度，已自动结束", &now
			ended = append(ended, t)
			delete(m.tasks, id)
		}
	}
	m.mu.Unlock()
	for _, t := range ended {
		m.Events.Publish(events.TaskEvent(t, false))
	}
}

// ---------------------------------------------------------------- external calendar items

// HandleExternalPut upserts one calendar item the calling plugin projects (externalId route param).
func (m *Module) HandleExternalPut(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	ext, err := urlParam(r, "externalId")
	if err != nil || !extIDRe.MatchString(ext) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("externalId 不合法"))
		return
	}
	var in struct {
		Title     string `json:"title"`
		StartAt   string `json:"start_at"`
		EndAt     string `json:"end_at"`
		AllDay    bool   `json:"all_day"`
		RemindMin *int   `json:"remind_min"`
		Done      bool   `json:"done"`
		Tab       string `json:"tab"`
		Ref       string `json:"ref"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	start, err1 := time.Parse(time.RFC3339, in.StartAt)
	end, err2 := time.Parse(time.RFC3339, in.EndAt)
	if err1 != nil || (in.EndAt != "" && err2 != nil) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("start_at / end_at 必须是 RFC3339 时间"))
		return
	}
	in.Title = clip(strings.TrimSpace(in.Title), 200)
	if in.Title == "" || !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("标题或链接不合法"))
		return
	}
	remind := -1 // no reminder
	if in.RemindMin != nil && *in.RemindMin >= 0 {
		remind = min(*in.RemindMin, 31*24*60)
	}
	it, err := m.st.UpsertExternalItem(ExternalItem{
		PluginID: p.ID, ExternalID: ext, Title: in.Title, StartAt: start, EndAt: end, AllDay: in.AllDay,
		RemindMin: remind, Done: in.Done, LinkTab: in.Tab, LinkRef: in.Ref,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.publishItems(p.ID, "插件日程项更新")
	httpx.WriteJSON(w, http.StatusOK, it)
}

// HandleExternalDelete removes one projected calendar item (externalId route param).
func (m *Module) HandleExternalDelete(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	ext, err := urlParam(r, "externalId")
	if err != nil || !extIDRe.MatchString(ext) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("externalId 不合法"))
		return
	}
	if err := m.st.DeleteExternalItem(p.ID, ext); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.publishItems(p.ID, "插件日程项删除")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) publishItems(pluginID, summary string) {
	if m.Events != nil && m.ExternalItemsEvent != "" {
		m.Events.Publish(events.Event{Type: m.ExternalItemsEvent, Source: pluginID, Summary: summary})
	}
}

// ExternalItems lists calendar items of enabled plugins overlapping [from, to).
func (m *Module) ExternalItems(from, to time.Time) ([]ExternalItem, error) {
	return m.st.ListExternalItems(from, to)
}

// SetExternalItemReminded records that the reminder of an item occurrence fired.
func (m *Module) SetExternalItemReminded(id string, occ time.Time) error {
	return m.st.SetExternalItemReminded(id, occ)
}

// ---------------------------------------------------------------- AI

func (m *Module) hostAI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		System    string       `json:"system"`
		Prompt    string       `json:"prompt"`
		Messages  []ai.Message `json:"messages"`
		MaxTokens int          `json:"max_tokens"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.AI == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("AI 服务不可用"))
		return
	}
	msgs := in.Messages
	if strings.TrimSpace(in.Prompt) != "" {
		msgs = append(msgs, ai.Message{Role: "user", Content: in.Prompt})
	}
	if len(msgs) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少 prompt"))
		return
	}
	for _, msg := range msgs {
		if msg.Role != "user" && msg.Role != "assistant" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("messages.role 只能是 user / assistant"))
			return
		}
	}
	if in.MaxTokens <= 0 || in.MaxTokens > 16000 {
		in.MaxTokens = 4096
	}
	var buf bytes.Buffer
	res, err := m.AI.Stream(r.Context(), ai.Request{System: in.System, Messages: msgs, MaxTokens: in.MaxTokens}, func(s string) { buf.WriteString(s) })
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	text := res.Text
	if text == "" {
		text = buf.String()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"text": text, "model": res.Model})
}

// ---------------------------------------------------------------- capability broker bridge

func (m *Module) hostCapabilitiesList(w http.ResponseWriter, _ *http.Request) {
	if m.Broker == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": []any{}})
		return
	}
	all := m.Broker.ListCapabilities()
	pub := make([]broker.CapabilityStatus, 0, len(all))
	for _, c := range all {
		if c.Visibility != "compiled_only" {
			pub = append(pub, c)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": pub})
}

func (m *Module) hostPluginCapabilityCall(w http.ResponseWriter, r *http.Request) {
	m.handleCapabilityCallAs(w, r, module.KindPlugin)
}

func (m *Module) hostConnectorCapabilityCall(w http.ResponseWriter, r *http.Request) {
	m.handleCapabilityCallAs(w, r, module.KindConnector)
}

func (m *Module) handleCapabilityCallAs(w http.ResponseWriter, r *http.Request, callerKind string) {
	if m.Broker == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("能力总线未就绪"))
		return
	}
	p := pluginFrom(r)
	var in struct {
		Capability string          `json:"capability"`
		Input      json.RawMessage `json:"input"`
		TimeoutMs  int             `json:"timeout_ms,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	timeout := broker.DefaultTimeout
	if in.TimeoutMs > 0 {
		timeout = time.Duration(in.TimeoutMs) * time.Millisecond
		if timeout > broker.MaxTimeout {
			timeout = broker.MaxTimeout
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	res, err := m.Broker.Call(ctx, broker.Caller{
		ID:       p.ID,
		Kind:     callerKind,
		Grants:   p.GrantedPerms,
		Internal: false,
	}, strings.TrimSpace(in.Capability), in.Input)
	if err != nil {
		broker.WriteBrokerError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// ForwardTo returns a host route handler forwarding to the host API at path with the query kept.
func (m *Module) ForwardTo(method, path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { m.Forward(w, r, method, path, r.URL.Query()) }
}
