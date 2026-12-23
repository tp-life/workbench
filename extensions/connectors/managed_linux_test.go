//go:build linux

package connectors

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestManagedParentProcess plays a main process that supervises one connector and then hangs
// (WB_TEST_PARENT marks the launch from TestManagedNoOrphanAfterParentCrash).
func TestManagedParentProcess(t *testing.T) {
	dir := os.Getenv("WB_TEST_PARENT")
	if dir == "" {
		return
	}
	s := &Supervisor{RunDir: filepath.Join(dir, "run"), LogDir: filepath.Join(dir, "logs"), DataRoot: filepath.Join(dir, "data")}
	exe, _ := os.Executable()
	if err := s.StartWait(context.Background(), ProcSpec{ID: "orphan", Exec: exe, Args: helperArgs("serve"), HealthPath: "/healthz"}); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	fmt.Println("child", s.Status("orphan").PID)
	select {}
}

func TestManagedNoOrphanAfterParentCrash(t *testing.T) {
	cmd := exec.Command(testExe(t), "-test.run=^TestManagedParentProcess$")
	cmd.Env = append(os.Environ(), "WB_TEST_PARENT="+shortDir(t))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	sc := bufio.NewScanner(out)
	child := 0
	deadline := time.After(10 * time.Second)
	lines := make(chan string)
	go func() {
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for child == 0 {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("parent exited early")
			}
			if v, ok := strings.CutPrefix(l, "child "); ok {
				child, _ = strconv.Atoi(v)
			}
		case <-deadline:
			t.Fatal("parent did not start the child")
		}
	}
	if !alive(child) {
		t.Fatal("child not running")
	}
	_ = cmd.Process.Kill() // the main process crashes: no graceful stop runs
	waitFor(t, "child gone after parent crash (Pdeathsig)", 5*time.Second, func() bool { return !alive(child) })
}
