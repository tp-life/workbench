package workspace

import (
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// PluginBlockPrefix marks frontend plugin blocks ("plugin:<id>:<widget>") and rail entries
// ("plugin:<id>"). Merge always keeps them: a plugin can be known on another device (synced
// layout) before its row or files arrive here, or the plugins sync module may be off.
const PluginBlockPrefix = "plugin:"

// ConnectorBlockPrefix marks dynamic external connector blocks ("connector:<id>:<widget>") and
// rail entries ("connector:<id>"); kept like plugin blocks (the registration may arrive later
// through sync, or be pending local enablement on this device).
const ConnectorBlockPrefix = "connector:"

func isExternalBlock(id string) bool {
	return (strings.HasPrefix(id, PluginBlockPrefix) && len(id) > len(PluginBlockPrefix)) ||
		(strings.HasPrefix(id, ConnectorBlockPrefix) && len(id) > len(ConnectorBlockPrefix))
}

// Layout is the arrangement of the blocks currently shown on the workbench home page: Order lists
// every visible block in display order, Hidden is the subset the user collapsed, Spans holds
// per-block column widths (3, 4, 6, 8 or 12 in the 12-column grid) when customised, and Side is
// the subset of blocks stacked vertically in the right sidebar rail.
type Layout struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Spans  map[string]int `json:"spans,omitempty"`
	Side   []string       `json:"side,omitempty"`
}

// ValidSpan reports whether n is an allowed column span in the 12-column home grid.
func ValidSpan(n int) bool {
	return n == 3 || n == 4 || n == 6 || n == 8 || n == 12
}

func idSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// Arrange applies the saved layout to the visible blocks (given in default order): saved
// positions first, then blocks the layout does not mention yet (e.g. newly enabled modules).
// Saved IDs that are not visible are skipped.
func Arrange(saved store.WorkbenchLayout, visible []string) Layout {
	vis := idSet(visible)
	seen := map[string]bool{}
	out := Layout{Order: []string{}, Hidden: []string{}}
	for _, id := range saved.Order {
		if vis[id] && !seen[id] {
			seen[id] = true
			out.Order = append(out.Order, id)
		}
	}
	for _, id := range visible {
		if !seen[id] {
			seen[id] = true
			out.Order = append(out.Order, id)
		}
	}
	hidden := idSet(saved.Hidden)
	for _, id := range out.Order {
		if hidden[id] {
			out.Hidden = append(out.Hidden, id)
		}
	}
	if len(saved.Spans) > 0 {
		spans := map[string]int{}
		for _, id := range out.Order {
			if n := saved.Spans[id]; ValidSpan(n) {
				spans[id] = n
			}
		}
		if len(spans) > 0 {
			out.Spans = spans
		}
	}
	if len(saved.Side) > 0 {
		sideSet := idSet(saved.Side)
		var side []string
		for _, id := range out.Order {
			if sideSet[id] {
				side = append(side, id)
			}
		}
		if len(side) > 0 {
			out.Side = side
		}
	}
	return out
}

// Merge folds a layout edited in the UI (which only knows the visible blocks) into the saved
// one. Known-but-invisible blocks (disabled modules) keep their place, span and sidebar placement:
// each is re-inserted right after the block that preceded it in the saved order, so it returns
// there when re-enabled. IDs that are not known at all (removed modules) are dropped, except
// plugin/connector blocks, which are always kept.
func Merge(saved store.WorkbenchLayout, edit Layout, visible, known []string) store.WorkbenchLayout {
	vis, kn := idSet(visible), idSet(known)
	for _, id := range saved.Order {
		if isExternalBlock(id) {
			kn[id] = true
		}
	}

	// Visible part: the edited order, then any visible module the edit omitted.
	order := make([]string, 0, len(known))
	in := map[string]bool{}
	for _, id := range edit.Order {
		if vis[id] && !in[id] {
			in[id] = true
			order = append(order, id)
		}
	}
	for _, id := range Arrange(saved, visible).Order {
		if !in[id] {
			in[id] = true
			order = append(order, id)
		}
	}

	// Re-insert invisible known modules after their saved predecessor.
	leading := 0
	for i, id := range saved.Order {
		if vis[id] || !kn[id] || in[id] {
			continue
		}
		pos := -1
		for j := i - 1; j >= 0 && pos < 0; j-- {
			for k, cur := range order {
				if cur == saved.Order[j] {
					pos = k + 1
					break
				}
			}
		}
		if pos < 0 {
			pos = leading
			leading++
		}
		order = append(order, "")
		copy(order[pos+1:], order[pos:])
		order[pos] = id
		in[id] = true
	}

	hidden := []string{}
	editHidden := idSet(edit.Hidden)
	for _, id := range order {
		switch {
		case vis[id] && editHidden[id]:
			hidden = append(hidden, id)
		case !vis[id] && containsID(saved.Hidden, id):
			hidden = append(hidden, id)
		}
	}

	var spans map[string]int
	putSpan := func(id string, n int) {
		if !ValidSpan(n) {
			return
		}
		if spans == nil {
			spans = map[string]int{}
		}
		spans[id] = n
	}
	for _, id := range order {
		switch {
		case vis[id]:
			putSpan(id, edit.Spans[id])
		case !vis[id]:
			putSpan(id, saved.Spans[id])
		}
	}

	var side []string
	editSide := idSet(edit.Side)
	for _, id := range order {
		switch {
		case vis[id] && editSide[id]:
			side = append(side, id)
		case !vis[id] && containsID(saved.Side, id):
			side = append(side, id)
		}
	}
	return store.WorkbenchLayout{Order: order, Hidden: hidden, Spans: spans, Side: side}
}

func containsID(list []string, id string) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}
