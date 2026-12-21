// Package core implements the HTTP shell of the Workbench Host Kernel: DNS-rebinding & Origin
// guards, brand-scoped session authentication, white-label metadata endpoints, module & feature
// toggles, unified settings, Tier 2 structured collection endpoints, SSE live stream, and Broker
// mounting.
package core

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/datadir"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/extensions"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduledata"
	"github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/webui"
	"github.com/tp-life/dashbord/pkg/workbench/workspace"
	"golang.org/x/crypto/bcrypt"
)

type BrandInfo struct {
	AppID         string `json:"app_id"`
	AppName       string `json:"app_name"`
	Tagline       string `json:"tagline,omitempty"`
	Version       string `json:"version"`
	SessionCookie string `json:"session_cookie"`
	StoragePrefix string `json:"storage_prefix"`
	SyncPrefix    string `json:"sync_prefix"`
	PrimaryColor  string `json:"primary_color,omitempty"`
	DefaultTheme  string `json:"default_theme"`
	LogoSVG       string `json:"logo_svg,omitempty"`
	Profile       string `json:"profile"`
	AllowExec     bool   `json:"allow_exec"`
	RequireAuth   bool   `json:"require_auth"`
	DataDir       string `json:"-"`
}

type Server struct {
	Brand        BrandInfo
	AllowedHosts []string
	WebFS        fs.FS
	Store        *store.Store
	Bus          *events.Bus
	Broker       *broker.Broker
	Blobs        *moduledata.Service
	Extensions   *extensions.Host
	Workspace    *workspace.Engine
	Modules      []module.Module

	mu           sync.RWMutex
	sessions     map[string]time.Time
	loginFails   map[string][]time.Time
	setupToken   string
	disabledMods map[string]bool
}

const (
	loginRateWindow  = 5 * time.Minute
	loginMaxFailures = 10
)

func New(brand BrandInfo, st *store.Store, bus *events.Bus, brk *broker.Broker, ws *workspace.Engine, mods ...module.Module) *Server {
	ext := extensions.New(st, brk, bus, brand.DataDir)
	ext.AllowPrivateNet = func() bool {
		return brand.Profile != "server" || brand.AllowExec
	}
	s := &Server{
		Brand:        brand,
		Store:        st,
		Bus:          bus,
		Broker:       brk,
		Blobs:        moduledata.New(st, brand.DataDir),
		Extensions:   ext,
		Workspace:    ws,
		Modules:      mods,
		sessions:     make(map[string]time.Time),
		loginFails:   make(map[string][]time.Time),
		disabledMods: make(map[string]bool),
	}
	if raw, ok, _ := st.GetSetting("disabled_modules"); ok && raw != "" {
		var list []string
		if json.Unmarshal([]byte(raw), &list) == nil {
			for _, id := range list {
				s.disabledMods[id] = true
			}
		}
	}
	return s
}

func (s *Server) IsModuleEnabled(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.disabledMods[id]
}

