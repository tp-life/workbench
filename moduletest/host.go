package moduletest

import (
	"testing"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/host"
)

// NewHost returns a throwaway kernel App (temp data directory, no sync engine, no extension host)
// and the host.Context it issues to moduleID, for unit-testing a host.Registrar module on its own:
// register it with app.Register and exercise it without any other business module present (every
// capability it consumes is then unavailable, which it must survive). Extra options are applied
// after the defaults. The App is closed when the test ends.
func NewHost(t testing.TB, moduleID string, opts ...workbench.Option) (*workbench.App, host.Context) {
	t.Helper()
	all := append([]workbench.Option{workbench.WithoutSync(), workbench.WithoutExtensions()}, opts...)
	app, err := workbench.New(workbench.BrandConfig{
		AppID:          "moduletest",
		AppName:        "ModuleTest",
		DefaultAddr:    "127.0.0.1:0",
		DefaultDataDir: t.TempDir(),
	}, all...)
	if err != nil {
		t.Fatalf("moduletest: new host: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app, app.HostContext(moduleID)
}
