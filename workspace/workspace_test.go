package workspace

import (
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/store"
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