// PrepareSetup generates a one-time setup token when authentication is required (server profile or
// non-loopback listen) and no panel password has been configured yet.
func (s *Server) PrepareSetup() string {
	if !s.Brand.RequireAuth {
		return ""
	}
	hash, ok, _ := s.Store.GetSetting("panel_password_hash")
	if ok && hash != "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setupToken == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		s.setupToken = hex.EncodeToString(b)
	}
	return s.setupToken
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.hostAndOriginGuard)

	// Unauthenticated bootstrap endpoints: /api/health, /api/brand, /api/auth/status, /api/auth/login, /sdk/dashbord-embed-sdk.js
	r.Get("/api/health", s.handleHealth)
	r.Get("/api/brand", s.handleBrand)
	r.Get("/api/auth/status", s.handleAuthStatus)
	r.Post("/api/auth/login", s.handleAuthLogin)
	r.Post("/api/auth/logout", s.handleAuthLogout)
	r.Get(embedSDKPath, serveEmbedSDK)
	r.Head(embedSDKPath, serveEmbedSDK)
	r.Options(embedSDKPath, serveEmbedSDK)

	r.Route("/api", func(r chi.Router) {
		r.Use(s.authMiddleware)

		r.Get("/host", s.handleHostInfo)
		r.Get("/modules", s.handleListModules)
		r.Put("/modules/{id}/toggle", s.handleToggleModule)
		r.Get("/settings", s.handleGetSettings)
		r.Put("/settings", s.handleSaveSettings)
		r.Get("/activity", s.handleListActivity)
		r.Post("/activity/read-all", s.handleMarkActivityRead)

		if s.Bus != nil {
			r.Get("/events/stream", s.Bus.ServeSSE)
		}
		if s.Broker != nil {
			s.Broker.Mount(r)
		}
		if s.Blobs != nil {
			s.Blobs.Mount(r)
		}
		if s.Extensions != nil {
			s.Extensions.Mount(r)
		}
		if s.Workspace != nil {
			s.Workspace.Mount(r)
		}

		// Tier 2 structured sync collections HTTP API
		r.Route("/collections/v1/{moduleID}/{collection}", func(r chi.Router) {
			r.Get("/", s.handleQueryCollection)
			r.Get("/{recordID}", s.handleGetRecord)
			r.Put("/{recordID}", s.handlePutRecord)
			r.Delete("/{recordID}", s.handleDeleteRecord)
		})

		for _, m := range s.Modules {
			if m.ID() == "workspace" {
				continue
			}
			if um, ok := m.(module.UngatedMounter); ok {
				um.MountUngated(r)
			}
			mod := m
			r.Group(func(r chi.Router) {
				r.Use(s.moduleGate(mod.ID()))
				mod.Mount(r)
			})
		}
	})

	if s.Extensions != nil {
		s.Extensions.MountRoot(r, s.authMiddleware)
	}
	for _, m := range s.Modules {
		if rm, ok := m.(module.RootMounter); ok {
			rm.MountRoot(r, s.authMiddleware)
		}
	}

	r.Handle("/*", webui.Handler(s.WebFS))
	return r
}

