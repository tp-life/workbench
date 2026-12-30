package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

/*
Home is the explicit-catalog workbench home: an aggregated summary of the host's builtin modules
plus runtime modules from an ExtraSource (such as host integrations), the saved home layout, and
the module rail order. Unlike Engine (blocks discovered by priority on the fly), Home's default order
comes from AssembleHome / SetHomeOrder, which keeps saved layouts of long-lived hosts stable:

  - legacy layouts saved before home-only widgets existed are upgraded in place (LegacyFixedBlocks),
  - lead blocks (SetLeadBlocks) are prepended to layouts saved before they existed,
  - blocks of a disabled feature keep their saved slot (BlockFeature + FeatureEnabled),
  - runtime plugin/connector widgets (DynamicBlocks) and pages (DynamicPages) join the layout and rail.

Routes: GET /workspace/summary[?fresh=1], GET|PUT /workspace/layout, GET|PUT /workspace/sidebar.
*/
type Home struct {
	st            LayoutStore
	builtins      []module.Module
	extras        ExtraSource
	homeOrder     []string
	defaultSide   []string
	leadBlocks    []string
	declaredSpecs []module.HomeBlockSpec

	// DynamicBlocks returns the home block IDs ("plugin:<id>:<widget>", "connector:<id>:<widget>")
	// of enabled runtime extensions; DynamicPages the rail IDs of extensions with a page.
	DynamicBlocks func() []string
	DynamicPages  func() []string

	// ExtraStates returns the full state list of the ExtraSource modules (enabled or not), served
	// verbatim as the summary's "connectors" field. Nil serves an empty list.
	ExtraStates func(ctx context.Context) any

	// FeatureEnabled reports whether a feature ID is enabled on this device (nil = all enabled).
	FeatureEnabled func(id string) bool
	// BlockFeature maps a module or home-widget ID to its owning feature ID so disabled features are
	// skipped cleanly while keeping their saved layout slots. AssembleHome fills it.
	BlockFeature map[string]string

	// LegacyFixedBlocks are module blocks that keep their default slot when a layout saved before
	// any home-only widget existed is upgraded (the user's order of other module cards is kept).
	LegacyFixedBlocks []string

	mu         sync.Mutex // guards cache, cachedAt, gen, inflight, refreshing
	cache      *HomeResponse
	cachedAt   time.Time
	gen        uint64
	inflight   *summaryCall
	refreshing bool
}

type summaryCall struct {
	done chan struct{}
	resp *HomeResponse
	err  error
}

// LayoutStore persists the home layout and the module rail order.
type LayoutStore interface {
	GetWorkbenchLayout() (store.WorkbenchLayout, error)
	SaveWorkbenchLayout(store.WorkbenchLayout) error
	GetSidebarOrder() (store.WorkbenchLayout, error)
	SaveSidebarOrder(store.WorkbenchLayout) error
}

// ExtraSource contributes runtime modules (host integrations): their manifests (ID, Enabled) join
// the rail and the known block set, and their summaries join the home summary.
type ExtraSource interface {
	Manifests() []module.Manifest
	Summaries(ctx context.Context) []module.Summary
}

// HomeResponse is GET /workspace/summary.
type HomeResponse struct {
	// Summaries holds every visible module (hidden cards included) in layout order.
	Summaries []module.Summary       `json:"summaries"`
	Layout    Layout                 `json:"layout"`
	Blocks    []module.HomeBlockSpec `json:"blocks,omitempty"`
	// Connectors is ExtraStates' result: every extra module, enabled or not, with its state.
	Connectors  any       `json:"connectors"`
	GeneratedAt time.Time `json:"generated_at"`
}

const (
	homeCacheTTL = 10 * time.Second
	homeStaleTTL = 2 * time.Minute
)

// NewHome creates the home module. builtins are the host's first-party modules in rail order;
// extras may be nil.
func NewHome(st LayoutStore, extras ExtraSource, builtins ...module.Module) *Home {
	if extras != nil {
		if v := reflect.ValueOf(extras); v.Kind() == reflect.Ptr && v.IsNil() {
			extras = nil
		}
	}
	h := &Home{st: st, extras: extras, builtins: builtins}
	for _, b := range builtins {
		if _, ok := b.(module.HomeContributor); ok {
			h.AssembleHome(nil)
			break
		}
	}
	return h
}

