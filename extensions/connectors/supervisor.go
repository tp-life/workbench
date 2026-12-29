package connectors

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/module"
)

/*
 * Managed connector supervisor (workbench-managed-v1).
 *
 * A managed connector is a packaged program the host installed itself (GitHub release or local
 * archive, package_install.go). The supervisor runs it as a child of the main process:
 *
 *   - transport: a Unix domain socket under <data>/run (0600, no port) when the program supports
 *     it and the platform has them, else a free loopback TCP port;
 *   - environment: a minimal allow-listed environment plus WORKBENCH_TRANSPORT,
 *     WORKBENCH_LISTEN_UNIX / WORKBENCH_LISTEN_ADDR, WORKBENCH_AUTH_TOKEN (fresh 32-byte token per
 *     launch, only ever in memory and injected by the proxy), WORKBENCH_DATA_DIR and
 *     WORKBENCH_PARENT_PID. Secrets never go through argv;
 *   - ready: the health path answers (or the address accepts connections); a TCP program may
 *     instead listen on 127.0.0.1:0 and print {"ready":true,"addr":"127.0.0.1:<port>"} on stdout;
 *   - lifecycle: follows the main process. Its own process group (Linux also Pdeathsig), SIGTERM
 *     to the group on stop, SIGKILL after graceful_timeout_sec;
 *   - crashes: restarted after 1s → 2s → 5s → 15s; 5 crashes within 60s open the circuit
 *     (state crashed, no more restarts until the user starts it again);
 *   - logs: stdout / stderr go to <data>/logs/connectors/<id>.log, rotated at 5 MiB.
 */

// Managed process states.
const (
	ProcStarting = "starting"
	ProcRunning  = "running"
	ProcBackoff  = "backoff"
	ProcCrashed  = "crashed"
	ProcStopped  = "stopped"
)

const (
	defaultLogMax     = 5 << 20
	maxSocketPathLen  = 100
	readyPollInterval = 150 * time.Millisecond
)

var defaultBackoff = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second}

// ProcSpec is how to launch one managed connector.
type ProcSpec struct {
	ID      string
	Name    string
	Version string
	Exec    string
	Args    []string
	WorkDir string
	// Transports the program supports and the preferred one (manifest runtime section).
	Transports []string
	Preferred  string
	// HealthPath is probed for readiness (empty: the address accepting a connection is enough).
	HealthPath   string
	Graceful     time.Duration
	ReadyTimeout time.Duration
	// Env adds environment entries (tests); the host never forwards its own environment.
	Env []string
}

