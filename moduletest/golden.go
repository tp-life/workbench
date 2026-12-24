package moduletest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// UpdateGoldenEnv, when set to 1, makes GoldenJSON (re)write its files instead of comparing.
const UpdateGoldenEnv = "WORKBENCH_UPDATE_GOLDEN"

// GoldenJSON locks the JSON wire shape of v (a capability request or response sample) to the file
// at path, normally testdata/contract/<capability id>.<req|res>.json. A published .v1 capability
// may only gain optional fields: when the shape changes, either the change is compatible (re-run
// with WORKBENCH_UPDATE_GOLDEN=1 and review the diff) or it needs a new .v2 capability.
func GoldenJSON(t testing.TB, path string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("golden %s: marshal: %v", path, err)
	}
	got = append(got, '\n')
	if os.Getenv(UpdateGoldenEnv) == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden %s: %v (run with %s=1 to create it)", path, err, UpdateGoldenEnv)
	}
	if !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(want)) {
		t.Fatalf("golden %s: wire shape changed.\n--- want\n%s\n--- got\n%s\nA .v1 capability may only add optional fields; re-run with %s=1 if this change is compatible, otherwise publish a .v2.", path, want, got, UpdateGoldenEnv)
	}
}
