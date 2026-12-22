// Layout cases carried over from the flagship home engine (saved layouts of long-lived installs).
package workspace

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tp-life/workbench/store"
)

func TestArrangeHomeCases(t *testing.T) {
	cases := []struct {
		name    string
		saved   store.WorkbenchLayout
		visible []string
		want    Layout
	}{
		{
			name:    "never saved keeps default order",
			visible: []string{"deploy", "local", "proxyd"},
			want:    Layout{Order: []string{"deploy", "local", "proxyd"}, Hidden: []string{}},
		},
		{
			name:    "saved order, newly enabled tool appended",
			saved:   store.WorkbenchLayout{Order: []string{"local", "deploy"}},
			visible: []string{"deploy", "local", "tailscale"},
			want:    Layout{Order: []string{"local", "deploy", "tailscale"}, Hidden: []string{}},
		},
		{
			name:    "disabled and removed modules skipped, hidden filtered to visible",
			saved:   store.WorkbenchLayout{Order: []string{"proxyd", "gone", "local", "deploy"}, Hidden: []string{"proxyd", "deploy"}},
			visible: []string{"deploy", "local"},
			want:    Layout{Order: []string{"local", "deploy"}, Hidden: []string{"deploy"}},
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

func TestMergeKeepsDisabledToolPosition(t *testing.T) {
	known := []string{"deploy", "local", "proxyd", "tailscale"}
	saved := store.WorkbenchLayout{Order: []string{"local", "proxyd", "deploy", "tailscale"}, Hidden: []string{"tailscale"}}

	// proxyd and tailscale are disabled; the user swaps deploy and local. Each disabled tool is
	// re-anchored after the module that preceded it: proxyd after local, tailscale after deploy.
	visible := []string{"deploy", "local"}
	got := Merge(saved, Layout{Order: []string{"deploy", "local"}}, visible, known)
	want := store.WorkbenchLayout{Order: []string{"deploy", "tailscale", "local", "proxyd"}, Hidden: []string{"tailscale"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Re-enabling proxyd shows it right after local again.
	if lay := Arrange(got, []string{"deploy", "local", "proxyd"}); !reflect.DeepEqual(lay.Order, []string{"deploy", "local", "proxyd"}) {
		t.Fatalf("arrange after enable: %v", lay.Order)
	}
}

func TestMergeLeadingDisabledAndUnknown(t *testing.T) {
	known := []string{"deploy", "local", "proxyd"}
	saved := store.WorkbenchLayout{Order: []string{"proxyd", "removed", "local", "deploy"}}
	got := Merge(saved, Layout{Order: []string{"deploy", "local"}, Hidden: []string{"local", "bogus"}}, []string{"deploy", "local"}, known)
	want := store.WorkbenchLayout{Order: []string{"proxyd", "deploy", "local"}, Hidden: []string{"local"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMergeEditOmitsVisibleModule(t *testing.T) {
	known := []string{"deploy", "local", "proxyd"}
	visible := []string{"deploy", "local", "proxyd"}
	// A stale UI that does not know proxyd yet must not drop it.
	got := Merge(store.WorkbenchLayout{}, Layout{Order: []string{"local", "deploy", "local"}}, visible, known)
	if want := []string{"local", "deploy", "proxyd"}; !reflect.DeepEqual(got.Order, want) {
		t.Fatalf("got %v, want %v", got.Order, want)
	}
}

func TestSpansArrangeAndMerge(t *testing.T) {
	known := []string{"alerts", "github-trending", "projects", "proxyd"}
	visible := []string{"alerts", "github-trending", "projects"}
	saved := store.WorkbenchLayout{
		Order: []string{"alerts", "github-trending", "projects", "proxyd"},
		Spans: map[string]int{"alerts": 12, "proxyd": 8, "bogus": 6},
	}

	// Arrange exposes only visible spans.
	arr := Arrange(saved, visible)
	if !reflect.DeepEqual(arr.Spans, map[string]int{"alerts": 12}) {
		t.Fatalf("arrange spans = %+v", arr.Spans)
	}

	// Merge updates visible spans, ignores invalid widths, and preserves disabled proxyd's span.
	merged := Merge(saved, Layout{
		Order: []string{"github-trending", "alerts", "projects"},
		Spans: map[string]int{"github-trending": 12, "alerts": 3, "projects": 5},
		Side:  []string{"github-trending"},
	}, visible, known)
	wantSpans := map[string]int{"github-trending": 12, "alerts": 3, "proxyd": 8}
	if !reflect.DeepEqual(merged.Spans, wantSpans) {
		t.Fatalf("merged spans = %+v, want %+v", merged.Spans, wantSpans)
	}
	if !reflect.DeepEqual(merged.Side, []string{"github-trending"}) {
		t.Fatalf("merged side = %+v", merged.Side)
	}

	// Disabled tool placed in Side keeps its Side placement across edits while disabled.
	// proxyd preceded by projects in savedSide -> order becomes [projects, proxyd, alerts].
	savedSide := store.WorkbenchLayout{
		Order: []string{"alerts", "projects", "proxyd"},
		Side:  []string{"proxyd"},
	}
	mergedSide := Merge(savedSide, Layout{Order: []string{"projects", "alerts"}, Side: []string{"alerts"}}, []string{"alerts", "projects"}, known)
	if !reflect.DeepEqual(mergedSide.Side, []string{"proxyd", "alerts"}) {
		t.Fatalf("preserved disabled side = %+v", mergedSide.Side)
	}
}

// Plugin blocks saved on another device (or while the plugin is disabled / not downloaded / the
// plugins sync module is off) keep their place, span and sidebar placement through a save here.
func TestMergeKeepsUnknownPluginBlocks(t *testing.T) {
	saved := store.WorkbenchLayout{
		Order:  []string{"schedule", "plugin:pomo:mini", "notes", "plugin:gone:x"},
		Hidden: []string{"plugin:gone:x"},
		Spans:  map[string]int{"plugin:pomo:mini": 3},
		Side:   []string{"plugin:pomo:mini"},
	}
	visible := []string{"schedule", "notes"}
	got := Merge(saved, Layout{Order: []string{"notes", "schedule"}}, visible, visible)
	want := []string{"notes", "plugin:gone:x", "schedule", "plugin:pomo:mini"} // re-inserted after their saved predecessors
	if strings.Join(got.Order, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v, want %v", got.Order, want)
	}
	if got.Spans["plugin:pomo:mini"] != 3 || len(got.Side) != 1 || len(got.Hidden) != 1 {
		t.Fatalf("plugin block placement lost: %+v", got)
	}
	// A visible plugin widget is arranged like any other block.
	arr := Arrange(got, []string{"schedule", "notes", "plugin:pomo:mini"})
	if !slicesContains(arr.Order, "plugin:pomo:mini") || len(arr.Side) != 1 {
		t.Fatalf("arrange: %+v", arr)
	}
}

func slicesContains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
