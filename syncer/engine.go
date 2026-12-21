package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

const (
	debounceWindow       = 5 * time.Second
	compactLogCountLimit = 50
	compactLogBytesLimit = 1 << 20 // 1 MiB
)

var errSyncRunning = errors.New("同步任务正在进行中")

// Engine coordinates multi-device sync, E2EE encryption, quota/GC, snapshots, and backups.
type Engine struct {
	ledger   *store.SyncTables
	settings SettingsStore
	dataDir  string

	// Notify receives status, conflict, pending-preview and module-changed notices (optional).
	Notify func(Notice)

	// Optional test overrides:
	BackendOverride Backend
	KDFMinIters     int // 0 -> DefaultPBKDF2Iters (tests may set lower value for speed)
	NowFunc         func() time.Time

	mu         sync.Mutex
	adapters   map[string]Adapter
	meta       map[string]ModuleMeta
	clock      *Clock
	running    bool
	lastSyncAt *time.Time
	lastError  string
	modStatus  map[string]*ModuleSyncStatus
	lastUsage  UsageReport

	// Key derivation cache so PBKDF2-600k only runs when passphrase or salt changes.
	keyMu        sync.Mutex
	cachedPass   string
	cachedSalt   string
	cachedIters  int
	cachedEpoch  int
	cachedKey    []byte
	cachedBackup string // last device backup content hash

	// Debounce & background scheduler.
	debounceMu    sync.Mutex
	debounceTimer *time.Timer
	rerunTimer    *time.Timer
	dirtyMods     map[string]bool
	pendingRerun  map[string]bool
	closed        bool
	stopCh        chan struct{}
	doneCh        chan struct{}
}

// New creates a sync Engine over the local sync ledger and the device's settings. dataDir holds
// local pre-restore safety copies (empty disables them). It wires the ledger's HLC generator and
// outbox hook, so local changes get exact HLCs and trigger debounced syncs.
func New(ledger *store.SyncTables, settings SettingsStore, dataDir string) *Engine {
	cfg, _ := settings.GetSyncSettings()
	clk := NewClock(cfg.DeviceID)
	if maxHLC := ledger.MaxKnownSyncHLC(); maxHLC != "" {
		clk.Observe(maxHLC)
	}
	e := &Engine{
		ledger:       ledger,
		settings:     settings,
		dataDir:      dataDir,
		adapters:     map[string]Adapter{},
		meta:         map[string]ModuleMeta{},
		clock:        clk,
		modStatus:    map[string]*ModuleSyncStatus{},
		dirtyMods:    map[string]bool{},
		pendingRerun: map[string]bool{},
		NowFunc:      time.Now,
	}
	ledger.SetSyncHLCFunc(e.clock.Next)
	ledger.SetSyncOutboxHook(e.OnLocalChange)
	return e
}

func (e *Engine) ID() string { return "sync" }

func (e *Engine) Manifest() module.Manifest {
	return module.Manifest{
		ID:          e.ID(),
		Title:       "同步与备份",
		Description: "多端选择性加密同步、历史快照回滚与整机灾备",
		Kind:        module.KindSystem,
		Enabled:     true,
		State:       "ok",
	}
}

// Register registers a module Adapter.
func (e *Engine) Register(a Adapter) {
	e.mu.Lock()
	e.adapters[a.Module()] = a
	e.mu.Unlock()
}

func (e *Engine) now() time.Time {
	if e.NowFunc != nil {
		return e.NowFunc().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) kdfIters() int {
	if e.KDFMinIters > 0 {
		return e.KDFMinIters
	}
	return DefaultPBKDF2Iters
}

// Start launches periodic auto-pull and auto-backup loops.
func (e *Engine) Start() {
	e.mu.Lock()
	if e.stopCh != nil {
		e.mu.Unlock()
		return
	}
	e.stopCh = make(chan struct{})
	e.doneCh = make(chan struct{})
	stopCh, doneCh := e.stopCh, e.doneCh
	e.mu.Unlock()

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var lastPull, lastBackup time.Time
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				cfg, err := e.settings.GetSyncSettings()
				if err != nil || !cfg.Enabled || !isConfigured(cfg) {
					continue
				}
				interval := time.Duration(cfg.IntervalMinutes) * time.Minute
				if time.Since(lastPull) >= interval {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					_, _ = e.RunSync(ctx, nil)
					cancel()
					lastPull = time.Now()
				}
				if cfg.AutoBackupEnabled && time.Since(lastBackup) >= 24*time.Hour {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					_, _ = e.CreateDeviceBackup(ctx, false)
					cancel()
					lastBackup = time.Now()
				}
			}
		}
	}()
}

// Close stops background goroutines and pending debounce timers.
func (e *Engine) Close() error {
	e.debounceMu.Lock()
	e.closed = true
	if e.debounceTimer != nil {
		e.debounceTimer.Stop()
		e.debounceTimer = nil
	}
	if e.rerunTimer != nil {
		e.rerunTimer.Stop()
		e.rerunTimer = nil
	}
	e.pendingRerun = map[string]bool{}
	e.debounceMu.Unlock()

	e.mu.Lock()
	stopCh, doneCh := e.stopCh, e.doneCh
	e.stopCh = nil
	e.doneCh = nil
	e.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
		<-doneCh
	}
	return nil
}

// OnLocalChange debounces rapid local edits (5s window) and triggers an incremental sync for dirty modules.
func (e *Engine) OnLocalChange(mod string) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil || !cfg.Enabled || !cfg.ModuleEnabled(mod) || !isConfigured(cfg) {
		return
	}
	e.debounceMu.Lock()
	defer e.debounceMu.Unlock()
	if e.closed {
		return
	}
	e.dirtyMods[mod] = true
	if e.debounceTimer != nil {
		e.debounceTimer.Reset(debounceWindow)
		return
	}
	e.debounceTimer = time.AfterFunc(debounceWindow, func() {
		e.debounceMu.Lock()
		mods := make([]string, 0, len(e.dirtyMods))
		for m := range e.dirtyMods {
			mods = append(mods, m)
		}
		e.dirtyMods = map[string]bool{}
		e.debounceTimer = nil
		closed := e.closed
		e.debounceMu.Unlock()
		if closed || len(mods) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := e.RunSync(ctx, mods); errors.Is(err, errSyncRunning) {
			e.queuePendingRerun(mods)
		}
	})
}

func (e *Engine) queuePendingRerun(mods []string) {
	e.debounceMu.Lock()
	defer e.debounceMu.Unlock()
	if e.closed {
		return
	}
	for _, m := range mods {
		e.pendingRerun[m] = true
	}
}

func (e *Engine) schedulePendingRerunIfNeeded() {
	e.debounceMu.Lock()
	if e.closed || len(e.pendingRerun) == 0 {
		e.debounceMu.Unlock()
		return
	}
	mods := make([]string, 0, len(e.pendingRerun))
	for m := range e.pendingRerun {
		mods = append(mods, m)
	}
	e.pendingRerun = map[string]bool{}
	if e.rerunTimer != nil {
		e.rerunTimer.Stop()
	}
	e.rerunTimer = time.AfterFunc(500*time.Millisecond, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := e.RunSync(ctx, mods); errors.Is(err, errSyncRunning) {
			e.queuePendingRerun(mods)
		}
	})
	e.debounceMu.Unlock()
}

