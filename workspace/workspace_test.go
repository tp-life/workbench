package workspace

import (
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

type stubHomeMod struct {
	id     string
	blocks []module.HomeBlockSpec
}

func (s stubHomeMod) ID() string            { return s.id }
func (s stubHomeMod) Mount(r chi.Router)    {}
func (s stubHomeMod) Close() error          { return nil }
func (s stubHomeMod) HomeBlocks() []module.HomeBlockSpec { return s.blocks }

func TestDeclarativeHomeBlocksPersistAndSurviveToggle(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, _ := store.Open(filepath.Join(dir, "home.db"), cip)
	defer st.Close()

	enabled := map[string]bool{"alpha": true, "beta": true}
	modA := stubHomeMod{
		id:     "alpha",
		blocks: []module.HomeBlockSpec{{ID: "alpha-focus", Title: "Alpha Focus", Priority: 20, DefaultSpan: 6}},
	}
	modB := stubHomeMod{
		id:     "beta",
		blocks: []module.HomeBlockSpec{{ID: "beta-feed", Title: "Beta Feed", Priority: 30, DefaultSpan: 8}},
	}

	eng := New(st, func(id string) bool { return enabled[id] }, modA, modB)

	// Swap order: beta-feed before alpha-focus, and resize alpha-focus to 12.
	merged := eng.MergeLayout(store.WorkbenchLayout{}, Layout{
		Order: []string{"alerts", "beta-feed", "alpha-focus", "activity"},
		Spans: map[string]int{"alpha-focus": 12},
	})
	_ = st.SaveWorkbenchLayout(merged)

	// Disable beta temporarily, save an edit while beta is disabled, then re-enable beta.
	enabled["beta"] = false
	saved, _ := st.GetWorkbenchLayout()
	mergedWhileDisabled := eng.MergeLayout(saved, Layout{
		Order: []string{"alerts", "alpha-focus", "activity"},
		Spans: map[string]int{"alpha-focus": 12},
	})
	_ = st.SaveWorkbenchLayout(mergedWhileDisabled)

	enabled["beta"] = true
	finalSaved, _ := st.GetWorkbenchLayout()
	arranged, _ := eng.ArrangeLayout(finalSaved)

	foundBeta := false
	for _, id := range arranged.Order {
		if id == "beta-feed" {
			foundBeta = true
		}
	}
	if !foundBeta {
		t.Fatalf("expected beta-feed preserved across disable/re-enable, got %v", arranged.Order)
	}
	if arranged.Spans["alpha-focus"] != 12 {
		t.Fatalf("expected alpha-focus span=12 preserved, got %d", arranged.Spans["alpha-focus"])
	}
}

// Plugin / connector widgets come from DynamicBlocks: shown by default, movable to the sidebar,
// resizable and hideable, and the saved arrangement survives a reload and the plugin being
// disabled for a while.
func TestDynamicBlocksArrangeAndPersist(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, _ := store.Open(filepath.Join(dir, "home.db"), cip)
	defer st.Close()

	widgets := []string{"plugin:pomo:mini", "connector:tool:status"}
	eng := New(st, func(string) bool { return true })
	eng.DynamicBlocks = func() []string { return widgets }

	first, metas := eng.ArrangeLayout(store.WorkbenchLayout{})
	if !containsID(first.Order, "plugin:pomo:mini") || !containsID(first.Order, "connector:tool:status") {
		t.Fatalf("dynamic blocks missing from default order: %v", first.Order)
	}
	owner := map[string]string{}
	for _, m := range metas {
		owner[m.ID] = m.ModuleID
	}
	if owner["plugin:pomo:mini"] != "pomo" || owner["connector:tool:status"] != "tool" {
		t.Fatalf("owners: %v", owner)
	}

	merged := eng.MergeLayout(store.WorkbenchLayout{}, Layout{
		Order:  []string{"connector:tool:status", "alerts", "plugin:pomo:mini", "activity"},
		Hidden: []string{"connector:tool:status"},
		Spans:  map[string]int{"plugin:pomo:mini": 12},
		Side:   []string{"plugin:pomo:mini"},
	})
	_ = st.SaveWorkbenchLayout(merged)

	// The plugin is disabled, an edit is saved, then it comes back.
	widgets = []string{"connector:tool:status"}
	saved, _ := st.GetWorkbenchLayout()
	_ = st.SaveWorkbenchLayout(eng.MergeLayout(saved, Layout{Order: []string{"connector:tool:status", "alerts", "activity"}, Hidden: []string{"connector:tool:status"}}))
	widgets = []string{"plugin:pomo:mini", "connector:tool:status"}

	saved, _ = st.GetWorkbenchLayout()
	got, _ := eng.ArrangeLayout(saved)
	if len(got.Order) == 0 || got.Order[0] != "connector:tool:status" {
		t.Fatalf("order not kept: %v", got.Order)
	}
	if !containsID(got.Hidden, "connector:tool:status") || got.Spans["plugin:pomo:mini"] != 12 || !containsID(got.Side, "plugin:pomo:mini") {
		t.Fatalf("layout not kept: %+v", got)
	}
}
