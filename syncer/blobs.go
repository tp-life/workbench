package syncer

import (
	"context"
	"errors"
	"fmt"
)

// BlobChannelProvider opens a module's encrypted file-body channel on the sync bucket
// (blobs/<module>/<sha256>). *Engine implements it; hosts with their own engine may supply another.
type BlobChannelProvider interface {
	ModuleBlobChannel(ctx context.Context, module string) (Backend, []byte, error)
}

// BlobChannelHinter is optionally implemented by a BlobChannelProvider to explain, without network
// access, why a module's channel is unavailable ("" when it should open).
type BlobChannelHinter interface {
	ModuleBlobChannelHint(module string) string
}

// ModuleBlobChannelHint reports why ModuleBlobChannel would fail for module ("" when sync is
// configured, enabled and has the module selected).
func (e *Engine) ModuleBlobChannelHint(module string) string {
	cfg, err := e.settings.GetSyncSettings()
	switch {
	case err != nil:
		return err.Error()
	case !isConfigured(cfg):
		return "多端同步尚未配置"
	case !cfg.Enabled:
		return "多端同步未启用"
	case !cfg.ModuleEnabled(module):
		return fmt.Sprintf("同步设置中未勾选「%s」", e.ModuleMeta(module).Title)
	}
	return ""
}

// SealedBlobStore is a module's view of its encrypted blob channel: every object is sealed with the
// sync key using its object key as AAD, so modules handle plaintext only.
type SealedBlobStore struct {
	be  Backend
	key []byte
}

// NewSealedBlobStore wraps an opened channel (see BlobChannelProvider).
func NewSealedBlobStore(be Backend, key []byte) *SealedBlobStore {
	return &SealedBlobStore{be: be, key: key}
}

// OpenSealedBlobStore opens module's channel on p.
func OpenSealedBlobStore(ctx context.Context, p BlobChannelProvider, module string) (*SealedBlobStore, error) {
	if p == nil {
		return nil, errors.New("多端同步不可用")
	}
	be, key, err := p.ModuleBlobChannel(ctx, module)
	if err != nil {
		return nil, err
	}
	return NewSealedBlobStore(be, key), nil
}

// Backend returns the raw (sealed) backend, e.g. for usage reports.
func (s *SealedBlobStore) Backend() Backend { return s.be }

// Head reports whether key exists (ErrNotFound when it does not).
func (s *SealedBlobStore) Head(ctx context.Context, key string) error {
	_, err := s.be.Head(ctx, key)
	return err
}

// Get downloads and opens key (ErrNotFound when it does not exist).
func (s *SealedBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	sealed, err := s.be.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return Open(s.key, key, sealed)
}

// Put seals and uploads plaintext under key.
func (s *SealedBlobStore) Put(ctx context.Context, key string, plaintext []byte) error {
	sealed, err := Seal(s.key, key, plaintext)
	if err != nil {
		return err
	}
	return s.be.Put(ctx, key, sealed, "application/octet-stream")
}

// Delete removes key.
func (s *SealedBlobStore) Delete(ctx context.Context, key string) error {
	return s.be.Delete(ctx, key)
}

// List lists objects under prefix.
func (s *SealedBlobStore) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	return s.be.List(ctx, prefix)
}