func isConfigured(cfg store.SyncSettings) bool {
	return cfg.Endpoint != "" && cfg.Bucket != "" && cfg.AccessKey != "" && cfg.SecretKey != "" && cfg.Passphrase != ""
}

func (e *Engine) backendFor(cfg store.SyncSettings) (Backend, error) {
	if e.BackendOverride != nil {
		return e.BackendOverride, nil
	}
	return NewS3Backend(cfg)
}

// loadOrVerifyKey reads meta.json from the backend and validates cfg.Passphrase.
// If meta.json does not exist and allowCreate is true, it creates and uploads meta.json.
func (e *Engine) loadOrVerifyKey(ctx context.Context, be Backend, cfg store.SyncSettings, allowCreate bool) ([]byte, MetaFile, bool, error) {
	if cfg.Passphrase == "" {
		return nil, MetaFile{}, false, errors.New("请先设置同步口令")
	}
	raw, err := be.Get(ctx, "meta.json")
	if errors.Is(err, ErrNotFound) {
		if !allowCreate {
			return nil, MetaFile{}, false, errors.New("云端桶尚未初始化同步口令，请先执行初始化")
		}
		meta, key, err := NewMetaFile(cfg.Passphrase, 1, e.kdfIters())
		if err != nil {
			return nil, MetaFile{}, false, err
		}
		body, _ := json.MarshalIndent(meta, "", "  ")
		if err := be.Put(ctx, "meta.json", body, "application/json"); err != nil {
			return nil, MetaFile{}, false, err
		}
		e.cacheDerivedKey(cfg.Passphrase, meta, key)
		if cfg.KeyEpoch != meta.KeyEpoch {
			cfg.KeyEpoch = meta.KeyEpoch
			_, _ = e.settings.SaveSyncSettings(cfg)
		}
		return key, meta, true, nil
	}
	if err != nil {
		return nil, MetaFile{}, false, err
	}
	var meta MetaFile
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, MetaFile{}, false, fmt.Errorf("解析 meta.json 失败: %w", err)
	}
	if cfg.KeyEpoch > 0 && meta.KeyEpoch > cfg.KeyEpoch {
		// Passphrase was rotated on another device; check if user already entered the new passphrase.
		if key, verr := e.verifyWithCache(cfg.Passphrase, meta); verr == nil {
			cfg.KeyEpoch = meta.KeyEpoch
			_, _ = e.settings.SaveSyncSettings(cfg)
			return key, meta, false, nil
		}
		return nil, meta, false, ErrKeyEpochMismatch
	}
	key, err := e.verifyWithCache(cfg.Passphrase, meta)
	if err != nil {
		return nil, meta, false, err
	}
	if cfg.KeyEpoch != meta.KeyEpoch {
		cfg.KeyEpoch = meta.KeyEpoch
		_, _ = e.settings.SaveSyncSettings(cfg)
	}
	return key, meta, false, nil
}

func (e *Engine) verifyWithCache(pass string, meta MetaFile) ([]byte, error) {
	e.keyMu.Lock()
	if e.cachedKey != nil && e.cachedPass == pass && e.cachedSalt == meta.SaltB64 && e.cachedIters == meta.Iterations && e.cachedEpoch == meta.KeyEpoch {
		k := append([]byte(nil), e.cachedKey...)
		e.keyMu.Unlock()
		return k, nil
	}
	e.keyMu.Unlock()

	key, err := VerifyMeta(meta, pass)
	if err != nil {
		return nil, err
	}
	e.cacheDerivedKey(pass, meta, key)
	return key, nil
}

func (e *Engine) cacheDerivedKey(pass string, meta MetaFile, key []byte) {
	e.keyMu.Lock()
	e.cachedPass = pass
	e.cachedSalt = meta.SaltB64
	e.cachedIters = meta.Iterations
	e.cachedEpoch = meta.KeyEpoch
	e.cachedKey = append([]byte(nil), key...)
	e.keyMu.Unlock()
}

// TestConnection verifies R2/S3 connectivity, write/read/delete permissions, and meta.json passphrase verification.
func (e *Engine) TestConnection(ctx context.Context, override *store.SyncSettings) (map[string]any, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	if override != nil {
		if override.Endpoint != "" {
			cfg.Endpoint = override.Endpoint
		}
		if override.Region != "" {
			cfg.Region = override.Region
		}
		if override.Bucket != "" {
			cfg.Bucket = override.Bucket
		}
		if override.Prefix != "" {
			cfg.Prefix = override.Prefix
		}
		if override.AccessKey != "" {
			cfg.AccessKey = override.AccessKey
		}
		if override.SecretKey != "" {
			cfg.SecretKey = override.SecretKey
		}
		if override.Passphrase != "" {
			cfg.Passphrase = override.Passphrase
		}
		cfg.PathStyle = override.PathStyle
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}
	// Check List permission.
	objs, err := be.List(ctx, "")
	if err != nil {
		return nil, err
	}
	// Probe write & delete permission with a tiny probe key.
	probeKey := fmt.Sprintf(".probe/%s", cfg.DeviceID)
	if err := be.Put(ctx, probeKey, []byte("ok"), "text/plain"); err != nil {
		return nil, fmt.Errorf("写入权限检查失败: %w", err)
	}
	_ = be.Delete(ctx, probeKey)

	res := map[string]any{
		"ok":          true,
		"objects":     len(objs),
		"meta_exists": false,
		"passphrase":  "unset",
	}
	raw, err := be.Get(ctx, "meta.json")
	if err == nil {
		res["meta_exists"] = true
		var meta MetaFile
		if json.Unmarshal(raw, &meta) == nil {
			res["key_epoch"] = meta.KeyEpoch
			if cfg.Passphrase != "" {
				if _, verr := e.verifyWithCache(cfg.Passphrase, meta); verr != nil {
					return nil, verr
				}
				res["passphrase"] = "verified"
			}
		}
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return res, nil
}

// InitOrVerifyPassphrase initializes meta.json on a new bucket, verifies an existing bucket,
// or rotates the bucket passphrase when rotate == true.
func (e *Engine) InitOrVerifyPassphrase(ctx context.Context, passphrase string, rotate bool) (map[string]any, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	if passphrase == "" {
		passphrase = cfg.Passphrase
	}
	if len(passphrase) < 6 {
		return nil, errors.New("同步口令长度不能少于 6 位")
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}

	if rotate {
		return e.rotatePassphrase(ctx, be, cfg, passphrase)
	}

	cfg.Passphrase = passphrase
	_, meta, created, err := e.loadOrVerifyKey(ctx, be, cfg, true)
	if err != nil {
		return nil, err
	}
	cfg.KeyEpoch = meta.KeyEpoch
	if _, err := e.settings.SaveSyncSettings(cfg); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":        true,
		"created":   created,
		"key_epoch": meta.KeyEpoch,
	}, nil
}

