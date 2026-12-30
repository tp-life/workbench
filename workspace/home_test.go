package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

type sumMod struct{ id, title string }

func (m sumMod) ID() string       { return m.id }
func (m sumMod) Mount(chi.Router) {}
func (m sumMod) Close() error     { return nil }
func (m sumMod) Manifest() module.Manifest {
	return module.Manifest{ID: m.id, Title: m.title}
}
func (m sumMod) Summary(context.Context) (module.Summary, error) {
	return module.Summary{Headline: m.title + " ok"}, nil
}

type fakeExtras struct{ mans []module.Manifest }

func (f fakeExtras) Manifests() []module.Manifest { return f.mans }
func (f fakeExtras) Summaries(context.Context) []module.Summary {
	var out []module.Summary
	for _, m := range f.mans {
		if m.Enabled {
			out = append(out, module.Summary{ModuleID: m.ID, Title: m.Title, Kind: "connector"})
		}
	}
	return out
}

func openHomeStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, err := store.Open(filepath.Join(dir, "home.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func homeDo(t *testing.T, r http.Handler, method, path, body string, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

// Extra modules (host integrations) join the summary at the ConnectorsSlot, their full state list is
// served as "connectors", runtime widgets join the layout and runtime pages the rail.
func TestHomeExtrasDynamicBlocksAndSidebar(t *testing.T) {
	st := openHomeStore(t)
	extras := fakeExtras{mans: []module.Manifest{{ID: "tool-a", Title: "A", Enabled: true}, {ID: "tool-b", Title: "B"}}}
	h := NewHome(st, extras, sumMod{"alpha", "Alpha"}, sumMod{"beta", "Beta"})
	h.SetHomeOrder("alerts", "alpha", ConnectorsSlot, "beta", "activity")
	h.SetDefaultSide("activity")
	h.DynamicBlocks = func() []string { return []string{"plugin:pomo:mini"} }
	h.DynamicPages = func() []string { return []string{"pomo"} }
	h.ExtraStates = func(context.Context) any { return extras.mans }
	r := chi.NewRouter()
	h.Mount(r)

	var sum struct {
		Summaries  []module.Summary  `json:"summaries"`
		Layout     Layout            `json:"layout"`
		Connectors []module.Manifest `json:"connectors"`
	}
	homeDo(t, r, http.MethodGet, "/workspace/summary", "", &sum)
	if got := strings.Join(sum.Layout.Order, ","); got != "alerts,alpha,tool-a,beta,activity,plugin:pomo:mini" {
		t.Fatalf("order = %s", got)
	}
	if strings.Join(sum.Layout.Side, ",") != "activity" || len(sum.Connectors) != 2 || len(sum.Summaries) != 3 {
		t.Fatalf("summary = %+v", sum)
	}

	var side SidebarState
	homeDo(t, r, http.MethodGet, "/workspace/sidebar", "", &side)
	if got := strings.Join(side.Order, ","); got != "alpha,beta,tool-a,pomo" || len(side.Explicit) != 0 {
		t.Fatalf("sidebar = %+v", side)
	}
	homeDo(t, r, http.MethodPut, "/workspace/sidebar", `{"order":["pomo","alpha"],"hidden":["beta"]}`, &side)
	if side.Order[0] != "pomo" || strings.Join(side.Hidden, ",") != "beta" {
		t.Fatalf("saved sidebar = %+v", side)
	}
	saved, _ := st.GetSidebarOrder()
	if strings.Join(saved.Order, ",") == "" {
		t.Fatal("sidebar order not persisted")
	}
	// The rail order is a preferences item for multi-device sync.
	if n, _ := st.CountSyncOutbox(); n["preferences"] == 0 {
		t.Fatal("sidebar save did not queue a sync change")
	}
}

// A layout saved before home-only widgets existed keeps the user's order of module cards while the
// widgets and LegacyFixedBlocks take their default slots; lead blocks are prepended once.
func TestHomeLegacyUpgradeAndLeadBlocks(t *testing.T) {
	st := openHomeStore(t)
	h := NewHome(st, nil, sumMod{"alpha", "Alpha"}, sumMod{"beta", "Beta"}, sumMod{"gamma", "Gamma"})
	h.SetHomeOrder("intro", "alpha", "beta", "gamma", "feed")
	h.SetLeadBlocks("intro")
	h.LegacyFixedBlocks = []string{"alpha"}
	_ = st.SaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"gamma", "alpha", "beta"}})
	r := chi.NewRouter()
	h.Mount(r)

	var l Layout
	homeDo(t, r, http.MethodGet, "/workspace/layout", "", &l)
	if got := strings.Join(l.Order, ","); got != "intro,alpha,gamma,beta,feed" {
		t.Fatalf("upgraded order = %s", got)
	}

	// Saved with the widgets present: the user's arrangement wins from now on.
	homeDo(t, r, http.MethodPut, "/workspace/layout", `{"order":["feed","beta","alpha","gamma"],"hidden":["intro"]}`, &l)
	homeDo(t, r, http.MethodGet, "/workspace/layout", "", &l)
	if got := strings.Join(l.Order, ","); !strings.HasPrefix(got, "feed,beta,alpha,gamma") || strings.Join(l.Hidden, ",") != "intro" {
		t.Fatalf("saved layout = %+v", l)
	}
}