// SetHomeOrder defines the default order of blocks on the home page, including home-only widgets
// alongside module IDs and ConnectorsSlot.
func (h *Home) SetHomeOrder(ids ...string) { h.homeOrder = append([]string(nil), ids...) }

// SetLeadBlocks names home blocks that belong at the very top. A saved layout from before such a
// block existed gets it prepended (instead of appended at the bottom, as Arrange does for other new
// blocks); once the layout is saved with the block in it, the user's placement and hiding win.
func (h *Home) SetLeadBlocks(ids ...string) { h.leadBlocks = append([]string(nil), ids...) }

// SetDefaultSide defines which blocks sit in the right rail by default when the user has not saved
// a custom layout yet (or after resetting to default).
func (h *Home) SetDefaultSide(ids ...string) { h.defaultSide = append([]string(nil), ids...) }

// AssembleHome configures the home order, right-rail defaults, lead blocks and BlockFeature from
// systemBlocks + the builtins + extra HomeContributor modules (CollectHomeCatalog).
func (h *Home) AssembleHome(systemBlocks []module.HomeBlockSpec, extraContributors ...module.Module) {
	all := make([]any, 0, len(h.builtins)+len(extraContributors))
	for _, m := range h.builtins {
		all = append(all, m)
	}
	for _, m := range extraContributors {
		all = append(all, m)
	}
	cat := CollectHomeCatalog(systemBlocks, all...)
	h.declaredSpecs = cat.Specs
	h.SetHomeOrder(cat.Order...)
	h.SetDefaultSide(cat.DefaultSide...)
	h.SetLeadBlocks(cat.LeadBlocks...)
	if h.BlockFeature == nil {
		h.BlockFeature = map[string]string{}
	}
	for k, v := range cat.BlockFeature {
		if _, exists := h.BlockFeature[k]; !exists {
			h.BlockFeature[k] = v
		}
	}
}

func (h *Home) ID() string   { return "workspace" }
func (h *Home) Close() error { return nil }

