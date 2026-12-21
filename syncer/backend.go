package syncer

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned when an object does not exist on the sync backend.
var ErrNotFound = errors.New("sync object not found")

// ObjectInfo describes one remote object (Key is relative to the configured prefix).
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// Backend abstracts remote object storage (Cloudflare R2 / S3 / Memory mock).
type Backend interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Head(ctx context.Context, key string) (ObjectInfo, error)
	List(ctx context.Context, prefix string) ([]ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

// MemoryBackend is an in-memory Backend for deterministic multi-client sync tests.
type MemoryBackend struct {
	mu            sync.RWMutex
	objects       map[string]memObj
	UploadedBytes int64
	PutCalls      int
}

type memObj struct {
	data []byte
	mod  time.Time
}

func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{objects: map[string]memObj{}}
}

func (m *MemoryBackend) ResetStats() {
	m.mu.Lock()
	m.UploadedBytes = 0
	m.PutCalls = 0
	m.mu.Unlock()
}

func (m *MemoryBackend) Put(_ context.Context, key string, body []byte, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), body...)
	m.objects[key] = memObj{data: cp, mod: time.Now().UTC()}
	m.UploadedBytes += int64(len(cp))
	m.PutCalls++
	return nil
}

// PutAt stores an object with an explicit timestamp (used by GC / GFS tests).
func (m *MemoryBackend) PutAt(key string, body []byte, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), body...)
	m.objects[key] = memObj{data: cp, mod: at.UTC()}
}

func (m *MemoryBackend) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.objects[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), o.data...), nil
}

func (m *MemoryBackend) Head(_ context.Context, key string) (ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.objects[key]
	if !ok {
		return ObjectInfo{}, ErrNotFound
	}
	return ObjectInfo{Key: key, Size: int64(len(o.data)), LastModified: o.mod}, nil
}

func (m *MemoryBackend) List(_ context.Context, prefix string) ([]ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ObjectInfo
	for k, o := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(o.data)), LastModified: o.mod})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (m *MemoryBackend) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	return nil
}
