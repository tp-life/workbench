package workspace

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

func TestArrange(t *testing.T) {
	cases := []struct {
		name    string
		saved   store.WorkbenchLayout
		visible []string
		want    Layout
	}{
		{
			name:    "never saved keeps default order",
			visible: []string{"alpha", "beta", "gamma"},
			want:    Layout{Order: []string{"alpha", "beta", "gamma"}, Hidden: []string{}},
		},
		{
			name:    "saved order, newly enabled module appended",
			saved:   store.WorkbenchLayout{Order: []string{"beta", "alpha"}},
			visible: []string{"alpha", "beta", "delta"},
			want:    Layout{Order: []string{"beta", "alpha", "delta"}, Hidden: []string{}},
		},
		{
			name:    "disabled and removed modules skipped, hidden filtered to visible",
			saved:   store.WorkbenchLayout{Order: []string{"gamma", "gone", "beta", "alpha"}, Hidden: []string{"gamma", "alpha"}},
			visible: []string{"alpha", "beta"},
			want:    Layout{Order: []string{"beta", "alpha"}, Hidden: []string{"alpha"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Arrange(c.saved, c.visible); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestMergeKeepsDisabledPositionAndExternalBlocks(t *testing.T) {
	known := []string{"alpha", "beta", "gamma", "delta"}
	saved := store.WorkbenchLayout{
		Order:  []string{"beta", "gamma", "alpha", "delta", "plugin:p:w", "connector:c:w"},
		Hidden: []string{"delta", "plugin:p:w"},
		Spans:  map[string]int{"gamma": 8, "connector:c:w": 4},
		Side:   []string{"delta", "plugin:p:w"},
	}

	visible := []string{"alpha", "beta"}
	got := Merge(saved, Layout{Order: []string{"alpha", "beta"}, Spans: map[string]int{"alpha": 12, "beta": 5}}, visible, known)
	wantOrder := []string{"alpha", "delta", "plugin:p:w", "connector:c:w", "beta", "gamma"}
	if strings.Join(got.Order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order = %v, want %v", got.Order, wantOrder)
	}
	if got.Spans["alpha"] != 12 || got.Spans["gamma"] != 8 || got.Spans["connector:c:w"] != 4 || got.Spans["beta"] != 0 {
		t.Fatalf("spans = %+v", got.Spans)
	}
	if len(got.Side) != 2 || len(got.Hidden) != 2 {
		t.Fatalf("side/hidden not preserved: %+v", got)
	}
}

func TestCollectHomeCatalogOrderingAndFeatures(t *testing.T) {
	sys := []module.HomeBlockSpec{
		{ID: "lead", Title: "Lead", Priority: 10, DefaultSpan: 12, Lead: true},
		{ID: ConnectorsSlot, Title: "Connectors", Priority: 50},
		{ID: "activity", Title: "Activity", Priority: 90, DefaultSide: true},
	}
	mod := stubHomeMod{
		id: "demo",
		blocks: []module.HomeBlockSpec{
			{ID: "demo-card", Title: "Demo", Priority: 30},
			{ID: "always-on", Title: "Always", Priority: 40, FeatureID: "-"},
		},
	}
	cat := CollectHomeCatalog(sys, mod)
	wantOrder := []string{"lead", "demo-card", "always-on", ConnectorsSlot, "activity"}
	if !reflect.DeepEqual(cat.Order, wantOrder) {
		t.Fatalf("order = %v, want %v", cat.Order, wantOrder)
	}
	if cat.BlockFeature["demo-card"] != "demo" || cat.BlockFeature["always-on"] != "" {
		t.Fatalf("BlockFeature = %+v", cat.BlockFeature)
	}
	if !reflect.DeepEqual(cat.LeadBlocks, []string{"lead"}) || !reflect.DeepEqual(cat.DefaultSide, []string{"activity"}) {
		t.Fatalf("lead=%v side=%v", cat.LeadBlocks, cat.DefaultSide)
	}
}
