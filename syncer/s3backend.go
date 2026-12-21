package syncer

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/objstore"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// S3Backend adapts objstore.Client to Backend under a fixed prefix.
type S3Backend struct {
	client *objstore.Client
	prefix string // normalized without leading/trailing slash
}

// NewS3Backend builds a private S3/R2 backend from SyncSettings.
func NewS3Backend(cfg store.SyncSettings) (*S3Backend, error) {
	c, err := objstore.New(objstore.Config{
		Endpoint:  cfg.Endpoint,
		Region:    cfg.Region,
		Bucket:    cfg.Bucket,
		AccessKey: cfg.AccessKey,
		SecretKey: cfg.SecretKey,
		PathStyle: cfg.PathStyle,
		PublicACL: false, // sync bucket is strictly private
	})
	if err != nil {
		return nil, err
	}
	return &S3Backend{
		client: c,
		prefix: strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
	}, nil
}

func (b *S3Backend) fullKey(key string) string {
	key = strings.TrimLeft(key, "/")
	if b.prefix == "" {
		return key
	}
	return b.prefix + "/" + key
}

func (b *S3Backend) trimKey(full string) string {
	if b.prefix == "" {
		return full
	}
	return strings.TrimPrefix(full, b.prefix+"/")
}

func (b *S3Backend) Put(ctx context.Context, key string, body []byte, contentType string) error {
	return b.client.PutPrivate(ctx, b.fullKey(key), body, contentType)
}

func (b *S3Backend) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := b.client.Get(ctx, b.fullKey(key))
	if errors.Is(err, objstore.ErrNotFound) {
		return nil, ErrNotFound
	}
	return data, err
}

func (b *S3Backend) Head(ctx context.Context, key string) (ObjectInfo, error) {
	info, err := b.client.Head(ctx, b.fullKey(key))
	if errors.Is(err, objstore.ErrNotFound) {
		return ObjectInfo{}, ErrNotFound
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	return ObjectInfo{Key: key, Size: info.Size, LastModified: info.LastModified}, nil
}

func (b *S3Backend) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	fullPrefix := b.fullKey(prefix)
	items, err := b.client.List(ctx, fullPrefix, "")
	if err != nil {
		return nil, err
	}
	out := make([]ObjectInfo, 0, len(items))
	for _, it := range items {
		out = append(out, ObjectInfo{
			Key:          b.trimKey(it.Key),
			Size:         it.Size,
			LastModified: it.LastModified,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (b *S3Backend) Delete(ctx context.Context, key string) error {
	return b.client.Delete(ctx, b.fullKey(key))
}