func (e *Engine) rotatePassphrase(ctx context.Context, be Backend, cfg store.SyncSettings, newPass string) (map[string]any, error) {
	nextEpoch := cfg.KeyEpoch + 1
	if raw, err := be.Get(ctx, "meta.json"); err == nil {
		var oldMeta MetaFile
		if json.Unmarshal(raw, &oldMeta) == nil && oldMeta.KeyEpoch >= nextEpoch {
			nextEpoch = oldMeta.KeyEpoch + 1
		}
	}
	meta, newKey, err := NewMetaFile(newPass, nextEpoch, e.kdfIters())
	if err != nil {
		return nil, err
	}
	metaBody, _ := json.MarshalIndent(meta, "", "  ")
	if err := be.Put(ctx, "meta.json", metaBody, "application/json"); err != nil {
		return nil, err
	}
	e.cacheDerivedKey(newPass, meta, newKey)
	cfg.Passphrase = newPass
	cfg.KeyEpoch = nextEpoch
	if _, err := e.settings.SaveSyncSettings(cfg); err != nil {
		return nil, err
	}

	// Clean old logs encrypted with previous key and write fresh encrypted snapshots for enabled modules.
	if objs, err := be.List(ctx, "sync/"); err == nil {
		for _, o := range objs {
			if _, _, _, isLog := parseLogKey(o.Key); isLog {
				_ = be.Delete(ctx, o.Key)
			}
		}
	}
	e.mu.Lock()
	adapters := make([]Adapter, 0, len(e.adapters))
	for _, mod := range e.enabledModules(cfg) {
		if a, ok := e.adapters[mod]; ok {
			adapters = append(adapters, a)
		}
	}
	e.mu.Unlock()
	for _, a := range adapters {
		_, _ = e.writeModuleSnapshot(ctx, be, newKey, cfg, a)
	}
	return map[string]any{"ok": true, "rotated": true, "key_epoch": nextEpoch}, nil
}

// RunSync executes Pull → Merge → Push for the requested modules (or all enabled modules if nil/empty).
func (e *Engine) RunSync(ctx context.Context, modules []string) (RunReport, error) {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return RunReport{}, errSyncRunning
	}
	e.running = true
	e.mu.Unlock()

	started := e.now()
	rep := RunReport{StartedAt: started, Modules: map[string]ModuleRun{}}
	defer func() {
		finished := e.now()
		rep.FinishedAt = finished
		e.mu.Lock()
		e.running = false
		e.lastSyncAt = &finished
		e.lastError = rep.Error
		if rep.Usage.QuotaBytes > 0 {
			e.lastUsage = rep.Usage
		}
		e.mu.Unlock()
		e.emitSyncStatus(rep)
		e.schedulePendingRerunIfNeeded()
	}()

	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		rep.Error = err.Error()
		return rep, err
	}
	if cfg.Passphrase == "" {
		err = errors.New("请先设置同步口令")
		rep.Error = err.Error()
		return rep, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		rep.Error = err.Error()
		return rep, err
	}
	key, _, _, err := e.loadOrVerifyKey(ctx, be, cfg, true)
	if err != nil {
		rep.Error = err.Error()
		return rep, err
	}

	targetMods := modules
	if len(targetMods) == 0 {
		targetMods = e.enabledModules(cfg)
	}
	targetMods = e.prioritize(targetMods)

	// Pre-check quota before pushing. If >= 100%, run aggressive GC first; if still >= 100%, block uploads.
	usage, err := ComputeUsage(ctx, be, cfg.QuotaMB)
	if err == nil {
		if usage.QuotaBlocked {
			gcRep, gcErr := RunGC(ctx, be, key, cfg, e.now(), true)
			if gcErr == nil {
				usage = gcRep.Usage
			}
			if usage.QuotaBlocked {
				rep.Usage = usage
				msg := fmt.Sprintf("云端同步空间已达到配额上限 (%d MB)，已触发熔断暂停上传，请清理旧快照或调高配额", cfg.QuotaMB)
				rep.Warnings = append(rep.Warnings, msg)
				rep.Error = msg
				return rep, errors.New(msg)
			}
		}
		rep.Usage = usage
	}

	for _, mod := range targetMods {
		e.mu.Lock()
		adapter := e.adapters[mod]
		e.mu.Unlock()
		if adapter == nil {
			continue
		}
		mr := e.syncOneModule(ctx, be, key, cfg, adapter)
		rep.Modules[mod] = mr
		now := e.now()
		e.mu.Lock()
		e.modStatus[mod] = &ModuleSyncStatus{
			Module:     mod,
			Enabled:    cfg.ModuleEnabled(mod),
			LastSyncAt: &now,
			LastError:  mr.Error,
			Pulled:     mr.Pulled,
			Pushed:     mr.Pushed,
		}
		e.mu.Unlock()
		if mr.Error != "" && rep.Error == "" {
			rep.Error = fmt.Sprintf("[%s] %s", mod, mr.Error)
		}
	}

	// Recompute post-sync usage and trigger warning if >= 80%.
	if u, err := ComputeUsage(ctx, be, cfg.QuotaMB); err == nil {
		rep.Usage = u
		if u.Warning {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("云端同步空间占用已达 %.1f%%（%.1f MB / %d MB），建议执行空间清理", u.Percent, float64(u.TotalBytes)/(1024*1024), cfg.QuotaMB))
		}
	}
	return rep, nil
}

