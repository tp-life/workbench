// Package workspace implements the declarative Workbench Home Engine.
//
// Unlike the legacy hardcoded defaultHomeOrder / defaultBlockFeature maps in main.go, this engine
// automatically discovers every registered module's HomeBlocks() (sorted by Priority) alongside
// system blocks and preserves saved positions for temporarily disabled or pending-download blocks.
package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

const summaryTimeout = 3 * time.Second

type BlockMeta struct {
	ID          string `json:"id"`
	ModuleID    string `json:"module_id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	DefaultSpan int    `json:"default_span"`
	DefaultSide bool   `json:"default_side,omitempty"`
}

type SummaryResponse struct {
	Summaries   []module.Summary `json:"summaries"`
	Blocks      []BlockMeta      `json:"blocks"`
	Layout      Layout           `json:"layout"`
	GeneratedAt time.Time        `json:"generated_at"`
}

type Engine struct {
	st            *store.Store
	modules       []module.Module
	extraBlocks   []module.HomeBlockSpec
	moduleEnabled func(id string) bool
	// DynamicBlocks returns home block IDs that exist at runtime only (enabled frontend plugin
	// widgets "plugin:<id>:<widget>", external connector widgets "connector:<id>:<widget>"); they
	// are always visible, appended after the registered blocks in the default order.
	DynamicBlocks func() []string
	// DynamicPages returns the rail IDs of runtime extensions with a page (sidebar order).
	DynamicPages func() []string
	mu           sync.RWMutex
}

func New(st *store.Store, moduleEnabled func(id string) bool, mods ...module.Module) *Engine {
	return &Engine{
		st:            st,
		modules:       mods,
		moduleEnabled: moduleEnabled,
	}
}

func (e *Engine) ID() string   { return "workspace" }
func (e *Engine) Close() error { return nil }

func (e *Engine) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "workspace",
		Title:           "工作台",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

func (e *Engine) SetExtraBlocks(blocks ...module.HomeBlockSpec) {
	e.mu.Lock()
	e.extraBlocks = append([]module.HomeBlockSpec(nil), blocks...)
	e.mu.Unlock()
}

func (e *Engine) isEnabled(featureID string) bool {
	if featureID == "" || e.moduleEnabled == nil {
		return true
	}
	return e.moduleEnabled(featureID)
}

type collectedBlock struct {
	spec    module.HomeBlockSpec
	ownerID string
	visible bool
}

func (e *Engine) collectCatalog() []collectedBlock {
	e.mu.RLock()
	extras := append([]module.HomeBlockSpec(nil), e.extraBlocks...)
	e.mu.RUnlock()

	system := []collectedBlock{
		{ownerID: "workspace", visible: true, spec: module.HomeBlockSpec{ID: "alerts", Title: "系统状态与告警", Priority: 10, DefaultSpan: 12, Lead: true}},
		{ownerID: "workspace", visible: true, spec: module.HomeBlockSpec{ID: "activity", Title: "最近动态", Priority: 900, DefaultSpan: 12, DefaultSide: true}},
	}

	var dynamic []collectedBlock
	seen := map[string]bool{"alerts": true, "activity": true}

	for _, m := range e.modules {
		if m.ID() == "workspace" {
			continue
		}
		man := module.Describe(m)
		if man.Kind == module.KindSystem {
			continue
		}
		specs := man.HomeBlocks
		if len(specs) == 0 {
			if _, hasSummary := m.(module.Summarizer); hasSummary {
				specs = []module.HomeBlockSpec{{
					ID:          m.ID(),
					Title:       man.Title,
					Description: man.Description,
					FeatureID:   m.ID(),
					Priority:    100,
					DefaultSpan: 6,
				}}
			}
		}
		for _, sp := range specs {
			if sp.ID == "" || seen[sp.ID] {
				continue
			}
			seen[sp.ID] = true
			if sp.DefaultSpan == 0 {
				sp.DefaultSpan = 6
			}
			if sp.Priority == 0 {
				sp.Priority = 100
			}
			fid := sp.FeatureID
			if fid == "" {
				fid = m.ID()
			}
			dynamic = append(dynamic, collectedBlock{
				spec:    sp,
				ownerID: m.ID(),
				visible: e.isEnabled(fid),
			})
		}
	}

	for _, sp := range extras {
		if sp.ID == "" || seen[sp.ID] {
			continue
		}
		seen[sp.ID] = true
		if sp.DefaultSpan == 0 {
			sp.DefaultSpan = 6
		}
		if sp.Priority == 0 {
			sp.Priority = 200
		}
		dynamic = append(dynamic, collectedBlock{
			spec:    sp,
			ownerID: sp.FeatureID,
			visible: e.isEnabled(sp.FeatureID),
		})
	}

	all := append(system, dynamic...)
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].spec.Priority < all[j].spec.Priority
	})
	if e.DynamicBlocks != nil {
		for _, id := range e.DynamicBlocks() {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			owner := "extensions"
			if rest, ok := strings.CutPrefix(id, PluginBlockPrefix); ok {
				owner, _, _ = strings.Cut(rest, ":")
			} else if rest, ok := strings.CutPrefix(id, ConnectorBlockPrefix); ok {
				owner, _, _ = strings.Cut(rest, ":")
			}
			all = append(all, collectedBlock{
				spec:    module.HomeBlockSpec{ID: id, Title: id, Priority: 800, DefaultSpan: 6},
				ownerID: owner,
				visible: true,
			})
		}
	}
	return all
}

func (e *Engine) ArrangeLayout(saved store.WorkbenchLayout) (Layout, []BlockMeta) {
	catalog := e.collectCatalog()
	visSet := map[string]collectedBlock{}
	visIDs := make([]string, 0, len(catalog))
	metas := make([]BlockMeta, 0, len(catalog))
	defaultSide := []string{}
	defaultSpans := map[string]int{}

	for _, item := range catalog {
		if !item.visible {
			continue
		}
		id := item.spec.ID
		visSet[id] = item
		visIDs = append(visIDs, id)
		metas = append(metas, BlockMeta{
			ID:          id,
			ModuleID:    item.ownerID,
			Title:       item.spec.Title,
			Description: item.spec.Description,
			DefaultSpan: item.spec.DefaultSpan,
			DefaultSide: item.spec.DefaultSide,
		})
		defaultSpans[id] = item.spec.DefaultSpan
		if item.spec.DefaultSide {
			defaultSide = append(defaultSide, id)
		}
	}

	order := make([]string, 0, len(visIDs))
	added := map[string]bool{}
	for _, id := range saved.Order {
		if _, ok := visSet[id]; ok && !added[id] {
			added[id] = true
			order = append(order, id)
		}
	}
	for _, id := range visIDs {
		if !added[id] {
			added[id] = true
			if visSet[id].spec.Lead && len(saved.Order) > 0 {
				order = append([]string{id}, order...)
			} else {
				order = append(order, id)
			}
		}
	}

	hidden := []string{}
	seenHidden := map[string]bool{}
	for _, id := range saved.Hidden {
		if _, ok := visSet[id]; ok && !seenHidden[id] {
			seenHidden[id] = true
			hidden = append(hidden, id)
		}
	}

	spans := map[string]int{}
	for id, defSpan := range defaultSpans {
		spans[id] = defSpan
	}
	for id, custom := range saved.Spans {
		if _, ok := visSet[id]; ok && (custom == 3 || custom == 4 || custom == 6 || custom == 8 || custom == 12) {
			spans[id] = custom
		}
	}

	side := []string{}
	if len(saved.Order) == 0 && len(saved.Side) == 0 {
		side = defaultSide
	} else {
		for _, id := range saved.Side {
			if _, ok := visSet[id]; ok {
				side = append(side, id)
			}
		}
	}

	return Layout{
		Order:  order,
		Hidden: hidden,
		Spans:  spans,
		Side:   side,
	}, metas
}

// MergeLayout merges an incoming layout edit while preserving known-but-currently-disabled module
// blocks in their saved slots so re-enabling a module restores its exact placement.
func (e *Engine) MergeLayout(saved store.WorkbenchLayout, edit Layout) store.WorkbenchLayout {
	if len(edit.Order) == 0 && len(edit.Hidden) == 0 && len(edit.Spans) == 0 && len(edit.Side) == 0 {
		return store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	}
	catalog := e.collectCatalog()
	known := make([]string, 0, len(catalog))
	visible := make([]string, 0, len(catalog))
	for _, c := range catalog {
		known = append(known, c.spec.ID)
		if c.visible {
			visible = append(visible, c.spec.ID)
		}
	}
	return Merge(saved, edit, visible, known)
}

func (e *Engine) ComputeSummary(ctx context.Context) (*SummaryResponse, error) {
	saved, err := e.st.GetWorkbenchLayout()
	if err != nil {
		return nil, err
	}
	layout, metas := e.ArrangeLayout(saved)

	var active []module.Module
	for _, m := range e.modules {
		if m.ID() != "workspace" && e.isEnabled(m.ID()) {
			if _, ok := m.(module.Summarizer); ok {
				active = append(active, m)
			}
		}
	}

	sums := make([]module.Summary, len(active))
	var wg sync.WaitGroup
	for i, m := range active {
		wg.Add(1)
		go func(i int, m module.Module) {
			defer wg.Done()
			man := module.Describe(m)
			sum, err := module.Collect(ctx, summaryTimeout, m.(module.Summarizer))
			if err != nil {
				sums[i] = module.Summary{
					ModuleID:  m.ID(),
					Title:     man.Title,
					Kind:      man.Kind,
					State:     module.ToneUnknown,
					Error:     err.Error(),
					Metrics:   []module.Metric{},
					Alerts:    []module.Alert{},
					UpdatedAt: time.Now().UTC(),
				}
				return
			}
			sum.ModuleID = m.ID()
			if sum.Title == "" {
				sum.Title = man.Title
			}
			if sum.Kind == "" {
				sum.Kind = man.Kind
			}
			if sum.Metrics == nil {
				sum.Metrics = []module.Metric{}
			}
			if len(sum.Metrics) > module.MaxMetrics {
				sum.Metrics = sum.Metrics[:module.MaxMetrics]
			}
			if sum.Alerts == nil {
				sum.Alerts = []module.Alert{}
			}
			if sum.State == "" {
				sum.State = module.StateFromAlerts(sum.Alerts)
			}
			if sum.UpdatedAt.IsZero() {
				sum.UpdatedAt = time.Now().UTC()
			}
			sums[i] = sum
		}(i, m)
	}
	wg.Wait()

	return &SummaryResponse{
		Summaries:   sums,
		Blocks:      metas,
		Layout:      layout,
		GeneratedAt: time.Now().UTC(),
	}, nil
}

func (e *Engine) Mount(r chi.Router) {
	r.Get("/workspace/summary", func(w http.ResponseWriter, req *http.Request) {
		resp, err := e.ComputeSummary(req.Context())
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	})
	r.Get("/workspace/layout", func(w http.ResponseWriter, _ *http.Request) {
		saved, err := e.st.GetWorkbenchLayout()
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		layout, _ := e.ArrangeLayout(saved)
		httpx.WriteJSON(w, http.StatusOK, layout)
	})
	r.Put("/workspace/layout", func(w http.ResponseWriter, req *http.Request) {
		var edit Layout
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&edit); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		saved, err := e.st.GetWorkbenchLayout()
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		merged := e.MergeLayout(saved, edit)
		if err := e.st.SaveWorkbenchLayout(merged); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		arranged, _ := e.ArrangeLayout(merged)
		httpx.WriteJSON(w, http.StatusOK, arranged)
	})
	r.Get("/workspace/sidebar", func(w http.ResponseWriter, _ *http.Request) {
		saved, err := e.st.GetSidebarOrder()
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		visible, _ := e.railModules()
		httpx.WriteJSON(w, http.StatusOK, BuildSidebarState(saved, visible))
	})
	r.Put("/workspace/sidebar", func(w http.ResponseWriter, req *http.Request) {
		var edit SidebarState
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&edit); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		saved, err := e.st.GetSidebarOrder()
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		visible, known := e.railModules()
		merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
		if len(edit.Order) > 0 || len(edit.Hidden) > 0 {
			merged = Merge(saved, Layout{Order: edit.Order, Hidden: edit.Hidden}, visible, known)
		}
		if err := e.st.SaveSidebarOrder(merged); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, BuildSidebarState(merged, visible))
	})
}

// railModules returns the rail IDs shown now (enabled non-system modules, then DynamicPages) and
// every rail ID that can appear (disabled modules keep their saved slot).
func (e *Engine) railModules() (visible, known []string) {
	for _, m := range e.modules {
		if m.ID() == "workspace" || module.Describe(m).Kind == module.KindSystem {
			continue
		}
		known = append(known, m.ID())
		if e.isEnabled(m.ID()) {
			visible = append(visible, m.ID())
		}
	}
	if e.DynamicPages != nil {
		pages := e.DynamicPages()
		visible = append(visible, pages...)
		known = append(known, pages...)
	}
	return visible, known
}
