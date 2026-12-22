package syncer

import (
	"encoding/json"

	"github.com/tp-life/workbench/store"
)

// LayoutPayload is the wire shape of a layout preference (home layout, rail order): empty lists are
// sent as [] and empty spans / side are omitted, so equivalent layouts hash the same.
type LayoutPayload struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Spans  map[string]int `json:"spans,omitempty"`
	Side   []string       `json:"side,omitempty"`
}

// NormalizeLayout converts a stored layout into its wire shape.
func NormalizeLayout(l store.WorkbenchLayout) LayoutPayload {
	p := LayoutPayload{Order: l.Order, Hidden: l.Hidden}
	if p.Order == nil {
		p.Order = []string{}
	}
	if p.Hidden == nil {
		p.Hidden = []string{}
	}
	if len(l.Spans) > 0 {
		p.Spans = l.Spans
	}
	if len(l.Side) > 0 {
		p.Side = l.Side
	}
	return p
}

// LayoutPrefSpec is a singleton preference spec for a layout row. stored reports whether the row
// exists (nothing is exported before the first save); syncSave writes without emitting to outbox.
func LayoutPrefSpec(id, label string, order int, stored func() bool, get func() (store.WorkbenchLayout, error), syncSave func(store.WorkbenchLayout) error) PrefEntitySpec {
	return PrefEntitySpec{
		ID: id, Label: label, Order: order,
		Export: func(ExportOpts) (any, bool, error) {
			if !stored() {
				return nil, false, nil
			}
			l, err := get()
			if err != nil {
				return nil, false, err
			}
			return NormalizeLayout(l), true, nil
		},
		Apply: func(raw json.RawMessage, _ ApplyOpts) (bool, error) {
			var p LayoutPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, err
			}
			err := syncSave(store.WorkbenchLayout{Order: p.Order, Hidden: p.Hidden, Spans: p.Spans, Side: p.Side})
			return err == nil, err
		},
	}
}

// KernelLayoutPrefSpec syncs the kernel workspace's home layout (app_settings["workbench_layout"]).
func KernelLayoutPrefSpec(st *store.Store, order int) PrefEntitySpec {
	return LayoutPrefSpec("workbench_layout", "首页工作台布局", order,
		func() bool { _, ok, _ := st.GetSetting("workbench_layout"); return ok },
		st.GetWorkbenchLayout, st.SyncSaveWorkbenchLayout)
}

// KernelSidebarPrefSpec syncs the module rail order (app_settings["sidebar_order"]).
func KernelSidebarPrefSpec(st *store.Store, order int) PrefEntitySpec {
	return LayoutPrefSpec("sidebar_order", "侧栏固定与排序", order,
		func() bool { _, ok, _ := st.GetSetting("sidebar_order"); return ok },
		st.GetSidebarOrder, st.SyncSaveSidebarOrder)
}
