// Package datadir guards an application data directory against concurrent writers using an
// exclusive advisory flock and computes a privacy-preserving directory hash ID.
package datadir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const (
	ExitLocked       = 75
	ExitSchemaTooNew = 76
)

var ErrLocked = errors.New("datadir: directory is already locked by another running instance")

type Holder struct {
	AppID       string `json:"app_id,omitempty"`
	PID         int    `json:"pid"`
	Addr        string `json:"addr"`
	ConsoleAddr string `json:"console_addr,omitempty"`
	Version     string `json:"version,omitempty"`
}

type Lock struct {
	f *os.File
}

func Acquire(dir, lockFileName string, h Holder) (*Lock, *Holder, error) {
	if lockFileName == "" {
		lockFileName = "workbench.lock"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, lockFileName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errWouldBlock) {
			other, _ := ReadHolder(dir, lockFileName)
			return nil, other, ErrLocked
		}
		return nil, nil, err
	}
	data, err := json.Marshal(h)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt(append(data, '\n'), 0)
		_ = f.Sync()
	}
	return &Lock{f: f}, nil, nil
}

func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Truncate(0)
	_ = unlockFile(l.f)
	_ = l.f.Close()
	l.f = nil
}

func ReadHolder(dir, lockFileName string) (*Holder, error) {
	if lockFileName == "" {
		lockFileName = "workbench.lock"
	}
	data, err := os.ReadFile(filepath.Join(dir, lockFileName))
	if err != nil {
		return nil, err
	}
	var h Holder
	if err := json.Unmarshal(data, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

func ID(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(sum[:])[:16]
}