func (h *Home) Manifest() module.Manifest {
	return module.Manifest{ID: h.ID(), Title: "工作台", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (h *Home) Mount(r chi.Router) {
	r.Get("/workspace/summary", h.handleSummary)
	r.Get("/workspace/layout", h.handleGetLayout)
	r.Put("/workspace/layout", h.handleSaveLayout)
	r.Get("/workspace/sidebar", h.handleGetSidebar)
	r.Put("/workspace/sidebar", h.handleSaveSidebar)
}

// Invalidate drops the cached summary so the next read recomputes synchronously (use after layout
// changes, feature toggles, or extension installs/removals).
func (h *Home) Invalidate() {
	h.mu.Lock()
	h.cache = nil
	h.cachedAt = time.Time{}
	h.gen++
	h.refreshing = false
	h.mu.Unlock()
}

// MarkStale marks the cached summary stale without dropping it: the next read returns the last
// snapshot immediately and refreshes in the background (ideal for high-frequency activity events).
func (h *Home) MarkStale() {
	h.mu.Lock()
	if h.cache != nil {
		h.cachedAt = time.Now().Add(-homeCacheTTL - time.Second)
		h.gen++
		h.refreshing = false
	}
	h.mu.Unlock()
}

// Summary returns the aggregated home state. When fresh is false:
//   - within homeCacheTTL, the cached response is returned immediately;
//   - within homeStaleTTL, the cached response is returned immediately while a single coalesced
//     background goroutine recomputes the summary (stale-while-revalidate);
//   - on cold start or after Invalidate(), concurrent callers coalesce onto one synchronous compute.
func (h *Home) Summary(ctx context.Context, fresh bool) (*HomeResponse, error) {
	h.mu.Lock()
	gen := h.gen
	if !fresh && h.cache != nil {
		age := time.Since(h.cachedAt)
		if age < homeCacheTTL {
			resp := h.cache
			h.mu.Unlock()
			return resp, nil
		}
		if age < homeStaleTTL {
			resp := h.cache
			shouldRefresh := !h.refreshing
			if shouldRefresh {
				h.refreshing = true
			}
			h.mu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), summaryTimeout+2*time.Second)
					defer cancel()
					next, err := h.compute(bgCtx)
					h.mu.Lock()
					if h.gen == gen {
						if err == nil && next != nil {
							h.cache = next
							h.cachedAt = time.Now()
						}
						h.refreshing = false
					}
					h.mu.Unlock()
				}()
			}
			return resp, nil
		}
	}
	if !fresh && h.inflight != nil {
		call := h.inflight
		h.mu.Unlock()
		select {
		case <-call.done:
			return call.resp, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &summaryCall{done: make(chan struct{})}
	if !fresh {
		h.inflight = call
	}
	h.mu.Unlock()

	resp, err := h.compute(ctx)
	call.resp, call.err = resp, err

	h.mu.Lock()
	if h.inflight == call {
		h.inflight = nil
	}
	if err == nil && resp != nil && h.gen == gen {
		h.cache, h.cachedAt = resp, time.Now()
		h.refreshing = false
	}
	h.mu.Unlock()
	close(call.done)
	return resp, err
}

// BlockEnabled reports whether a module or home-widget ID is enabled on this device, resolving
// BlockFeature before asking FeatureEnabled.
func (h *Home) BlockEnabled(id string) bool {
	if h.FeatureEnabled == nil {
		return true
	}
	fid := id
	if mapped, ok := h.BlockFeature[id]; ok && mapped != "" {
		fid = mapped
	}
	return h.FeatureEnabled(fid)
}

func (h *Home) visibleBlockSpecs() []module.HomeBlockSpec {
	if len(h.declaredSpecs) == 0 {
		return nil
	}
	out := make([]module.HomeBlockSpec, 0, len(h.declaredSpecs))
	for _, sp := range h.declaredSpecs {
		if sp.FeatureID != "" && !h.BlockEnabled(sp.ID) {
			continue
		}
		out = append(out, sp)
	}
	return out
}

func (h *Home) compute(ctx context.Context) (*HomeResponse, error) {
	saved, err := h.st.GetWorkbenchLayout()
	if err != nil {
		return nil, err
	}
	// The aggregate must not depend on the request staying open (results are cached and shared).
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), summaryTimeout+time.Second)
	defer cancel()

	enabledBuiltins := make([]module.Module, 0, len(h.builtins))
	for _, m := range h.builtins {
		if h.BlockEnabled(m.ID()) {
			enabledBuiltins = append(enabledBuiltins, m)
		}
	}
	builtin := make([]module.Summary, len(enabledBuiltins))
	var states any
	var extraSums []module.Summary
	var wg sync.WaitGroup
	for i, m := range enabledBuiltins {
		wg.Add(1)
		go func(i int, m module.Module) {
			defer wg.Done()
			builtin[i] = builtinSummary(cctx, m)
		}(i, m)
	}
	if h.ExtraStates != nil {
		wg.Add(1)
		go func() { defer wg.Done(); states = h.ExtraStates(cctx) }()
	}
	if h.extras != nil {
		wg.Add(1)
		go func() { defer wg.Done(); extraSums = h.extras.Summaries(cctx) }()
	}
	wg.Wait()
	if states == nil {
		states = []any{}
	}

	all := append(builtin, extraSums...)
	byID := make(map[string]module.Summary, len(all))
	visMods := make([]string, 0, len(all))
	for _, s := range all {
		byID[s.ModuleID] = s
		visMods = append(visMods, s.ModuleID)
	}
	extraIDs := make([]string, 0, len(extraSums))
	for _, s := range extraSums {
		extraIDs = append(extraIDs, s.ModuleID)
	}
	visHome := h.withDynamicBlocks(h.expandHome(visMods, extraIDs, true))
	layout := Arrange(h.upgradeLegacySaved(saved, visHome), visHome)
	ordered := make([]module.Summary, 0, len(all))
	seenMod := make(map[string]bool, len(all))
	for _, id := range layout.Order {
		if s, ok := byID[id]; ok && !seenMod[id] {
			seenMod[id] = true
			ordered = append(ordered, normalizeSummary(s))
		}
	}
	for _, id := range visMods {
		if !seenMod[id] {
			seenMod[id] = true
			ordered = append(ordered, normalizeSummary(byID[id]))
		}
	}
	return &HomeResponse{Summaries: ordered, Blocks: h.visibleBlockSpecs(), Layout: layout, Connectors: states, GeneratedAt: time.Now()}, nil
}