func (e *Engine) syncOneModule(ctx context.Context, be Backend, key []byte, cfg store.SyncSettings, adapter Adapter) ModuleRun {
	mod := adapter.Module()
	var mr ModuleRun
	applyOpts := ApplyOpts{
		IncludeCredentials: cfg.SyncCredentials,
		LocalDeviceID:      cfg.DeviceID,
		LocalDeviceName:    cfg.DeviceName,
		ApplyMode:          cfg.ApplyMode(mod),
		Clock:              e.clock,
	}
	exportOpts := ExportOpts{
		IncludeCredentials: cfg.SyncCredentials,
		DeviceID:           cfg.DeviceID,
		DeviceName:         cfg.DeviceName,
	}

	// =========================================================================
	// STEP 1: PULL (snapshots on cold start + incremental logs from all remote devices)
	// =========================================================================
	allModObjs, err := be.List(ctx, fmt.Sprintf("sync/%s/", mod))
	if err != nil {
		mr.Error = err.Error()
		return mr
	}

	var snapshots []ObjectInfo
	remoteLogs := map[string][]struct {
		obj ObjectInfo
		seq int64
	}{}
	var myMaxSeq int64
	var totalLogCount int
	var totalLogBytes int64

	for _, o := range allModObjs {
		if _, _, _, ok := parseSnapshotKey(o.Key); ok {
			snapshots = append(snapshots, o)
			continue
		}
		if _, dev, seq, ok := parseLogKey(o.Key); ok {
			totalLogCount++
			totalLogBytes += o.Size
			if dev == cfg.DeviceID {
				if seq > myMaxSeq {
					myMaxSeq = seq
				}
				continue
			}
			remoteLogs[dev] = append(remoteLogs[dev], struct {
				obj ObjectInfo
				seq int64
			}{obj: o, seq: seq})
		}
	}

	// Track existing cursors so we know whether this is a cold start.
	cursors, _ := e.ledger.ListSyncCursors(mod)
	cursorMap := map[string]store.SyncCursor{}
	for _, c := range cursors {
		cursorMap[c.RemoteDeviceID] = c
	}
	// Preserve monotonic local sequence across GC deletions of old self logs.
	if selfCur, ok := cursorMap[cfg.DeviceID]; ok && selfCur.LastSeq > myMaxSeq {
		myMaxSeq = selfCur.LastSeq
	}
	existingStates, _ := e.ledger.ListSyncStates(mod)
	hasSyncedBaseline := false
	for _, st := range existingStates {
		if st.BaseHash != "" || st.BaseHLC != "" {
			hasSyncedBaseline = true
			break
		}
	}
	coldStart := len(cursors) == 0 && !hasSyncedBaseline

	// Detect log gaps (e.g., offline device whose unread remote logs were compacted & GC'd).
	hasLogGap := false
	if !coldStart && len(snapshots) > 0 {
		for rdev, entries := range remoteLogs {
			cur := cursorMap[rdev]
			if len(entries) == 0 {
				continue
			}
			minSeq := entries[0].seq
			for _, ent := range entries[1:] {
				if ent.seq < minSeq {
					minSeq = ent.seq
				}
			}
			if minSeq > cur.LastSeq+1 {
				hasLogGap = true
				break
			}
		}
		// Also check if any remote device cursor lags behind the latest snapshot with zero remaining logs.
		if !hasLogGap && len(snapshots) > 0 {
			for rdev, cur := range cursorMap {
				if rdev == cfg.DeviceID || cur.LastSeq <= 0 {
					continue
				}
				if len(remoteLogs[rdev]) == 0 {
					// Could have been completely compacted into a newer snapshot; check below if snapshot is newer.
					hasLogGap = true
					break
				}
			}
		}
	}

	var extraPushes []ChangeRecord
	anyLocalDataChanged := false

	applyOneRec := func(rec ChangeRecord, phase string) bool {
		e.clock.Observe(rec.HLC)
		base, _ := e.ledger.GetSyncState(mod, rec.EntityType, rec.EntityID)
		res, aerr := adapter.ApplyRemote(ctx, rec, base, applyOpts)
		if aerr != nil {
			log.Printf("[sync:%s] %s apply %s/%s failed: %v", mod, phase, rec.EntityType, rec.EntityID, aerr)
			return false
		}
		if res.Applied {
			mr.Pulled++
			if res.NotifyChange {
				anyLocalDataChanged = true
			}
			e.saveAppliedState(mod, rec, base, res)
		} else if res.NeedsPush {
			e.saveAppliedState(mod, rec, base, res)
		}
		if res.Conflict != nil {
			mr.Conflicts++
			_ = e.ledger.AddSyncConflict(*res.Conflict)
			e.emitConflict(*res.Conflict)
		}
		if res.PendingEvent != "" {
			e.notify(Notice{Kind: NoticePending, Module: mod, Severity: "info", Event: res.PendingEvent})
		}
		if len(res.ExtraPush) > 0 {
			extraPushes = append(extraPushes, res.ExtraPush...)
		}
		return res.Deferred
	}

	// On cold start OR detected log gap, catch up from the latest module snapshot first.
	if (coldStart || hasLogGap) && len(snapshots) > 0 {
		sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].Key > snapshots[j].Key })
		latestSnap := snapshots[0]
		if raw, err := be.Get(ctx, latestSnap.Key); err == nil {
			if plain, err := Open(key, latestSnap.Key, raw); err == nil {
				var snap ModuleSnapshot
				if json.Unmarshal(plain, &snap) == nil {
					needSnapApply := coldStart
					if !needSnapApply {
						for rdev, rseq := range snap.Cursors {
							if rdev == cfg.DeviceID {
								continue
							}
							if cur, ok := cursorMap[rdev]; !ok || rseq > cur.LastSeq {
								needSnapApply = true
								break
							}
						}
					}
					if needSnapApply {
						snapDeferred := false
						for _, rec := range snap.Entities {
							if applyOneRec(rec, "snapshot") {
								snapDeferred = true
							}
						}
						if !snapDeferred {
							for rdev, rseq := range snap.Cursors {
								if rdev == cfg.DeviceID {
									continue
								}
								cur := cursorMap[rdev]
								if rseq > cur.LastSeq {
									cur = store.SyncCursor{Module: mod, RemoteDeviceID: rdev, LastSeq: rseq, LastSnapshot: latestSnap.Key}
									_ = e.ledger.UpsertSyncCursor(cur)
									cursorMap[rdev] = cur
								}
							}
						}
					}
				}
			}
		}
	}

	// Pull incremental logs from every remote device past our stored cursor,
	// then apply all records in global causal HLC order so multi-device edits converge deterministically.
	remoteDevs := make([]string, 0, len(remoteLogs))
	for dev := range remoteLogs {
		remoteDevs = append(remoteDevs, dev)
	}
	sort.Strings(remoteDevs)

	type orderedRec struct {
		rdev string
		seq  int64
		idx  int
		rec  ChangeRecord
	}
	var pendingRecs []orderedRec
	maxFetchedSeq := map[string]int64{}

	for _, rdev := range remoteDevs {
		entries := remoteLogs[rdev]
		sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
		cur := cursorMap[rdev]
		for _, ent := range entries {
			if ent.seq <= cur.LastSeq {
				continue
			}
			raw, err := be.Get(ctx, ent.obj.Key)
			if err != nil {
				mr.Error = fmt.Sprintf("拉取日志失败 (%s): %v", ent.obj.Key, err)
				return mr
			}
			plain, err := Open(key, ent.obj.Key, raw)
			if err != nil {
				mr.Error = fmt.Sprintf("解密日志失败 (%s): %v", ent.obj.Key, err)
				return mr
			}
			var batch LogBatch
			if err := json.Unmarshal(plain, &batch); err != nil {
				mr.Error = fmt.Sprintf("解析日志失败 (%s): %v", ent.obj.Key, err)
				return mr
			}
			for i, rec := range batch.Records {
				pendingRecs = append(pendingRecs, orderedRec{rdev: rdev, seq: ent.seq, idx: i, rec: rec})
			}
			if ent.seq > maxFetchedSeq[rdev] {
				maxFetchedSeq[rdev] = ent.seq
			}
		}
	}

	sort.SliceStable(pendingRecs, func(i, j int) bool {
		if c := CompareHLC(pendingRecs[i].rec.HLC, pendingRecs[j].rec.HLC); c != 0 {
			return c < 0
		}
		if pendingRecs[i].rdev != pendingRecs[j].rdev {
			return pendingRecs[i].rdev < pendingRecs[j].rdev
		}
		if pendingRecs[i].seq != pendingRecs[j].seq {
			return pendingRecs[i].seq < pendingRecs[j].seq
		}
		return pendingRecs[i].idx < pendingRecs[j].idx
	})

	deferredSeqByDev := map[string]int64{}
	for _, item := range pendingRecs {
		if applyOneRec(item.rec, "log") {
			if prev, has := deferredSeqByDev[item.rdev]; !has || item.seq < prev {
				deferredSeqByDev[item.rdev] = item.seq
			}
		}
	}

	for rdev, maxSeq := range maxFetchedSeq {
		allowedSeq := maxSeq
		if minDef, has := deferredSeqByDev[rdev]; has {
			allowedSeq = minDef - 1
		}
		if allowedSeq <= 0 {
			continue
		}
		cur := cursorMap[rdev]
		cur.Module = mod
		cur.RemoteDeviceID = rdev
		if allowedSeq > cur.LastSeq {
			cur.LastSeq = allowedSeq
		}
		_ = e.ledger.UpsertSyncCursor(cur)
		cursorMap[rdev] = cur
	}

	if anyLocalDataChanged {
		e.emitModuleChanged(mod)
	}

	// =========================================================================
	// STEP 2: DIFF & PUSH (only push entities whose canonical hash != base_hash)
	// =========================================================================
	outboxItems, _ := e.ledger.ListSyncOutbox(mod)
	var maxOutboxID int64
	outboxSet := map[string]store.SyncOutboxItem{}
	for _, it := range outboxItems {
		if it.ID > maxOutboxID {
			maxOutboxID = it.ID
		}
		outboxSet[it.EntityType+":"+it.EntityID] = it
	}

	currentRecords, err := adapter.ExportAll(ctx, exportOpts)
	if err != nil {
		mr.Error = fmt.Sprintf("导出本地状态失败: %v", err)
		return mr
	}

	stateList, _ := e.ledger.ListSyncStates(mod)
	stateMap := map[string]store.SyncState{}
	for _, s := range stateList {
		stateMap[s.EntityType+":"+s.EntityID] = s
	}

	extraMap := map[string]ChangeRecord{}
	for _, ep := range extraPushes {
		extraMap[ep.EntityType+":"+ep.EntityID] = ep
	}

	presentKeys := map[string]bool{}
	var toPush []ChangeRecord

	for _, rec := range currentRecords {
		k := rec.EntityType + ":" + rec.EntityID
		presentKeys[k] = true

		// Single-entity size guard (2 MiB uncompressed)
		if len(rec.Payload) > MaxEntityPayloadBytes {
			mr.Skipped = append(mr.Skipped, fmt.Sprintf("%s/%s 体积超过 2 MiB 上限，已跳过（请改用图床存储大图）", rec.EntityType, rec.EntityID))
			continue
		}

		base, hasBase := stateMap[k]
		if hasBase && !base.Deleted && base.BaseHash == rec.Hash {
			// Canonical hash unchanged -> zero ping-pong! Clear dirty flag if set.
			if base.LocalDirty {
				base.LocalDirty = false
				base.LocalHLC = ""
				_ = e.ledger.UpsertSyncState(base)
			}
			continue
		}

		if ep, hasExtra := extraMap[k]; hasExtra && !hasBase && ep.HLC != "" {
			// Preserve deterministic HLC/metadata for newly materialized conflict copies.
			rec.HLC = ep.HLC
			rec.BaseHLC = ep.BaseHLC
			rec.DeviceID = ep.DeviceID
			if rec.DeviceID == "" {
				rec.DeviceID = cfg.DeviceID
			}
			rec.DeviceName = ep.DeviceName
			if rec.DeviceName == "" {
				rec.DeviceName = cfg.DeviceName
			}
			rec.At = ep.At
			if rec.At.IsZero() {
				rec.At = e.now()
			}
		} else {
			hlc := e.clock.Next()
			rec.HLC = hlc
			if hasBase {
				rec.BaseHLC = base.BaseHLC
			}
			rec.DeviceID = cfg.DeviceID
			rec.DeviceName = cfg.DeviceName
			rec.At = e.now()
		}
		if len(rec.FieldHLCs) == 0 && hasBase && len(base.FieldHLCs) > 0 {
			rec.FieldHLCs = base.FieldHLCs
		}
		toPush = append(toPush, rec)
	}

	var deleteGuard PartialDeleteGuard
	if g, ok := adapter.(PartialDeleteGuard); ok {
		deleteGuard = g
	}

	// Detect local deletions (present in sync_state as non-deleted, or explicitly marked as a pending local
	// deletion via RecordSyncChange(deleted=true) => Deleted && LocalDirty, but absent from ExportAll).
	// An already-pushed/applied tombstone has Deleted && !LocalDirty and must not be re-pushed.
	for k, base := range stateMap {
		if presentKeys[k] || (base.Deleted && !base.LocalDirty) {
			continue
		}
		// Never broadcast a tombstone for an entity that has never been synced to the cloud.
		if base.BaseHash == "" && base.BaseHLC == "" {
			continue
		}
		explicitDelete := outboxSet[k].Deleted || (base.Deleted && base.LocalDirty)
		if !explicitDelete && deleteGuard != nil && !deleteGuard.ConfirmLocalDelete(ctx, base.EntityType, base.EntityID) {
			continue
		}
		hlc := e.clock.Next()
		toPush = append(toPush, ChangeRecord{
			EntityType: base.EntityType,
			EntityID:   base.EntityID,
			HLC:        hlc,
			BaseHLC:    base.BaseHLC,
			Hash:       "deleted",
			Deleted:    true,
			DeviceID:   cfg.DeviceID,
			DeviceName: cfg.DeviceName,
			At:         e.now(),
		})
	}
	for k, it := range outboxSet {
		if !it.Deleted || presentKeys[k] {
			continue
		}
		if _, tracked := stateMap[k]; tracked {
			// Entities with a sync_state baseline are handled by the stateMap loop above.
			continue
		}
		if _, already := stateMap[k]; !already {
			hlc := e.clock.Next()
			toPush = append(toPush, ChangeRecord{
				EntityType: it.EntityType,
				EntityID:   it.EntityID,
				HLC:        hlc,
				Hash:       "deleted",
				Deleted:    true,
				DeviceID:   cfg.DeviceID,
				DeviceName: cfg.DeviceName,
				At:         e.now(),
			})
		}
	}

	// Include deterministic extra pushes (e.g. newly materialized conflict copies not yet pushed).
	for _, ep := range extraPushes {
		k := ep.EntityType + ":" + ep.EntityID
		if !presentKeys[k] {
			toPush = append(toPush, ep)
		} else {
			// Ensure conflict copies materialized during Pull don't trigger a redundant push if already recorded cleanly in sync_state.
			if st, ok := stateMap[k]; ok && st.BaseHash == ep.Hash && !st.LocalDirty {
				continue
			}
		}
	}

	if len(toPush) > 0 {
		nextSeq := myMaxSeq + 1
		batch := LogBatch{
			Version:    ProtocolVersion,
			Module:     mod,
			DeviceID:   cfg.DeviceID,
			DeviceName: cfg.DeviceName,
			Seq:        nextSeq,
			CreatedAt:  e.now(),
			Records:    toPush,
		}
		objKey := fmt.Sprintf("sync/%s/logs/%s/%08d.enc", mod, cfg.DeviceID, nextSeq)
		plain, err := json.Marshal(batch)
		if err != nil {
			mr.Error = err.Error()
			return mr
		}
		sealed, err := Seal(key, objKey, plain)
		if err != nil {
			mr.Error = err.Error()
			return mr
		}
		if err := be.Put(ctx, objKey, sealed, "application/octet-stream"); err != nil {
			mr.Error = fmt.Sprintf("上传增量日志失败: %v", err)
			return mr
		}
		mr.Pushed = len(toPush)
		totalLogCount++
		totalLogBytes += int64(len(sealed))

		// Refresh local baselines for pushed records (never re-emitting to outbox).
		for _, rec := range toPush {
			_ = e.ledger.UpsertSyncState(store.SyncState{
				Module:     mod,
				EntityType: rec.EntityType,
				EntityID:   rec.EntityID,
				BaseHash:   rec.Hash,
				BaseHLC:    rec.HLC,
				FieldHLCs:  rec.FieldHLCs,
				LocalDirty: false,
				LocalHLC:   "",
				Deleted:    rec.Deleted,
			})
		}
		_ = e.ledger.UpsertSyncCursor(store.SyncCursor{
			Module:         mod,
			RemoteDeviceID: cfg.DeviceID,
			LastSeq:        nextSeq,
		})
	}

	if maxOutboxID > 0 {
		_ = e.ledger.ClearSyncOutboxUpTo(mod, maxOutboxID)
	}

	// =========================================================================
	// STEP 3: SNAPSHOT COMPACTION (if first push with no snapshot, or logs exceed thresholds)
	// =========================================================================
	needCompact := (len(snapshots) == 0 && mr.Pushed > 0) || totalLogCount >= compactLogCountLimit || totalLogBytes >= compactLogBytesLimit
	if needCompact {
		if _, err := e.writeModuleSnapshot(ctx, be, key, cfg, adapter); err == nil {
			mr.Compacted = true
		}
	}

	return mr
}