// Blocks of a disabled feature are skipped but keep their saved slot.
func TestHomeFeatureGateKeepsSlots(t *testing.T) {
	st := openHomeStore(t)
	enabled := map[string]bool{"alpha": true, "beta": true}
	h := NewHome(st, nil, sumMod{"alpha", "Alpha"}, sumMod{"beta", "Beta"})
	h.SetHomeOrder("alpha", "beta", "beta-chart")
	h.BlockFeature = map[string]string{"beta-chart": "beta"}
	h.FeatureEnabled = func(id string) bool { return enabled[id] }
	r := chi.NewRouter()
	h.Mount(r)

	var l Layout
	homeDo(t, r, http.MethodPut, "/workspace/layout", `{"order":["beta-chart","beta","alpha"]}`, &l)
	enabled["beta"] = false
	h.Invalidate()
	homeDo(t, r, http.MethodPut, "/workspace/layout", `{"order":["alpha"]}`, &l)
	if strings.Join(l.Order, ",") != "alpha" {
		t.Fatalf("disabled blocks visible: %v", l.Order)
	}
	enabled["beta"] = true
	homeDo(t, r, http.MethodGet, "/workspace/layout", "", &l)
	if got := strings.Join(l.Order, ","); got != "beta-chart,beta,alpha" {
		t.Fatalf("slots not kept: %s", got)
	}
}

type slowCountMod struct {
	id    string
	calls atomic.Int32
	delay time.Duration
}

func (m *slowCountMod) ID() string       { return m.id }
func (m *slowCountMod) Mount(chi.Router) {}
func (m *slowCountMod) Close() error     { return nil }
func (m *slowCountMod) Manifest() module.Manifest {
	return module.Manifest{ID: m.id, Title: m.id}
}
func (m *slowCountMod) Summary(context.Context) (module.Summary, error) {
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	n := m.calls.Add(1)
	return module.Summary{Headline: strings.Repeat("x", int(n))}, nil
}

func TestHomeSummaryStaleWhileRevalidateAndInvalidate(t *testing.T) {
	st := openHomeStore(t)
	mod := &slowCountMod{id: "alpha", delay: 40 * time.Millisecond}
	h := NewHome(st, nil, mod)

	// Cold call computes synchronously.
	r1, err := h.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if mod.calls.Load() != 1 || r1.Summaries[0].Headline != "x" {
		t.Fatalf("cold summary unexpected: calls=%d headline=%q", mod.calls.Load(), r1.Summaries[0].Headline)
	}

	// MarkStale serves the cached snapshot immediately and refreshes in the background.
	h.MarkStale()
	start := time.Now()
	r2, err := h.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) >= 35*time.Millisecond {
		t.Fatalf("MarkStale should return immediately (SWR), took %v", time.Since(start))
	}
	if r2.Summaries[0].Headline != "x" {
		t.Fatalf("expected stale headline 'x', got %q", r2.Summaries[0].Headline)
	}
	// Wait for background refresh to complete.
	deadline := time.Now().Add(time.Second)
	for mod.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if mod.calls.Load() != 2 {
		t.Fatalf("background refresh did not complete, calls=%d", mod.calls.Load())
	}
	// Next call serves the refreshed snapshot immediately.
	r3, err := h.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if r3.Summaries[0].Headline != "xx" {
		t.Fatalf("expected refreshed headline 'xx', got %q", r3.Summaries[0].Headline)
	}

	// Hard Invalidate forces synchronous recompute on the next call.
	h.Invalidate()
	r4, err := h.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if r4.Summaries[0].Headline != "xxx" || mod.calls.Load() != 3 {
		t.Fatalf("expected synchronous recompute after Invalidate, calls=%d headline=%q", mod.calls.Load(), r4.Summaries[0].Headline)
	}
}
