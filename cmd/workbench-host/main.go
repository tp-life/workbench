// Command workbench-host is the pure Blank Host binary of the Workbench Kernel.
//
// It can run directly as a clean minimal workbench or load a declarative `--distro distro.json`
// file so non-Go creators can ship their own branded workbench without compiling Go code.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/tp-life/dashbord/pkg/workbench"
	"github.com/tp-life/dashbord/pkg/workbench/datadir"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Println("workbench-host", version)
		return
	}

	flags := flag.NewFlagSet("workbench-host", flag.ExitOnError)
	distroPath := flags.String("distro", "", "path to optional distro.json for zero-compile custom branding")
	parentPID := flags.Int("parent-pid", 0, "exit gracefully when this parent process exits")
	masterKeyFD := flags.Int("master-key-fd", -1, "read 32-byte master key from this pipe fd")
	_ = flags.Parse(os.Args[1:])

	brand := workbench.BrandConfig{
		AppID:       "workbench-host",
		AppName:     "Workbench Host",
		Tagline:     "通用模块化工作台宿主内核",
		Version:     version,
		DefaultAddr: "127.0.0.1:9620",
	}
	var opts []workbench.Option
	if *parentPID > 0 {
		opts = append(opts, workbench.WithParentPID(*parentPID))
	}
	if *masterKeyFD >= 0 {
		opts = append(opts, workbench.WithMasterKeyFD(*masterKeyFD))
	}

	if *distroPath != "" {
		d, err := workbench.LoadDistroFile(*distroPath)
		if err != nil {
			log.Fatalf("load distro: %v", err)
		}
		brand = d.Brand
		if brand.Version == "" {
			brand.Version = version
		}
		if len(d.HomeBlocks) > 0 {
			opts = append(opts, workbench.WithExtraHomeBlocks(d.HomeBlocks...))
		}
	}

	app, err := workbench.New(brand, opts...)
	if errors.Is(err, datadir.ErrLocked) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitLocked)
	}
	if errors.Is(err, store.ErrSchemaTooNew) || errors.Is(err, store.ErrModuleSchemaTooNew) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init workbench-host: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