func (e *Engine) saveAppliedState(mod string, rec ChangeRecord, prevBase *store.SyncState, res ApplyResult) {
	hash := res.NewHash
	if hash == "" {
		hash = rec.Hash
	}
	hlc := res.NewHLC
	if hlc == "" {
		hlc = rec.HLC
	}
	fieldHLCs := res.NewFieldHLCs
	if fieldHLCs == nil {
		fieldHLCs = rec.FieldHLCs
	}
	if res.NeedsPush {
		// Record the remote record's HLC (not our unpushed localHLC) as BaseHLC so when Step 2
		// pushes our merged/local-win record, its BaseHLC matches the peer's pushed HLC and the
		// peer fast-forwards cleanly without triggering a spurious bothPushed re-merge.
		// Keep LocalDirty=true with a fresh monotonic LocalHLC causally after rec.HLC so any
		// subsequent remote record in the same Pull round still sees our merged/local-win state.
		bestBaseHLC := rec.HLC
		if prevBase != nil && CompareHLC(prevBase.BaseHLC, bestBaseHLC) > 0 {
			bestBaseHLC = prevBase.BaseHLC
		}
		_ = e.ledger.UpsertSyncState(store.SyncState{
			Module:     mod,
			EntityType: rec.EntityType,
			EntityID:   rec.EntityID,
			BaseHash:   hash,
			BaseHLC:    bestBaseHLC,
			FieldHLCs:  fieldHLCs,
			LocalDirty: true,
			LocalHLC:   e.clock.Next(),
			Deleted:    false,
		})
		return
	}
	_ = e.ledger.UpsertSyncState(store.SyncState{
		Module:     mod,
		EntityType: rec.EntityType,
		EntityID:   rec.EntityID,
		BaseHash:   hash,
		BaseHLC:    hlc,
		FieldHLCs:  fieldHLCs,
		LocalDirty: false,
		LocalHLC:   "",
		Deleted:    rec.Deleted,
	})
	_ = e.ledger.ClearSyncOutboxEntity(mod, rec.EntityType, rec.EntityID)
}