func builtinSummary(ctx context.Context, m module.Module) module.Summary {
	man := module.Describe(m)
	base := module.Summary{ModuleID: m.ID(), Title: man.Title, Kind: module.KindBuiltin, State: module.ToneMuted, UpdatedAt: time.Now()}
	s, ok := m.(module.Summarizer)
	if !ok {
		return base
	}
	sum, err := module.Collect(ctx, summaryTimeout, s)
	if err != nil {
		base.State, base.Error = module.ToneUnknown, err.Error()
		return base
	}
	sum.ModuleID, sum.Title, sum.Kind = m.ID(), man.Title, module.KindBuiltin
	if sum.UpdatedAt.IsZero() {
		sum.UpdatedAt = time.Now()
	}
	return sum
}

// normalizeSummary guarantees non-nil slices and the metric limit so the UI can rely on the shape.
func normalizeSummary(s module.Summary) module.Summary {
	if s.Metrics == nil {
		s.Metrics = []module.Metric{}
	}
	if len(s.Metrics) > module.MaxMetrics {
		s.Metrics = s.Metrics[:module.MaxMetrics]
	}
	if s.Alerts == nil {
		s.Alerts = []module.Alert{}
	}
	if s.State == "" {
		s.State = module.StateFromAlerts(s.Alerts)
	}
	return s
}

// knownModules returns every module ID that can ever appear in the module rail or summaries.
func (h *Home) knownModules() []string {
	ids := make([]string, 0, len(h.builtins)+4)
	for _, m := range h.builtins {
		ids = append(ids, m.ID())
	}
	if h.extras != nil {
		for _, man := range h.extras.Manifests() {
			ids = append(ids, man.ID)
		}
	}
	return ids
}

func (h *Home) withDynamicBlocks(ids []string) []string {
	if h.DynamicBlocks == nil {
		return ids
	}
	return append(ids, h.DynamicBlocks()...)
}

// visibleModules returns the rail IDs currently shown: builtins, enabled extras, then dynamic pages.
func (h *Home) visibleModules() []string {
	ids := h.visibleBuiltinAndExtras()
	if h.DynamicPages != nil {
		ids = append(ids, h.DynamicPages()...)
	}
	return ids
}

func (h *Home) visibleBuiltinAndExtras() []string {
	ids := make([]string, 0, len(h.builtins)+4)
	for _, m := range h.builtins {
		if h.BlockEnabled(m.ID()) {
			ids = append(ids, m.ID())
		}
	}
	if h.extras != nil {
		for _, man := range h.extras.Manifests() {
			if man.Enabled {
				ids = append(ids, man.ID)
			}
		}
	}
	return ids
}

func (h *Home) extraIDs(enabledOnly bool) []string {
	if h.extras == nil {
		return nil
	}
	var ids []string
	for _, man := range h.extras.Manifests() {
		if !enabledOnly || man.Enabled {
			ids = append(ids, man.ID)
		}
	}
	return ids
}

