package datadir

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestAcquireExclusiveAndHolder(t *testing.T) {
	dir := t.TempDir()
	l, _, err := Acquire(dir, "app.lock", Holder{AppID: "demo", PID: 1234, Addr: "127.0.0.1:9527", ConsoleAddr: "127.0.0.1:9528", Version: "v1"})
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	_, other, err := Acquire(dir, "app.lock", Holder{PID: 1, Addr: "x"})
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire: want ErrLocked, got %v", err)
	}
	if other == nil || other.PID != 1234 || other.Addr != "127.0.0.1:9527" || other.ConsoleAddr != "127.0.0.1:9528" {
		t.Fatalf("holder = %+v", other)
	}
	l.Release()
	l2, _, err := Acquire(dir, "app.lock", Holder{PID: 2, Addr: "127.0.0.1:1"})
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	defer l2.Release()
	if h, _ := ReadHolder(dir, "app.lock"); h == nil || h.PID != 2 {
		t.Fatalf("holder after re-acquire = %+v", h)
	}
}

func TestAcquireAcrossProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix only")
	}
	if os.Getenv("WB_DATADIR_LOCK_CHILD") != "" {
		dir := os.Getenv("WB_DATADIR_LOCK_CHILD")
		_, _, err := Acquire(dir, "app.lock", Holder{PID: os.Getpid()})
		if errors.Is(err, ErrLocked) {
			os.Exit(ExitLocked)
		}
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	l, _, err := Acquire(dir, "app.lock", Holder{PID: os.Getpid(), Addr: "a"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAcquireAcrossProcesses$")
	cmd.Env = append(os.Environ(), "WB_DATADIR_LOCK_CHILD="+dir)
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != ExitLocked {
		t.Fatalf("child exit = %v, want %d", err, ExitLocked)
	}
}

func TestIDStableAndOpaque(t *testing.T) {
	dir := t.TempDir()
	a, b := ID(dir), ID(filepath.Join(dir, "x", ".."))
	if a != b || len(a) != 16 {
		t.Fatalf("ID not stable: %q vs %q", a, b)
	}
	if ID(dir+"2") == a {
		t.Fatal("different dirs share an ID")
	}
	if _, err := strconv.ParseUint(a, 16, 64); err != nil {
		t.Fatalf("ID not hex: %q", a)
	}
}