func (e *Engine) writeModuleSnapshot(ctx context.Context, be Backend, key []byte, cfg store.SyncSettings, adapter Adapter) (string, error) {
	mod := adapter.Module()
	records, err := adapter.ExportAll(ctx, ExportOpts{
		IncludeCredentials: cfg.SyncCredentials,
		DeviceID:           cfg.DeviceID,
		DeviceName:         cfg.DeviceName,
	})
	if err != nil {
		return "", err
	}
	stateMap := map[string]store.SyncState{}
	if states, err := e.ledger.ListSyncStates(mod); err == nil {
		for _, st := range states {
			stateMap[st.EntityType+":"+st.EntityID] = st
		}
	}
	for i := range records {
		k := records[i].EntityType + ":" + records[i].EntityID
		if st, ok := stateMap[k]; ok {
			if records[i].HLC == "" && st.BaseHLC != "" {
				records[i].HLC = st.BaseHLC
			}
			if len(records[i].FieldHLCs) == 0 && len(st.FieldHLCs) > 0 {
				records[i].FieldHLCs = st.FieldHLCs
			}
		}
		if records[i].HLC == "" {
			records[i].HLC = e.clock.Next()
		}
	}
	cursors := map[string]int64{}
	if list, err := e.ledger.ListSyncCursors(mod); err == nil {
		for _, c := range list {
			cursors[c.RemoteDeviceID] = c.LastSeq
		}
	}
	now := e.now()
	snap := ModuleSnapshot{
		Version:    ProtocolVersion,
		Module:     mod,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		CreatedAt:  now,
		Cursors:    cursors,
		Entities:   records,
	}
	devShort := cfg.DeviceID
	if len(devShort) > 8 {
		devShort = devShort[:8]
	}
	objKey := fmt.Sprintf("sync/%s/snapshots/%s_%s.enc", mod, now.Format("20060102T150405Z"), devShort)
	plain, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	sealed, err := Seal(key, objKey, plain)
	if err != nil {
		return "", err
	}
	if err := be.Put(ctx, objKey, sealed, "application/octet-stream"); err != nil {
		return "", err
	}
	return objKey, nil
}

// ListSnapshots lists immutable point-in-time snapshots for one module.
func (e *Engine) ListSnapshots(ctx context.Context, mod string) ([]SnapshotInfo, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}
	objs, err := be.List(ctx, fmt.Sprintf("sync/%s/snapshots/", mod))
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotInfo, 0, len(objs))
	for _, o := range objs {
		m, dev, ts, ok := parseSnapshotKey(o.Key)
		if !ok {
			continue
		}
		out = append(out, SnapshotInfo{Key: o.Key, Module: m, DeviceID: dev, Size: o.Size, CreatedAt: ts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// RestoreModuleSnapshot restores a module to a historical snapshot, creating a local pre-restore backup first.
func (e *Engine) RestoreModuleSnapshot(ctx context.Context, mod, snapshotKey string) (RestoreResult, error) {
	if !strings.HasPrefix(snapshotKey, fmt.Sprintf("sync/%s/snapshots/", mod)) {
		return RestoreResult{}, fmt.Errorf("快照路径不属于模块 %q", mod)
	}
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return RestoreResult{}, errSyncRunning
	}
	adapter := e.adapters[mod]
	if adapter == nil {
		e.mu.Unlock()
		return RestoreResult{}, fmt.Errorf("未知模块 %q", mod)
	}
	e.running = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.running = false
		e.mu.Unlock()
	}()

	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return RestoreResult{}, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return RestoreResult{}, err
	}
	key, _, _, err := e.loadOrVerifyKey(ctx, be, cfg, false)
	if err != nil {
		return RestoreResult{}, err
	}
	raw, err := be.Get(ctx, snapshotKey)
	if err != nil {
		return RestoreResult{}, err
	}
	plain, err := Open(key, snapshotKey, raw)
	if err != nil {
		return RestoreResult{}, err
	}
	var snap ModuleSnapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return RestoreResult{}, err
	}
	if snap.Module != "" && snap.Module != mod {
		return RestoreResult{}, fmt.Errorf("快照模块不匹配（期望 %s，实际 %s）", mod, snap.Module)
	}

	// Always save a local pre-restore safety snapshot before overwriting local state.
	_ = e.saveLocalPreRestoreBackup(ctx, cfg, []string{mod})

	res, err := adapter.RestoreSnapshot(ctx, snap.Entities, ApplyOpts{
		IncludeCredentials: cfg.SyncCredentials,
		LocalDeviceID:      cfg.DeviceID,
		LocalDeviceName:    cfg.DeviceName,
		ApplyMode:          "preview",
		Clock:              e.clock,
	})
	if err != nil {
		return res, err
	}
	e.markModuleRestored(ctx, be, cfg, mod, snapshotKey)
	e.emitModuleChanged(mod)
	return res, nil
}

