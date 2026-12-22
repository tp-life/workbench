package plugins

import (
	"context"
	"fmt"
	"net/http"
)

// ReleaseAsset is one file of a GitHub release.
type ReleaseAsset struct {
	Name   string
	URL    string // API URL (download with Accept: application/octet-stream)
	Size   int64
	Digest string // "sha256:<hex>" when GitHub provides it
}

// Release is a GitHub release (tag and assets).
type Release struct {
	Tag    string
	Assets []ReleaseAsset
}

// GitHubRelease fetches a release of repo ("" tag = latest) with the plugin store's GitHub access
// (saved token, proxy fallback). Used by the external connectors' one-click install.
func (m *Module) GitHubRelease(ctx context.Context, repo, tag string) (*Release, error) {
	rel, ok, err := m.gh().release(ctx, repo, tag)
	if err != nil {
		return nil, err
	}
	if !ok {
		if tag == "" {
			return nil, fmt.Errorf("仓库 %s 还没有发布 Release", repo)
		}
		return nil, fmt.Errorf("仓库 %s 没有版本 %s", repo, tag)
	}
	out := &Release{Tag: rel.TagName}
	for _, a := range rel.Assets {
		out.Assets = append(out.Assets, ReleaseAsset{Name: a.Name, URL: a.URL, Size: a.Size, Digest: a.Digest})
	}
	return out, nil
}

// GitHubAsset downloads a release asset by its API URL, at most limit bytes.
func (m *Module) GitHubAsset(ctx context.Context, apiURL string, limit int64) ([]byte, error) {
	status, body, err := m.gh().get(ctx, apiURL, "application/octet-stream", limit)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ghErr(status, body)
	}
	return body, nil
}
