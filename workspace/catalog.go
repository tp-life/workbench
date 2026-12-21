package workspace

import (
	"reflect"
	"sort"

	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// ConnectorsSlot marks where enabled external-tool cards sit in a home order by default.
const ConnectorsSlot = "@connectors"

// CatalogBundle holds the resolved home arrangement rules derived from declarative HomeContributor
// modules and host system blocks.
type CatalogBundle struct {
	Order        []string
	DefaultSide  []string
	LeadBlocks   []string
	BlockFeature map[string]string
	Specs        []module.HomeBlockSpec
}

// CollectHomeCatalog aggregates systemBlocks and every module implementing module.HomeContributor,
// sorts stably by Priority ascending, and derives default order, right-rail blocks, lead blocks,
// and block-to-feature ownership without manual lists in host main.go.
func CollectHomeCatalog(systemBlocks []module.HomeBlockSpec, contributors ...any) CatalogBundle {
	raw := make([]module.HomeBlockSpec, 0, len(systemBlocks)+len(contributors)*2)
	raw = append(raw, systemBlocks...)

	for _, c := range contributors {
		if c == nil {
			continue
		}
		hc, ok := c.(module.HomeContributor)
		if !ok {
			continue
		}
		fallbackFeature := ""
		rv := reflect.ValueOf(c)
		if m, ok := c.(module.Module); ok && !(rv.Kind() == reflect.Ptr && rv.IsNil()) {
			fallbackFeature = m.ID()
		}
		for _, sp := range hc.HomeBlocks() {
			if sp.ID == "" {
				continue
			}
			if sp.FeatureID == "-" {
				sp.FeatureID = ""
			} else if sp.FeatureID == "" && fallbackFeature != "" {
				sp.FeatureID = fallbackFeature
			}
			if sp.DefaultSpan == 0 {
				sp.DefaultSpan = 6
			}
			if sp.Priority == 0 {
				sp.Priority = 100
			}
			raw = append(raw, sp)
		}
	}

	sort.SliceStable(raw, func(i, j int) bool {
		return raw[i].Priority < raw[j].Priority
	})

	out := CatalogBundle{
		Order:        make([]string, 0, len(raw)),
		DefaultSide:  []string{},
		LeadBlocks:   []string{},
		BlockFeature: map[string]string{},
		Specs:        make([]module.HomeBlockSpec, 0, len(raw)),
	}
	seen := map[string]bool{}
	for _, sp := range raw {
		if seen[sp.ID] {
			continue
		}
		seen[sp.ID] = true
		out.Order = append(out.Order, sp.ID)
		if sp.DefaultSide {
			out.DefaultSide = append(out.DefaultSide, sp.ID)
		}
		if sp.Lead {
			out.LeadBlocks = append(out.LeadBlocks, sp.ID)
		}
		if sp.FeatureID != "" {
			out.BlockFeature[sp.ID] = sp.FeatureID
		}
		if sp.ID != ConnectorsSlot {
			out.Specs = append(out.Specs, sp)
		}
	}
	return out
}