// markModuleRestored clears entity baselines so restored data becomes the new authoritative state
// to push on the next sync, while advancing remote log cursors to current bucket heads so the next
// sync never treats this device as cold-start and re-pulls the stale/corrupted latest snapshot.
func (e *Engine) markModuleRestored(ctx context.Context, be Backend, cfg store.SyncSettings, mod, sourceKey string) {
	_ = e.ledger.ResetSyncStateForModule(mod)
	maxSeqByDev := map[string]int64{}
	if objs, err := be.List(ctx, fmt.Sprintf("sync/%s/logs/", mod)); err == nil {
		for _, o := range objs {
			if _, dev, seq, ok := parseLogKey(o.Key); ok && seq > maxSeqByDev[dev] {
				maxSeqByDev[dev] = seq
			}
		}
	}
	if _, hasSelf := maxSeqByDev[cfg.DeviceID]; !hasSelf {
		maxSeqByDev[cfg.DeviceID] = 0
	}
	for dev, seq := range maxSeqByDev {
		_ = e.ledger.UpsertSyncCursor(store.SyncCursor{
			Module:         mod,
			RemoteDeviceID: dev,
			LastSeq:        seq,
			LastSnapshot:   sourceKey,
		})
	}
}

// CreateDeviceBackup creates a full encrypted backup of all registered modules under backups/<device_id>/.
// If force is false and the content hash matches the latest backup, it skips uploading to save R2 space.
func (e *Engine) CreateDeviceBackup(ctx context.Context, force bool) (map[string]any, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}
	key, _, _, err := e.loadOrVerifyKey(ctx, be, cfg, true)
	if err != nil {
		return nil, err
	}

	// Quota guard before writing backup.
	if usage, uerr := ComputeUsage(ctx, be, cfg.QuotaMB); uerr == nil && usage.QuotaBlocked {
		gcRep, _ := RunGC(ctx, be, key, cfg, e.now(), true)
		if gcRep.Usage.QuotaBlocked {
			return nil, fmt.Errorf("云端空间已达配额上限 (%d MB)，请先清理旧备份或调高配额", cfg.QuotaMB)
		}
	}

	exportOpts := ExportOpts{
		IncludeCredentials: cfg.SyncCredentials,
		DeviceID:           cfg.DeviceID,
		DeviceName:         cfg.DeviceName,
	}
	modulesData := map[string][]ChangeRecord{}
	e.mu.Lock()
	adapters := make([]Adapter, 0, len(e.adapters))
	for _, a := range e.adapters {
		adapters = append(adapters, a)
	}
	e.mu.Unlock()
	for _, a := range adapters {
		recs, err := a.ExportAll(ctx, exportOpts)
		if err != nil {
			continue
		}
		modulesData[a.Module()] = recs
	}

	contentHash, err := CanonicalHash(modulesData)
	if err != nil {
		return nil, err
	}

	if !force {
		e.keyMu.Lock()
		lastHash := e.cachedBackup
		e.keyMu.Unlock()
		if lastHash == contentHash && lastHash != "" {
			return map[string]any{"skipped": true, "reason": "数据无变化，跳过重复备份", "content_hash": contentHash}, nil
		}
	}

	now := e.now()
	bk := DeviceBackup{
		Version:            ProtocolVersion,
		DeviceID:           cfg.DeviceID,
		DeviceName:         cfg.DeviceName,
		CreatedAt:          now,
		ContentHash:        contentHash,
		IncludeCredentials: cfg.SyncCredentials,
		Modules:            modulesData,
	}
	objKey := fmt.Sprintf("backups/%s/%s_full.enc", cfg.DeviceID, now.Format("20060102T150405Z"))
	plain, err := json.Marshal(bk)
	if err != nil {
		return nil, err
	}
	sealed, err := Seal(key, objKey, plain)
	if err != nil {
		return nil, err
	}
	if err := be.Put(ctx, objKey, sealed, "application/octet-stream"); err != nil {
		return nil, err
	}
	e.keyMu.Lock()
	e.cachedBackup = contentHash
	e.keyMu.Unlock()

	// Enforce per-device backup count cap immediately.
	_, _ = RunGC(ctx, be, key, cfg, now, false)

	return map[string]any{
		"ok":           true,
		"skipped":      false,
		"key":          objKey,
		"size":         len(sealed),
		"content_hash": contentHash,
		"created_at":   now,
	}, nil
}