// expandHome produces the default home block list from homeOrder (or falls back to modIDs when no
// order was set). When filterWidgets is true, non-module widgets of a disabled feature are omitted.
func (h *Home) expandHome(modIDs, extraIDs []string, filterWidgets bool) []string {
	if len(h.homeOrder) == 0 {
		return modIDs
	}
	modSet := idSet(modIDs)
	allKnownMods := idSet(h.knownModules())
	out := make([]string, 0, len(h.homeOrder)+len(extraIDs))
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range h.homeOrder {
		if id == ConnectorsSlot {
			for _, cid := range extraIDs {
				if modSet[cid] {
					add(cid)
				}
			}
			continue
		}
		if allKnownMods[id] {
			if modSet[id] {
				add(id)
			}
			continue
		}
		// Non-module home widget.
		if !filterWidgets || h.BlockEnabled(id) {
			add(id)
		}
	}
	replacedByContributor := map[string]bool{}
	for _, b := range h.builtins {
		if hc, ok := b.(module.HomeContributor); ok {
			blocks := hc.HomeBlocks()
			if len(blocks) > 0 {
				hasSelf := false
				for _, sp := range blocks {
					if sp.ID == b.ID() {
						hasSelf = true
						break
					}
				}
				if !hasSelf {
					replacedByContributor[b.ID()] = true
				}
			}
		}
	}
	for _, id := range modIDs {
		if replacedByContributor[id] {
			continue
		}
		add(id)
	}
	return out
}

func (h *Home) visibleHome() []string {
	return h.withDynamicBlocks(h.expandHome(h.visibleBuiltinAndExtras(), h.extraIDs(true), true))
}

func (h *Home) knownHome() []string {
	return h.expandHome(h.knownModules(), h.extraIDs(false), false)
}

// upgradeLegacySaved adapts an unsaved or pre-widget saved layout so default right-rail blocks and
// newly introduced home blocks land in their natural slots rather than all being appended at the
// bottom. Once saved by the layout editor, at least one home-only block is present in saved.Order
// and saved is returned untouched (preserving even an intentionally empty right rail).
func (h *Home) upgradeLegacySaved(saved store.WorkbenchLayout, defaultHome []string) store.WorkbenchLayout {
	return h.placeLeadBlocks(h.upgradeLegacyOrder(saved, defaultHome))
}

// placeLeadBlocks prepends lead blocks that a non-empty saved order does not mention.
func (h *Home) placeLeadBlocks(saved store.WorkbenchLayout) store.WorkbenchLayout {
	if len(saved.Order) == 0 || len(h.leadBlocks) == 0 {
		return saved
	}
	var missing []string
	for _, id := range h.leadBlocks {
		if !containsID(saved.Order, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return saved
	}
	out := saved
	out.Order = append(missing, saved.Order...)
	return out
}

func (h *Home) upgradeLegacyOrder(saved store.WorkbenchLayout, defaultHome []string) store.WorkbenchLayout {
	if len(saved.Order) == 0 {
		if len(h.defaultSide) == 0 || len(saved.Side) > 0 {
			return saved
		}
		out := saved
		out.Side = append([]string(nil), h.defaultSide...)
		return out
	}
	if len(h.homeOrder) == 0 {
		return saved
	}
	knownMods := idSet(h.knownModules())
	var homeOnly []string
	for _, id := range h.homeOrder {
		if id != ConnectorsSlot && !knownMods[id] {
			homeOnly = append(homeOnly, id)
		}
	}
	if len(homeOnly) == 0 {
		return saved
	}
	for _, id := range saved.Order {
		if containsID(homeOnly, id) {
			return saved
		}
	}
	// Legacy layout: preserve the user's relative order of non-fixed module cards while keeping
	// home widgets (and LegacyFixedBlocks) in their default positions.
	fixed := idSet(h.LegacyFixedBlocks)
	for _, id := range homeOnly {
		fixed[id] = true
	}
	var userCards []string
	for _, id := range saved.Order {
		if !fixed[id] {
			userCards = append(userCards, id)
		}
	}
	cardIdx := 0
	upgraded := make([]string, 0, len(defaultHome))
	for _, id := range defaultHome {
		if fixed[id] {
			upgraded = append(upgraded, id)
		} else if cardIdx < len(userCards) {
			upgraded = append(upgraded, userCards[cardIdx])
			cardIdx++
		} else {
			upgraded = append(upgraded, id)
		}
	}
	for ; cardIdx < len(userCards); cardIdx++ {
		if !containsID(upgraded, userCards[cardIdx]) {
			upgraded = append(upgraded, userCards[cardIdx])
		}
	}
	side := saved.Side
	if len(side) == 0 && len(h.defaultSide) > 0 {
		side = append([]string(nil), h.defaultSide...)
	}
	return store.WorkbenchLayout{Order: upgraded, Hidden: saved.Hidden, Spans: saved.Spans, Side: side}
}

// ---------- HTTP ----------

func writeHomeErr(rw http.ResponseWriter, code int, msg string) {
	httpx.WriteJSON(rw, code, map[string]any{"error": msg})
}

func (h *Home) handleSummary(rw http.ResponseWriter, r *http.Request) {
	resp, err := h.Summary(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, resp)
}

func (h *Home) handleGetLayout(rw http.ResponseWriter, r *http.Request) {
	saved, err := h.st.GetWorkbenchLayout()
	if err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	vis := h.visibleHome()
	httpx.WriteJSON(rw, http.StatusOK, Arrange(h.upgradeLegacySaved(saved, vis), vis))
}

// handleSaveLayout persists a new home layout; an empty order with no hidden/spans restores default.
func (h *Home) handleSaveLayout(rw http.ResponseWriter, r *http.Request) {
	var edit Layout
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&edit); err != nil {
		writeHomeErr(rw, http.StatusBadRequest, "布局格式不正确")
		return
	}
	saved, err := h.st.GetWorkbenchLayout()
	if err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	visible := h.visibleHome()
	merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	if len(edit.Order) > 0 || len(edit.Hidden) > 0 || len(edit.Spans) > 0 || len(edit.Side) > 0 {
		merged = Merge(h.upgradeLegacySaved(saved, visible), edit, visible, h.knownHome())
	}
	if err := h.st.SaveWorkbenchLayout(merged); err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	h.Invalidate()
	httpx.WriteJSON(rw, http.StatusOK, Arrange(h.upgradeLegacySaved(merged, visible), visible))
}

