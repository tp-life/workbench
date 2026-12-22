package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const githubTimeout = 90 * time.Second

var (
	repoRe    = regexp.MustCompile(`^([A-Za-z0-9_.-]{1,100})/([A-Za-z0-9_.-]{1,100})$`)
	ghURLRe   = regexp.MustCompile(`^(?:https?://)?(?:www\.)?github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/(?:releases/tag|tree)/([^?#]+))?/?(?:[?#].*)?$`)
	safeRefRe = regexp.MustCompile(`^[A-Za-z0-9._/+-]{1,200}$`)
)

// GitHubSource is a parsed "owner/repo[@ref]".
type GitHubSource struct {
	Repo string // owner/repo
	Ref  string // tag / branch / commit; "" = latest release or default branch
}

// ParseGitHubSource accepts owner/repo, owner/repo@ref and github.com URLs.
func ParseGitHubSource(in string) (GitHubSource, error) {
	in = strings.TrimSpace(in)
	if m := ghURLRe.FindStringSubmatch(in); m != nil {
		src := GitHubSource{Repo: m[1] + "/" + m[2], Ref: strings.TrimSuffix(m[3], "/")}
		if src.Ref != "" && !safeRefRe.MatchString(src.Ref) {
			return GitHubSource{}, errors.New("版本引用不合法")
		}
		return src, nil
	}
	repo, ref, _ := strings.Cut(in, "@")
	if !repoRe.MatchString(repo) {
		return GitHubSource{}, errors.New("请输入 owner/repo、owner/repo@v1.0.0 或 GitHub 仓库地址")
	}
	if ref != "" && !safeRefRe.MatchString(ref) {
		return GitHubSource{}, errors.New("版本引用不合法")
	}
	return GitHubSource{Repo: repo, Ref: ref}, nil
}

// githubPackage is a downloaded package.
type githubPackage struct {
	Data       []byte
	ReleaseTag string // release the package belongs to: the asset's release, or the tag a zipball was cut from ("" for a branch zipball)
	Ref        string // resolved ref (tag or branch)
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
		Digest      string `json:"digest"` // "sha256:<hex>" (set by GitHub for newer uploads)
	} `json:"assets"`
}

// github performs authenticated GitHub API requests (direct first, then via the host proxy if reachable).
type github struct {
	base      string
	token     string
	transport http.RoundTripper
	proxy     func(ctx context.Context) (string, error)
}

func (g *github) clients(ctx context.Context) []*http.Client {
	if g.transport != nil {
		return []*http.Client{{Timeout: githubTimeout, Transport: g.transport}}
	}
	out := []*http.Client{{Timeout: githubTimeout, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}}
	if g.proxy != nil {
		if addr, err := g.proxy(ctx); err == nil && strings.TrimSpace(addr) != "" {
			if pu, err := url.Parse("http://" + strings.TrimSpace(addr)); err == nil {
				out = append(out, &http.Client{Timeout: githubTimeout, Transport: &http.Transport{Proxy: http.ProxyURL(pu)}})
			}
		}
	}
	return out
}

// get returns status and body (capped). Network errors fall through to the proxied client.
func (g *github) get(ctx context.Context, rawURL, accept string, limit int64) (int, []byte, error) {
	var lastErr error
	for _, c := range g.clients(ctx) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", UserAgent+"s")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if g.token != "" && strings.HasPrefix(rawURL, g.base) {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
		resp, err := c.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if int64(len(body)) > limit {
			return resp.StatusCode, nil, fmt.Errorf("下载内容超过 %d MB 上限", limit>>20)
		}
		return resp.StatusCode, body, nil
	}
	return 0, nil, fmt.Errorf("访问 GitHub 失败：%w", lastErr)
}

func ghErr(status int, body []byte) error {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	switch status {
	case http.StatusNotFound:
		return errors.New("仓库或版本不存在（私有仓库请先在「项目 → 设置」配置 GitHub Token）")
	case http.StatusForbidden, http.StatusTooManyRequests:
		return fmt.Errorf("GitHub 拒绝访问或已限流：%s（可配置 GitHub Token 提升配额）", e.Message)
	case http.StatusUnauthorized:
		return errors.New("GitHub Token 无效或已过期")
	}
	if e.Message != "" {
		return fmt.Errorf("GitHub 返回 %d：%s", status, e.Message)
	}
	return fmt.Errorf("GitHub 返回 %d", status)
}

// release fetches a release by tag ("" = latest); ok is false when there is none.
func (g *github) release(ctx context.Context, repo, tag string) (*ghRelease, bool, error) {
	u := g.base + "/repos/" + repo + "/releases/latest"
	if tag != "" {
		u = g.base + "/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	}
	status, body, err := g.get(ctx, u, "application/vnd.github+json", 4<<20)
	if err != nil {
		return nil, false, err
	}
	if status == http.StatusNotFound {
		return nil, false, nil
	}
	if status != http.StatusOK {
		return nil, false, ghErr(status, body)
	}
	var rel ghRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, false, err
	}
	return &rel, true, nil
}

// download resolves src to a package: a .zip asset of the release (tag or latest) first, else the
// zipball of the ref / default branch.
func (g *github) download(ctx context.Context, src GitHubSource) (*githubPackage, error) {
	rel, ok, err := g.release(ctx, src.Repo, src.Ref)
	if err != nil {
		return nil, err
	}
	if ok {
		for _, a := range rel.Assets {
			if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
				if a.Size > MaxPackageBytes {
					return nil, fmt.Errorf("Release 附件 %s 超过 %d MB 上限", a.Name, MaxPackageBytes>>20)
				}
				status, body, err := g.get(ctx, a.URL, "application/octet-stream", MaxPackageBytes)
				if err != nil {
					return nil, err
				}
				if status != http.StatusOK {
					return nil, ghErr(status, body)
				}
				return &githubPackage{Data: body, ReleaseTag: rel.TagName, Ref: rel.TagName}, nil
			}
		}
	}
	ref := src.Ref
	if ref == "" && ok {
		ref = rel.TagName
	}
	if ref == "" {
		status, body, err := g.get(ctx, g.base+"/repos/"+src.Repo, "application/vnd.github+json", 4<<20)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, ghErr(status, body)
		}
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		_ = json.Unmarshal(body, &info)
		ref = info.DefaultBranch
		if ref == "" {
			ref = "main"
		}
	}
	status, body, err := g.get(ctx, g.base+"/repos/"+src.Repo+"/zipball/"+url.PathEscape(ref), "application/vnd.github+json", MaxPackageBytes)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ghErr(status, body)
	}
	tag := ""
	if ok && ref == rel.TagName {
		tag = rel.TagName
	}
	return &githubPackage{Data: body, ReleaseTag: tag, Ref: ref}, nil
}