// ListDeviceBackups lists all encrypted full backups across all devices in the bucket.
func (e *Engine) ListDeviceBackups(ctx context.Context) ([]BackupInfo, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}
	objs, err := be.List(ctx, "backups/")
	if err != nil {
		return nil, err
	}
	key, _, _, keyErr := e.loadOrVerifyKey(ctx, be, cfg, false)

	out := make([]BackupInfo, 0, len(objs))
	for _, o := range objs {
		dev, ts, ok := parseBackupKey(o.Key)
		if !ok {
			continue
		}
		info := BackupInfo{Key: o.Key, DeviceID: dev, Size: o.Size, CreatedAt: ts}
		if keyErr == nil {
			if raw, err := be.Get(ctx, o.Key); err == nil {
				if plain, err := Open(key, o.Key, raw); err == nil {
					var bk DeviceBackup
					if json.Unmarshal(plain, &bk) == nil {
						info.DeviceName = bk.DeviceName
						info.IncludeCredentials = bk.IncludeCredentials
						for m := range bk.Modules {
							info.Modules = append(info.Modules, m)
						}
						sort.Strings(info.Modules)
					}
				}
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// RestoreDeviceBackup restores selected modules from any device's encrypted full backup.
func (e *Engine) RestoreDeviceBackup(ctx context.Context, backupKey string, modules []string) (map[string]RestoreResult, error) {
	if len(modules) == 0 {
		return nil, errors.New("请至少勾选一个要恢复的模块")
	}
	if !strings.HasPrefix(backupKey, "backups/") {
		return nil, errors.New("无效的整机备份路径")
	}
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil, errSyncRunning
	}
	e.running = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.running = false
		e.mu.Unlock()
	}()

	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, err
	}
	key, _, _, err := e.loadOrVerifyKey(ctx, be, cfg, false)
	if err != nil {
		return nil, err
	}
	raw, err := be.Get(ctx, backupKey)
	if err != nil {
		return nil, err
	}
	plain, err := Open(key, backupKey, raw)
	if err != nil {
		return nil, err
	}
	var bk DeviceBackup
	if err := json.Unmarshal(plain, &bk); err != nil {
		return nil, err
	}

	// Create local safety pre-restore backup before mutating local data.
	orderedMods := e.prioritize(modules)
	_ = e.saveLocalPreRestoreBackup(ctx, cfg, orderedMods)

	results := map[string]RestoreResult{}
	for _, mod := range orderedMods {
		e.mu.Lock()
		adapter := e.adapters[mod]
		e.mu.Unlock()
		if adapter == nil {
			continue
		}
		recs, ok := bk.Modules[mod]
		if !ok {
			results[mod] = RestoreResult{Warnings: []string{"该备份中不含此模块数据"}}
			continue
		}
		res, err := adapter.RestoreSnapshot(ctx, recs, ApplyOpts{
			IncludeCredentials: cfg.SyncCredentials || bk.IncludeCredentials,
			LocalDeviceID:      cfg.DeviceID,
			LocalDeviceName:    cfg.DeviceName,
			ApplyMode:          "preview",
			Clock:              e.clock,
		})
		if err != nil {
			return results, fmt.Errorf("恢复模块 %s 失败: %w", mod, err)
		}
		results[mod] = res
		e.markModuleRestored(ctx, be, cfg, mod, backupKey)
		e.emitModuleChanged(mod)
	}
	return results, nil
}

func (e *Engine) saveLocalPreRestoreBackup(ctx context.Context, cfg store.SyncSettings, modules []string) error {
	if e.dataDir == "" {
		return nil
	}
	dir := filepath.Join(e.dataDir, "pre-restore-backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	snap := map[string][]ChangeRecord{}
	for _, mod := range modules {
		e.mu.Lock()
		a := e.adapters[mod]
		e.mu.Unlock()
		if a == nil {
			continue
		}
		if recs, err := a.ExportAll(ctx, ExportOpts{IncludeCredentials: true, DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName}); err == nil {
			snap[mod] = recs
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("pre-restore-%s.json", e.now().Format("20060102T150405Z"))
	return os.WriteFile(filepath.Join(dir, name), raw, 0o600)
}

// ManualGC executes garbage collection immediately and refreshes cached usage.
func (e *Engine) ManualGC(ctx context.Context) (GCReport, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return GCReport{}, err
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return GCReport{}, err
	}
	key, _, _, _ := e.loadOrVerifyKey(ctx, be, cfg, false)
	rep, err := RunGC(ctx, be, key, cfg, e.now(), false)
	if err != nil {
		return rep, err
	}
	e.mu.Lock()
	e.lastUsage = rep.Usage
	e.mu.Unlock()
	return rep, nil
}

// Status returns the current sync status snapshot for GET /api/sync/status.
func (e *Engine) Status(ctx context.Context, refreshUsage bool) (SyncStatus, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return SyncStatus{}, err
	}
	pendingMap, _ := e.ledger.CountSyncOutbox()
	conflicts, _ := e.ledger.ListSyncConflicts(true)

	e.mu.Lock()
	usage := e.lastUsage
	running := e.running
	lastSync := e.lastSyncAt
	lastErr := e.lastError
	modCopy := map[string]*ModuleSyncStatus{}
	for k, v := range e.modStatus {
		cp := *v
		modCopy[k] = &cp
	}
	e.mu.Unlock()

	if refreshUsage && isConfigured(cfg) {
		if be, err := e.backendFor(cfg); err == nil {
			if u, err := ComputeUsage(ctx, be, cfg.QuotaMB); err == nil {
				usage = u
				e.mu.Lock()
				e.lastUsage = u
				e.mu.Unlock()
			}
		}
	}
	if usage.QuotaBytes == 0 {
		usage.QuotaBytes = int64(cfg.QuotaMB) * 1024 * 1024
		usage.ByModule = map[string]int64{}
		usage.ByBackup = map[string]int64{}
	}

	metas := e.Modules()
	mods := make([]ModuleSyncStatus, 0, len(metas))
	for _, m := range metas {
		id := m.ID
		ms := ModuleSyncStatus{
			Module:       id,
			Enabled:      cfg.ModuleEnabled(id),
			PendingCount: pendingMap[id],
		}
		if prev, ok := modCopy[id]; ok {
			ms.LastSyncAt = prev.LastSyncAt
			ms.LastError = prev.LastError
			ms.Pulled = prev.Pulled
			ms.Pushed = prev.Pushed
		}
		mods = append(mods, ms)
	}

	return SyncStatus{
		Configured:    isConfigured(cfg),
		Enabled:       cfg.Enabled,
		Running:       running,
		DeviceID:      cfg.DeviceID,
		DeviceName:    cfg.DeviceName,
		LastSyncAt:    lastSync,
		LastError:     lastErr,
		KeyEpoch:      cfg.KeyEpoch,
		OpenConflicts: len(conflicts),
		Usage:         usage,
		Modules:       mods,
	}, nil
}

func (e *Engine) emitSyncStatus(rep RunReport) {
	sev := "ok"
	summary := "多端同步完成"
	detail := ""
	if rep.Error != "" {
		sev = "error"
		summary = "多端同步失败"
		detail = rep.Error
	} else if len(rep.Warnings) > 0 {
		sev = "warn"
		summary = "云端同步空间告警"
		detail = strings.Join(rep.Warnings, "；")
	}
	e.notify(Notice{Kind: NoticeStatus, Severity: sev, Summary: summary, Detail: detail})
}

func (e *Engine) emitConflict(c store.SyncConflict) {
	e.notify(Notice{Kind: NoticeConflict, Module: c.Module, Severity: "warn", Summary: c.Summary})
}

func (e *Engine) emitModuleChanged(mod string) {
	e.notify(Notice{Kind: NoticeModuleChanged, Module: mod, Severity: "info"})
}

// ModuleBlobChannel opens the encrypted sync bucket for a module's file bodies (blobs/<module>/<sha256>).
// It requires sync to be configured and enabled with the module selected; the returned key is the
// current sync encryption key (callers Seal with the object key as AAD, exactly like log batches).
func (e *Engine) ModuleBlobChannel(ctx context.Context, module string) (Backend, []byte, error) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, nil, err
	}
	if !isConfigured(cfg) {
		return nil, nil, errors.New("多端同步尚未配置")
	}
	if !cfg.Enabled {
		return nil, nil, errors.New("多端同步未启用")
	}
	if !cfg.ModuleEnabled(module) {
		return nil, nil, fmt.Errorf("同步设置中未勾选「%s」", e.ModuleMeta(module).Title)
	}
	be, err := e.backendFor(cfg)
	if err != nil {
		return nil, nil, err
	}
	key, _, _, err := e.loadOrVerifyKey(ctx, be, cfg, false)
	if err != nil {
		return nil, nil, err
	}
	return be, key, nil
}