func (s *Server) moduleGate(moduleID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.IsModuleEnabled(moduleID) {
				httpx.WriteErr(w, http.StatusConflict, module.ErrModuleDisabled)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) hostAndOriginGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		allowed := strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil
		if !allowed {
			for _, extra := range s.AllowedHosts {
				if strings.EqualFold(host, extra) {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			http.Error(w, "forbidden host header (DNS rebinding guard)", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !httpx.CheckSameOrigin(r) {
				http.Error(w, "cross-origin mutation blocked", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	pwHash, hasPW, _ := s.Store.GetSetting("panel_password_hash")
	if (!hasPW || pwHash == "") && !s.Brand.RequireAuth {
		return true
	}
	cookieName := s.Brand.SessionCookie
	if cookieName == "" {
		cookieName = "workbench_session"
	}
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return false
	}
	s.mu.RLock()
	exp, ok := s.sessions[c.Value]
	s.mu.RUnlock()
	return ok && time.Now().Before(exp)
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthenticated(r) {
			httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":        "unauthorized",
				"require_auth": true,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{
		"ok":             true,
		"app":            s.Brand.AppID,
		"app_name":       s.Brand.AppName,
		"version":        s.Brand.Version,
		"schema_version": store.KernelSchemaVersion,
	}
	if s.Brand.DataDir != "" {
		body["data_dir_id"] = datadir.ID(s.Brand.DataDir)
		if !s.Brand.RequireAuth && s.Brand.Profile != "server" {
			body["data_dir"] = s.Brand.DataDir
		}
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

func (s *Server) handleBrand(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, s.Brand)
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	pwHash, hasPW, _ := s.Store.GetSetting("panel_password_hash")
	configured := hasPW && pwHash != ""
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"authenticated": s.isAuthenticated(r),
		"has_password":  configured,
		"require_auth":  s.Brand.RequireAuth,
		"setup_needed":  s.Brand.RequireAuth && !configured,
	})
}

func clientRateKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if strings.TrimSpace(r.RemoteAddr) != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "local"
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (s *Server) isLoginRateLimited(ip string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-loginRateWindow)
	prev := s.loginFails[ip]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(s.loginFails, ip)
	} else {
		s.loginFails[ip] = kept
	}
	return len(kept) >= loginMaxFailures
}

func (s *Server) recordLoginFailure(ip string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loginFails[ip] = append(s.loginFails[ip], now)
}

func (s *Server) clearLoginFailures(ip string) {
	s.mu.Lock()
	delete(s.loginFails, ip)
	s.mu.Unlock()
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	ip := clientRateKey(r)
	if s.isLoginRateLimited(ip, now) {
		httpx.WriteErr(w, http.StatusTooManyRequests, errors.New("登录尝试过于频繁，请稍后再试"))
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid request"))
		return
	}
	pwHash, hasPW, _ := s.Store.GetSetting("panel_password_hash")
	okLogin := false
	usedSetupToken := false
	if hasPW && pwHash != "" {
		okLogin = bcrypt.CompareHashAndPassword([]byte(pwHash), []byte(body.Password)) == nil
	} else if s.Brand.RequireAuth {
		s.mu.Lock()
		tok := s.setupToken
		if tok != "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(body.Password)), []byte(tok)) == 1 {
			okLogin = true
			usedSetupToken = true
			s.setupToken = "" // consume one-time setup token immediately
		}
		s.mu.Unlock()
	} else {
		okLogin = true
	}
	if !okLogin {
		s.recordLoginFailure(ip, now)
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("访问口令不正确"))
		return
	}
	s.clearLoginFailures(ip)
	_ = usedSetupToken

	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	sid := hex.EncodeToString(raw)
	exp := now.Add(30 * 24 * time.Hour)

	s.mu.Lock()
	for k, e := range s.sessions {
		if !now.Before(e) {
			delete(s.sessions, k)
		}
	}
	s.sessions[sid] = exp
	s.mu.Unlock()

	cookieName := s.Brand.SessionCookie
	if cookieName == "" {
		cookieName = "workbench_session"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  exp,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	cookieName := s.Brand.SessionCookie
	if cookieName == "" {
		cookieName = "workbench_session"
	}
	if c, err := r.Cookie(cookieName); err == nil && c.Value != "" {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleHostInfo(w http.ResponseWriter, _ *http.Request) {
	hostname, _ := os.Hostname()
	now := time.Now()
	zone, offset := now.Zone()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"app_id":           s.Brand.AppID,
		"app_name":         s.Brand.AppName,
		"profile":          s.Brand.Profile,
		"allow_exec":       s.Brand.AllowExec,
		"hostname":         hostname,
		"os":               runtime.GOOS,
		"arch":             runtime.GOARCH,
		"tz":               time.Local.String(),
		"tz_abbr":          zone,
		"tz_offset_minute": offset / 60,
	})
}

func (s *Server) handleListModules(w http.ResponseWriter, _ *http.Request) {
	ids := make([]string, 0, len(s.Modules))
	manifests := make([]module.Manifest, 0, len(s.Modules))
	for _, m := range s.Modules {
		if m.ID() == "workspace" {
			continue
		}
		ids = append(ids, m.ID())
		man := module.Describe(m)
		if !s.IsModuleEnabled(m.ID()) {
			man.Enabled = false
			man.State = "disabled"
		}
		manifests = append(manifests, man)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"modules":   ids,
		"manifests": manifests,
	})
}

func (s *Server) handleToggleModule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	s.mu.Lock()
	if body.Enabled {
		delete(s.disabledMods, id)
	} else {
		s.disabledMods[id] = true
	}
	disabledList := make([]string, 0, len(s.disabledMods))
	for k := range s.disabledMods {
		disabledList = append(disabledList, k)
	}
	s.mu.Unlock()

	raw, _ := json.Marshal(disabledList)
	_ = s.Store.PutSetting("disabled_modules", string(raw), false)

	for _, m := range s.Modules {
		if m.ID() == id {
			if lc, ok := m.(module.Lifecycle); ok {
				if body.Enabled {
					lc.Start()
				} else {
					lc.Stop()
				}
			}
		}
	}

	if s.Bus != nil {
		s.Bus.Publish(events.Event{
			Type:    events.TypeFeaturesChanged,
			Source:  "kernel",
			Summary: "模块状态已更新",
			Payload: map[string]any{"id": id, "enabled": body.Enabled},
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "enabled": body.Enabled})
}

// SecretMaskPlaceholder is returned by GET /api/settings for configured type="secret" fields.
// Submitting this placeholder back in PUT /api/settings preserves the stored encrypted secret.
const SecretMaskPlaceholder = "••••••••"

const moduleSettingsSecretsKey = "module_settings_secrets"

func (s *Server) secretKeysByModule() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, m := range s.Modules {
		man := module.Describe(m)
		for _, f := range man.SettingsSchema {
			if f.Type == "secret" && f.Key != "" {
				if out[man.ID] == nil {
					out[man.ID] = map[string]bool{}
				}
				out[man.ID][f.Key] = true
			}
		}
	}
	return out
}