// ProcStatus is the observable state of a managed connector process.
type ProcStatus struct {
	State     string     `json:"state"`
	PID       int        `json:"pid,omitempty"`
	Transport string     `json:"transport,omitempty"`
	Version   string     `json:"version,omitempty"`
	Restarts  int        `json:"restarts"`
	Crashes   int        `json:"recent_crashes"`
	LastError string     `json:"last_error,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	ExitedAt  *time.Time `json:"exited_at,omitempty"`
}

// Supervisor runs managed connectors as child processes of the main process.
type Supervisor struct {
	RunDir   string // sockets (<data>/run)
	LogDir   string // rolling logs (<data>/logs/connectors)
	DataRoot string // per-connector data directories (<data>/connectors-data)

	// Backoff, CrashWindow, CrashLimit and LogMax override the defaults (tests).
	Backoff     []time.Duration
	CrashWindow time.Duration
	CrashLimit  int
	LogMax      int64
	// OnChange is called (in its own goroutine) after a process changed state.
	OnChange func(id string, st ProcStatus, prev string)

	mu     sync.Mutex
	procs  map[string]*proc
	closed bool
}

type proc struct {
	spec ProcSpec
	log  *rollingLog

	mu        sync.Mutex
	st        ProcStatus
	transport string
	addr      string // socket path or host:port
	token     string
	rt        *http.Transport
	crashes   []time.Time

	stopReq  chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

func (s *Supervisor) backoff(n int) time.Duration {
	b := s.Backoff
	if len(b) == 0 {
		b = defaultBackoff
	}
	if n >= len(b) {
		n = len(b) - 1
	}
	if n < 0 {
		n = 0
	}
	return b[n]
}

func (s *Supervisor) crashWindow() time.Duration {
	if s.CrashWindow > 0 {
		return s.CrashWindow
	}
	return 60 * time.Second
}

func (s *Supervisor) crashLimit() int {
	if s.CrashLimit > 0 {
		return s.CrashLimit
	}
	return 5
}

// DataDir is the private data directory of a managed connector.
func (s *Supervisor) DataDir(id string) string { return filepath.Join(s.DataRoot, id) }

// LogPath is the rolling log file of a managed connector.
func (s *Supervisor) LogPath(id string) string { return filepath.Join(s.LogDir, id+".log") }

// Start launches the connector in the background (no-op while it is already starting or
// running). A crashed or stopped connector is started again with a fresh crash counter.
func (s *Supervisor) Start(spec ProcSpec) error {
	_, err := s.start(spec, nil)
	return err
}

// StartWait 按 spec（ProcSpec）启动连接器，用 ctx（context.Context）控制首次就绪等待。
// 已经运行或成功就绪时返回 nil，取消时停止进程并返回上下文错误。
// 首次启动失败时待旧进程清理完成再返回原错误，调用方可以立即重试或回滚。
func (s *Supervisor) StartWait(ctx context.Context, spec ProcSpec) error {
	first := make(chan error, 1)
	p, err := s.start(spec, first)
	if err != nil {
		return err
	}
	if p == nil {
		return nil // already running
	}
	select {
	case err := <-first:
		if err != nil {
			// runOnce 在监督循环设置停止状态、关闭日志之前就会报告启动失败。
			// 此时立即重启会被 start 当作已有实例而忽略。只有首次失败才等待
			// 当前实例退出，成功时循环仍需常驻，不能等待它结束。
			<-p.done
		}
		return err
	case <-ctx.Done():
		s.Stop(spec.ID)
		return ctx.Err()
	}
}

func (s *Supervisor) start(spec ProcSpec, first chan error) (*proc, error) {
	if spec.ID == "" || spec.Exec == "" {
		return nil, errors.New("托管连接器缺少 ID 或可执行文件")
	}
	if spec.Graceful <= 0 {
		spec.Graceful = 10 * time.Second
	}
	if spec.ReadyTimeout <= 0 {
		spec.ReadyTimeout = 20 * time.Second
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("主进程正在退出")
	}
	if s.procs == nil {
		s.procs = map[string]*proc{}
	}
	if old := s.procs[spec.ID]; old != nil {
		select {
		case <-old.done:
		default:
			s.mu.Unlock()
			return nil, nil // the loop is alive (starting / running / backing off)
		}
	}
	p := &proc{spec: spec, stopReq: make(chan struct{}), done: make(chan struct{}), st: ProcStatus{State: ProcStarting, Version: spec.Version}}
	if old := s.procs[spec.ID]; old != nil {
		p.st.Restarts = old.status().Restarts
	}
	p.log = newRollingLog(s.LogPath(spec.ID), s.LogMax)
	s.procs[spec.ID] = p
	s.mu.Unlock()
	module.Go("extconn", "managed:"+spec.ID, func() { s.loop(p, first) })
	return p, nil
}

func (s *Supervisor) get(id string) *proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.procs[id]
}

// Known reports whether the supervisor has (or had, until Remove) a process for id.
func (s *Supervisor) Known(id string) bool { return s.get(id) != nil }

// IDs lists the connectors the supervisor knows.
func (s *Supervisor) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.procs))
	for id := range s.procs {
		out = append(out, id)
	}
	return out
}

// Status reports the process state (stopped when unknown).
func (s *Supervisor) Status(id string) ProcStatus {
	if p := s.get(id); p != nil {
		return p.status()
	}
	return ProcStatus{State: ProcStopped}
}

func (p *proc) status() ProcStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.st
	st.Transport = p.transport
	return st
}

// Stop stops the process (SIGTERM, SIGKILL after the graceful timeout) and waits for it.
func (s *Supervisor) Stop(id string) {
	p := s.get(id)
	if p == nil {
		return
	}
	p.stopOnce.Do(func() { close(p.stopReq) })
	select {
	case <-p.done:
	case <-time.After(p.spec.Graceful + 10*time.Second):
		log.Printf("[extconn] 托管连接器 %s 停止超时", id)
	}
}

// Remove stops the process and forgets it.
func (s *Supervisor) Remove(id string) {
	s.Stop(id)
	s.mu.Lock()
	delete(s.procs, id)
	s.mu.Unlock()
}

// StopAll stops every process concurrently (main process shutdown); no start is accepted after.
func (s *Supervisor) StopAll() {
	s.mu.Lock()
	s.closed = true
	ids := make([]string, 0, len(s.procs))
	for id := range s.procs {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			s.Stop(id)
		}(id)
	}
	wg.Wait()
}

// Endpoint returns the transport reaching a running connector and its auth token.
func (s *Supervisor) Endpoint(id string) (http.RoundTripper, string, bool) {
	p := s.get(id)
	if p == nil {
		return nil, "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rt == nil || (p.st.State != ProcRunning && p.st.State != ProcStarting) {
		return nil, "", false
	}
	return p.rt, p.token, true
}

// Logs returns up to n trailing lines of the connector's log.
func (s *Supervisor) Logs(id string, n int) []string {
	if p := s.get(id); p != nil {
		return p.log.tail(n)
	}
	return (&rollingLog{path: s.LogPath(id)}).tail(n)
}

func (s *Supervisor) setState(p *proc, mut func(st *ProcStatus)) {
	p.mu.Lock()
	prev := p.st.State
	mut(&p.st)
	st := p.st
	st.Transport = p.transport
	p.mu.Unlock()
	if st.State != prev && s.OnChange != nil {
		id := p.spec.ID
		module.Go("extconn", "managed-change:"+id, func() { s.OnChange(id, st, prev) })
	}
}

// loop launches the program, restarts it after crashes with backoff and opens the circuit after
// too many crashes. first (StartWait) receives the first launch's result.
func (s *Supervisor) loop(p *proc, first chan error) {
	defer close(p.done)
	defer p.log.close()
	for attempt := 0; ; attempt++ {
		var report chan error
		if attempt == 0 {
			report = first
		}
		stopped, reached, err := s.runOnce(p, report)
		now := time.Now()
		if stopped {
			s.setState(p, func(st *ProcStatus) { st.State, st.PID, st.ExitedAt = ProcStopped, 0, &now })
			return
		}
		if report != nil && !reached {
			// StartWait: the caller decides (rollback); never restart on our own.
			s.setState(p, func(st *ProcStatus) { st.State, st.PID, st.LastError, st.ExitedAt = ProcStopped, 0, err.Error(), &now })
			return
		}
		p.mu.Lock()
		cut := now.Add(-s.crashWindow())
		kept := p.crashes[:0]
		for _, t := range p.crashes {
			if t.After(cut) {
				kept = append(kept, t)
			}
		}
		p.crashes = append(kept, now)
		n := len(p.crashes)
		p.mu.Unlock()
		p.log.line("supervisor", fmt.Sprintf("进程异常退出：%v", err))
		if n >= s.crashLimit() {
			p.log.line("supervisor", fmt.Sprintf("%s 内连续崩溃 %d 次，已停止自动重启", s.crashWindow(), n))
			s.setState(p, func(st *ProcStatus) {
				st.State, st.PID, st.Crashes, st.ExitedAt = ProcCrashed, 0, n, &now
				st.LastError = fmt.Sprintf("%s 内连续崩溃 %d 次，已停止自动重启：%v", s.crashWindow(), n, err)
			})
			return
		}
		delay := s.backoff(n - 1)
		s.setState(p, func(st *ProcStatus) {
			st.State, st.PID, st.Crashes, st.LastError, st.ExitedAt = ProcBackoff, 0, n, err.Error(), &now
		})
		select {
		case <-p.stopReq:
			s.setState(p, func(st *ProcStatus) { st.State = ProcStopped })
			return
		case <-time.After(delay):
		}
		s.setState(p, func(st *ProcStatus) { st.State = ProcStarting; st.Restarts++ })
	}
}

// pickTransport chooses the transport and its address for one launch.
func (s *Supervisor) pickTransport(spec ProcSpec) (transport, addr string, err error) {
	has := func(t string) bool {
		if len(spec.Transports) == 0 {
			return t == "tcp"
		}
		for _, x := range spec.Transports {
			if x == t {
				return true
			}
		}
		return false
	}
	unixOK := runtime.GOOS != "windows" && has("unix")
	if unixOK && (spec.Preferred == "unix" || !has("tcp")) {
		if err := os.MkdirAll(s.RunDir, 0o700); err != nil {
			return "", "", err
		}
		_ = os.Chmod(s.RunDir, 0o700)
		sock := filepath.Join(s.RunDir, spec.ID+".sock")
		if len(sock) > maxSocketPathLen {
			if has("tcp") {
				goto tcp
			}
			sock = filepath.Join(os.TempDir(), "wb-"+randomHex(6)+".sock")
		}
		_ = os.Remove(sock)
		return "unix", sock, nil
	}
tcp:
	if !has("tcp") {
		return "", "", errors.New("这个连接器只支持 Unix Socket，当前系统不支持")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("分配本机端口失败：%w", err)
	}
	addr = ln.Addr().String()
	_ = ln.Close()
	return "tcp", addr, nil
}

// childEnv is the child's environment: an allow-list of the host's (never its secrets) plus the
// protocol variables.
func childEnv(extra ...string) []string {
	keep := map[string]bool{"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "LANG": true, "TZ": true, "TMPDIR": true,
		"SYSTEMROOT": true, "WINDIR": true, "TEMP": true, "TMP": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true, "COMSPEC": true}
	out := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if keep[strings.ToUpper(k)] || strings.HasPrefix(k, "LC_") {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newEndpointTransport(transport, addr string) *http.Transport {
	d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if transport == "unix" {
				return d.DialContext(ctx, "unix", addr)
			}
			return d.DialContext(ctx, "tcp", addr)
		},
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 8,
	}
}

// loopbackAddr accepts a ready-line address only when it is on the loopback interface.
func loopbackAddr(a string) bool {
	host, port, err := net.SplitHostPort(a)
	if err != nil {
		return false
	}
	if n, err := strconv.Atoi(port); err != nil || n <= 0 || n > 65535 {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// runOnce launches the program once and supervises it until it exits (stopped=false, err) or
// a stop was requested (stopped=true).
func (s *Supervisor) runOnce(p *proc, report chan error) (stopped, reached bool, err error) {
	defer func() {
		if report == nil {
			return
		}
		if err != nil {
			report <- err
		} else if stopped {
			report <- errors.New("启动已取消")
		}
	}()
	spec := p.spec
	transport, addr, err := s.pickTransport(spec)
	if err != nil {
		return false, false, err
	}
	dataDir := s.DataDir(spec.ID)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return false, false, err
	}
	token := randomHex(32)
	env := []string{
		"WORKBENCH_PROTOCOL=" + ManagedProtocol,
		"WORKBENCH_TRANSPORT=" + transport,
		"WORKBENCH_AUTH_TOKEN=" + token,
		"WORKBENCH_DATA_DIR=" + dataDir,
		"WORKBENCH_PARENT_PID=" + strconv.Itoa(os.Getpid()),
		"WORKBENCH_CONNECTOR_ID=" + spec.ID,
	}
	if transport == "unix" {
		env = append(env, "WORKBENCH_LISTEN_UNIX="+addr)
	} else {
		env = append(env, "WORKBENCH_LISTEN_ADDR="+addr)
	}
	cmd := exec.Command(spec.Exec, spec.Args...)
	cmd.Dir = spec.WorkDir
	if cmd.Dir == "" {
		cmd.Dir = dataDir
	}
	cmd.Env = childEnv(append(env, spec.Env...)...)
	setProcAttr(cmd)
	outR, outW, err := os.Pipe()
	if err != nil {
		return false, false, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return false, false, err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return false, false, fmt.Errorf("启动 %s 失败：%w", filepath.Base(spec.Exec), err)
	}
	outW.Close()
	errW.Close()
	started := time.Now()
	rt := newEndpointTransport(transport, addr)
	p.mu.Lock()
	p.transport, p.addr, p.token, p.rt = transport, addr, token, rt
	p.mu.Unlock()
	s.setState(p, func(st *ProcStatus) {
		st.State, st.PID, st.StartedAt, st.ExitedAt, st.Version = ProcStarting, cmd.Process.Pid, &started, nil, spec.Version
	})
	p.log.line("supervisor", fmt.Sprintf("启动 %s %s（pid %d，%s %s）", spec.Name, spec.Version, cmd.Process.Pid, transport, addr))

	readyAddr := make(chan string, 1)
	var pumps sync.WaitGroup
	pumps.Add(2)
	go func() { defer pumps.Done(); s.pump(p, outR, "stdout", readyAddr) }()
	go func() { defer pumps.Done(); s.pump(p, errR, "stderr", nil) }()
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		killGroup(cmd) // grandchildren the program left behind
		exited <- err
	}()
	cleanup := func() {
		rt.CloseIdleConnections()
		if transport == "unix" {
			_ = os.Remove(addr)
		}
		go func() { pumps.Wait(); outR.Close(); errR.Close() }()
	}

	// Ready handshake.
	deadline := time.NewTimer(spec.ReadyTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(readyPollInterval)
	defer tick.Stop()
	for ready := false; !ready; {
		select {
		case err := <-exited:
			cleanup()
			return false, false, fmt.Errorf("就绪前退出：%s", exitText(err))
		case <-p.stopReq:
			s.terminate(p, cmd, exited)
			cleanup()
			return true, false, nil
		case <-deadline.C:
			p.log.line("supervisor", fmt.Sprintf("%s 内未就绪，强制结束", spec.ReadyTimeout))
			s.terminate(p, cmd, exited)
			cleanup()
			return false, false, fmt.Errorf("%s 内没有就绪（健康检查未通过）", spec.ReadyTimeout)
		case a := <-readyAddr:
			if transport == "tcp" && a != "" {
				if !loopbackAddr(a) {
					p.log.line("supervisor", "忽略非本机回环的就绪地址 "+a)
					continue
				}
				rt.CloseIdleConnections()
				rt = newEndpointTransport("tcp", a)
				p.mu.Lock()
				p.addr, p.rt = a, rt
				p.mu.Unlock()
			}
			ready = s.probe(p, rt, token)
		case <-tick.C:
			ready = s.probe(p, rt, token)
		}
	}
	if transport == "unix" {
		_ = os.Chmod(addr, 0o600)
	}
	s.setState(p, func(st *ProcStatus) { st.State, st.LastError = ProcRunning, "" })
	p.log.line("supervisor", "已就绪")
	if report != nil {
		report <- nil
		report = nil
	}
	select {
	case err := <-exited:
		cleanup()
		return false, true, errors.New(exitText(err))
	case <-p.stopReq:
		s.terminate(p, cmd, exited)
		cleanup()
		p.log.line("supervisor", "已停止")
		return true, true, nil
	}
}

func exitText(err error) string {
	if err == nil {
		return "退出码 0"
	}
	return err.Error()
}

// probe checks readiness: the health path answers (any non-5xx response), or without one the
// address accepts a connection.
func (s *Supervisor) probe(p *proc, rt *http.Transport, token string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if p.spec.HealthPath == "" {
		c, err := rt.DialContext(ctx, "tcp", "x")
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ManagedHost(p.spec.ID)+p.spec.HealthPath, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode < 500
}

// terminate sends SIGTERM to the process group, SIGKILL after the graceful timeout.
func (s *Supervisor) terminate(p *proc, c *exec.Cmd, exited chan error) {
	termGroup(c)
	select {
	case <-exited:
		return
	case <-time.After(p.spec.Graceful):
	}
	p.log.line("supervisor", fmt.Sprintf("%s 内未退出，强制结束", p.spec.Graceful))
	killGroup(c)
	<-exited
}

// pump copies one output stream into the log; on stdout it watches for the ready line.
func (s *Supervisor) pump(p *proc, r io.Reader, stream string, ready chan string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 0; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if ready != nil && n < 50 && strings.HasPrefix(strings.TrimSpace(line), "{") {
			var msg struct {
				Ready bool   `json:"ready"`
				Addr  string `json:"addr"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(line)), &msg) == nil && msg.Ready {
				select {
				case ready <- msg.Addr:
				default:
				}
				ready = nil
			}
		}
		p.log.line(stream, line)
	}
}

