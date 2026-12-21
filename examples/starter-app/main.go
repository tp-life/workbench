// Command starter-app ("StarterHub") is a standalone custom application built on top of the
// extracted Workbench Host Kernel (`github.com/tp-life/dashbord/pkg/workbench`).
//
// It runs alongside `dashbord` on the same machine with zero port, SQLite, cookie, or localStorage
// collisions:
//   - Default Listen Addr : 127.0.0.1:9627
//   - Isolated Data Dir   : ~/.starter-hub/ (starter-hub.db, starter-hub.lock, master.key)
//   - Env Override Prefix : STARTER_HUB_ADDR, STARTER_HUB_DATA_DIR, STARTER_HUB_PROFILE
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/tp-life/dashbord/examples/starter-app/modules/bookmarks"
	"github.com/tp-life/dashbord/examples/starter-app/modules/pomodoro"
	"github.com/tp-life/dashbord/examples/starter-app/webui"
	"github.com/tp-life/dashbord/pkg/workbench"
	"github.com/tp-life/dashbord/pkg/workbench/datadir"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

var version = "0.1.0"

func main() {
	app, err := workbench.New(workbench.BrandConfig{
		AppID:        "starter-hub",
		AppName:      "StarterHub",
		Tagline:      "基于 Workbench Host Kernel 独立构建的灵感书签与专注电台",
		Version:      version,
		DefaultAddr:  "127.0.0.1:9627",
		PrimaryColor: "#0d9488",
		WebFS:        webui.FS(),
	})
	if errors.Is(err, datadir.ErrLocked) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitLocked)
	}
	if errors.Is(err, store.ErrSchemaTooNew) || errors.Is(err, store.ErrModuleSchemaTooNew) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init StarterHub: %v", err)
	}

	bm, err := bookmarks.New(app.Store(), app.Events(), app.Broker())
	if err != nil {
		log.Fatalf("init bookmarks module: %v", err)
	}
	pomo := pomodoro.New(app.Store())

	if err := app.Register(bm, pomo); err != nil {
		log.Fatalf("register modules: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil {
		log.Fatalf("StarterHub stopped with error: %v", err)
	}
}