// SidebarState is the module rail order and overflow (hidden) set (home excluded). Explicit lists
// visible IDs that were present in the saved order, so the UI can tell newly installed plugins and
// connectors from ones the user chose to pin on the rail.
type SidebarState struct {
	Order    []string `json:"order"`
	Hidden   []string `json:"hidden"`
	Explicit []string `json:"explicit,omitempty"`
}

// BuildSidebarState arranges a saved rail order against the visible rail IDs.
func BuildSidebarState(saved store.WorkbenchLayout, visible []string) SidebarState {
	arranged := Arrange(saved, visible)
	savedSet := idSet(saved.Order)
	var explicit []string
	if len(savedSet) > 0 {
		explicit = make([]string, 0, len(arranged.Order))
		for _, id := range arranged.Order {
			if savedSet[id] {
				explicit = append(explicit, id)
			}
		}
	}
	return SidebarState{Order: arranged.Order, Hidden: arranged.Hidden, Explicit: explicit}
}

func (h *Home) handleGetSidebar(rw http.ResponseWriter, r *http.Request) {
	saved, err := h.st.GetSidebarOrder()
	if err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, BuildSidebarState(saved, h.visibleModules()))
}

// handleSaveSidebar stores a new rail order and hidden set; empty order + hidden restores the default.
func (h *Home) handleSaveSidebar(rw http.ResponseWriter, r *http.Request) {
	var edit SidebarState
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&edit); err != nil {
		writeHomeErr(rw, http.StatusBadRequest, "排序格式不正确")
		return
	}
	saved, err := h.st.GetSidebarOrder()
	if err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	visible := h.visibleModules()
	merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	if len(edit.Order) > 0 || len(edit.Hidden) > 0 {
		merged = Merge(saved, Layout{Order: edit.Order, Hidden: edit.Hidden}, visible, h.knownModules())
	}
	if err := h.st.SaveSidebarOrder(merged); err != nil {
		writeHomeErr(rw, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, BuildSidebarState(merged, visible))
}