// ---------------------------------------------------------------- rolling log

type rollingLog struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func newRollingLog(path string, max int64) *rollingLog {
	if max <= 0 {
		max = defaultLogMax
	}
	return &rollingLog{path: path, max: max}
}

func (l *rollingLog) line(stream, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
			return
		}
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		fi, _ := f.Stat()
		l.f = f
		if fi != nil {
			l.size = fi.Size()
		}
	}
	entry := time.Now().Format("2006-01-02 15:04:05") + " [" + stream + "] " + text + "\n"
	if l.size+int64(len(entry)) > l.max {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			l.f = nil
			return
		}
		l.f, l.size = f, 0
	}
	n, _ := l.f.WriteString(entry)
	l.size += int64(n)
}

// tail returns up to n trailing lines (reading at most the last 512 KiB).
func (l *rollingLog) tail(n int) []string {
	if n <= 0 {
		n = 200
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.Open(l.path)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return []string{}
	}
	const window = 512 << 10
	off := fi.Size() - window
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return []string{}
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // partial first line
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return []string{}
	}
	return lines
}

func (l *rollingLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// ManagedHost is the placeholder host of a managed connector's address: requests to it are
// routed by the module transport to the supervised process (.invalid never resolves).
func ManagedHost(id string) string { return id + ".managed.invalid" }

const managedSuffix = ".managed.invalid"

func managedBaseURL(id string) string { return "http://" + ManagedHost(id) }

// managedIDOf returns the connector ID of a managed placeholder host.
func managedIDOf(host string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	id, ok := strings.CutSuffix(strings.ToLower(host), managedSuffix)
	return id, ok && id != ""
}