func (s *Server) loadModuleSecrets() map[string]map[string]string {
	out := map[string]map[string]string{}
	raw, ok, err := s.Store.GetSealedSetting(moduleSettingsSecretsKey)
	if err == nil && ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// GetModuleSettings returns the merged non-secret + decrypted secret settings for moduleID
// for server-side consumption (never send the return value directly to browsers).
func (s *Server) GetModuleSettings(moduleID string) map[string]any {
	res := map[string]any{}
	modSettingsRaw, _, _ := s.Store.GetSetting("module_settings_json")
	if modSettingsRaw != "" {
		all := map[string]map[string]any{}
		if json.Unmarshal([]byte(modSettingsRaw), &all) == nil {
			for k, v := range all[moduleID] {
				res[k] = v
			}
		}
	}
	secrets := s.loadModuleSecrets()
	for k, v := range secrets[moduleID] {
		if v != "" {
			res[k] = v
		}
	}
	return res
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	pwHash, hasPW, _ := s.Store.GetSetting("panel_password_hash")
	modSettingsRaw, _, _ := s.Store.GetSetting("module_settings_json")
	modSettings := map[string]map[string]any{}
	if modSettingsRaw != "" {
		_ = json.Unmarshal([]byte(modSettingsRaw), &modSettings)
	}
	secretSchema := s.secretKeysByModule()
	secrets := s.loadModuleSecrets()
	// Strip any accidentally stored secret keys from plaintext map and mask configured secrets.
	for modID, keys := range secretSchema {
		for k := range keys {
			if modSettings[modID] != nil {
				delete(modSettings[modID], k)
			}
			if secrets[modID] != nil && secrets[modID][k] != "" {
				if modSettings[modID] == nil {
					modSettings[modID] = map[string]any{}
				}
				modSettings[modID][k] = SecretMaskPlaceholder
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"has_password":    hasPW && pwHash != "",
		"module_settings": modSettings,
	})
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NewPassword    *string        `json:"new_password,omitempty"`
		ModuleID       string         `json:"module_id,omitempty"`
		ModuleSettings map[string]any `json:"values,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	if body.NewPassword != nil {
		pw := strings.TrimSpace(*body.NewPassword)
		if pw == "" {
			if s.Brand.RequireAuth {
				httpx.WriteErr(w, http.StatusBadRequest, errors.New("当前运行模式要求必须设置访问口令"))
				return
			}
			_ = s.Store.PutSetting("panel_password_hash", "", false)
		} else {
			hashed, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
			if err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
			if err := s.Store.PutSetting("panel_password_hash", string(hashed), false); err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		// Revoke any unused setup token and invalidate all other active sessions on password change.
		cookieName := s.Brand.SessionCookie
		if cookieName == "" {
			cookieName = "workbench_session"
		}
		curSID := ""
		if c, err := r.Cookie(cookieName); err == nil {
			curSID = c.Value
		}
		s.mu.Lock()
		s.setupToken = ""
		for sid := range s.sessions {
			if sid != curSID {
				delete(s.sessions, sid)
			}
		}
		s.mu.Unlock()
	}

	if body.ModuleID != "" && body.ModuleSettings != nil {
		modSettingsRaw, _, _ := s.Store.GetSetting("module_settings_json")
		all := map[string]map[string]any{}
		if modSettingsRaw != "" {
			_ = json.Unmarshal([]byte(modSettingsRaw), &all)
		}
		secretKeys := s.secretKeysByModule()[body.ModuleID]
		plainValues := map[string]any{}
		secrets := s.loadModuleSecrets()
		secretsChanged := false

		for k, v := range body.ModuleSettings {
			if secretKeys[k] {
				strVal, _ := v.(string)
				if strVal == SecretMaskPlaceholder {
					// Unchanged masked value: preserve existing encrypted secret.
					continue
				}
				if strings.TrimSpace(strVal) == "" {
					if secrets[body.ModuleID] != nil {
						delete(secrets[body.ModuleID], k)
						if len(secrets[body.ModuleID]) == 0 {
							delete(secrets, body.ModuleID)
						}
						secretsChanged = true
					}
				} else {
					if secrets[body.ModuleID] == nil {
						secrets[body.ModuleID] = map[string]string{}
					}
					secrets[body.ModuleID][k] = strVal
					secretsChanged = true
				}
				continue
			}
			plainValues[k] = v
		}

		all[body.ModuleID] = plainValues
		encoded, _ := json.Marshal(all)
		if err := s.Store.PutSetting("module_settings_json", string(encoded), true); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if secretsChanged {
			secEncoded, _ := json.Marshal(secrets)
			if err := s.Store.PutSealedSetting(moduleSettingsSecretsKey, string(secEncoded), false); err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		if s.Bus != nil {
			s.Bus.Publish(events.Event{
				Type:    "preferences.changed",
				Source:  body.ModuleID,
				Payload: map[string]any{"module_id": body.ModuleID},
			})
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListActivity(w http.ResponseWriter, _ *http.Request) {
	items, unread, err := s.Store.ListActivity(60)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "unread": unread})
}

func (s *Server) handleMarkActivityRead(w http.ResponseWriter, _ *http.Request) {
	if err := s.Store.MarkAllActivityRead(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleQueryCollection(w http.ResponseWriter, r *http.Request) {
	modID := chi.URLParam(r, "moduleID")
	col := chi.URLParam(r, "collection")
	items, err := s.Store.QueryModuleRecords(modID, col, store.RecordQuery{
		IdxStr1: r.URL.Query().Get("idx_str_1"),
		IdxStr2: r.URL.Query().Get("idx_str_2"),
		Search:  r.URL.Query().Get("q"),
		OrderBy: r.URL.Query().Get("order_by"),
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"records": items})
}

func (s *Server) handleGetRecord(w http.ResponseWriter, r *http.Request) {
	rec, err := s.Store.GetModuleRecord(chi.URLParam(r, "moduleID"), chi.URLParam(r, "collection"), chi.URLParam(r, "recordID"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, httpx.ErrNotFound)
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rec)
}

func (s *Server) handlePutRecord(w http.ResponseWriter, r *http.Request) {
	modID := chi.URLParam(r, "moduleID")
	col := chi.URLParam(r, "collection")
	recID := chi.URLParam(r, "recordID")
	var body struct {
		Body       map[string]any    `json:"body"`
		Secrets    map[string]string `json:"secrets,omitempty"`
		IdxStr1    string            `json:"idx_str_1,omitempty"`
		IdxStr2    string            `json:"idx_str_2,omitempty"`
		IdxNum1    float64           `json:"idx_num_1,omitempty"`
		SearchText string            `json:"search_text,omitempty"`
		LocalOnly  bool              `json:"local_only,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, store.MaxRecordBytes+4096)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rec := store.ModuleRecord{
		ModuleID:   modID,
		Collection: col,
		RecordID:   recID,
		Body:       body.Body,
		Secrets:    body.Secrets,
		IdxStr1:    body.IdxStr1,
		IdxStr2:    body.IdxStr2,
		IdxNum1:    body.IdxNum1,
		SearchText: body.SearchText,
		LocalOnly:  body.LocalOnly,
	}
	if err := s.Store.UpsertModuleRecord(rec, ""); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{
			Type:    events.TypeModuleDataChanged,
			Source:  modID,
			Payload: map[string]any{"module_id": modID, "collection": col, "record_id": recID, "source": "local"},
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteRecord(w http.ResponseWriter, r *http.Request) {
	modID := chi.URLParam(r, "moduleID")
	col := chi.URLParam(r, "collection")
	recID := chi.URLParam(r, "recordID")
	if err := s.Store.DeleteModuleRecord(modID, col, recID); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{
			Type:    events.TypeModuleDataChanged,
			Source:  modID,
			Payload: map[string]any{"module_id": modID, "collection": col, "record_id": recID, "deleted": true, "source": "local"},
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) Close() {
	for _, m := range s.Modules {
		_ = m.Close()
	}
}
