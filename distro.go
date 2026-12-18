package workbench

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// DistroManifest defines a zero-compile custom workbench distribution (Mode B).
// Non-Go builders can launch `workbench-host --distro distro.json` to brand their own workbench,
// set custom ports/directories, pre-seed home cards, and register external connectors.
type DistroManifest struct {
	Brand       BrandConfig            `json:"brand"`
	HomeBlocks  []module.HomeBlockSpec `json:"home_blocks,omitempty"`
	Connectors  []DistroConnectorSeed  `json:"connectors,omitempty"`
	WelcomeNote string                 `json:"welcome_note,omitempty"`
}

type DistroConnectorSeed struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`
	SyncMode string `json:"sync_mode,omitempty"`
}

func LoadDistroFile(path string) (*DistroManifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read distro file %q: %w", path, err)
	}
	var d DistroManifest
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDistro, err)
	}
	if d.Brand.AppID == "" {
		return nil, fmt.Errorf("%w: brand.app_id is required", ErrInvalidDistro)
	}
	return &d, nil
}
