package connectors

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/workbench/extensions/plugins"
)

/*
 * Managed connector packages (workbench-managed-v1).
 *
 * Both sources share one layout and one offline manifest, so nothing has to run before the user
 * sees what they are installing:
 *
 *   - local archive (.zip / .tar.gz): workbench-connector.json (or dashbord-connector.json) at
 *     the package root (one wrapping directory is tolerated) and the executable either as <bin>
 *     (single platform) or bin/<os>_<arch>/<bin> (multi-platform);
 *   - GitHub release: the offline manifest attached as a release asset, the platform package
 *     matched by runtime.asset ({version} {os} {arch}), verified by sha256 (GitHub digest,
 *     <asset>.sha256 or a checksums file; none → refused).
 *
 * Staging: uploads and downloads are unpacked into <tools>/.staging/<token>/ with Zip Slip,
 * link, file-count and size guards; the preview is shown from there. Only the user's confirmation
 * moves the package atomically to <tools>/<id>/<version>/ (rename on the same filesystem).
 */

const (
	stageTTL        = 30 * time.Minute
	maxPackageFiles = 4096
	maxUploadBytes  = maxToolDownload
)

var versionDirRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// stagedPackage is a package waiting for the user's confirmation.
type stagedPackage struct {
	token   string
	source  string // local_archive | github
	dir     string // staging directory (local archive: unpacked package root inside it)
	root    string // package root (holds the manifest) once unpacked
	binRel  string // executable relative to root ("" until unpacked: GitHub)
	mf      *Manifest
	raw     []byte
	repo    string
	tag     string
	asset   plugins.ReleaseAsset
	sha256  string
	shaFrom string
	size    int64
	created time.Time
}

// ManagedPreview is what the user confirms before a managed connector is installed.
type ManagedPreview struct {
	Token          string            `json:"token"`
	Source         string            `json:"source"`
	Manifest       *Manifest         `json:"manifest"`
	Repo           string            `json:"repo,omitempty"`
	Tag            string            `json:"tag,omitempty"`
	Asset          string            `json:"asset,omitempty"`
	SHA256         string            `json:"sha256,omitempty"`
	SHA256Source   string            `json:"sha256_source,omitempty"`
	Size           int64             `json:"size,omitempty"`
	Bin            string            `json:"bin"`
	Platform       string            `json:"platform"`
	Transport      string            `json:"transport"`
	SuggestedID    string            `json:"suggested_id"`
	IDConflict     string            `json:"id_conflict,omitempty"`
	ExistingID     string            `json:"existing_id,omitempty"`
	CurrentVersion string            `json:"current_version,omitempty"`
	PermLabels     map[string]string `json:"perm_labels"`
	Steps          []string          `json:"steps"`
	Allowed        bool              `json:"allowed"`
}

func (m *Module) stagingDir() string { return filepath.Join(m.toolsDir(), ".staging") }

// newStage registers a staged package (expired ones are removed).
func (m *Module) newStage(sp *stagedPackage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stages == nil {
		m.stages = map[string]*stagedPackage{}
	}
	for tok, old := range m.stages {
		if time.Since(old.created) > stageTTL {
			_ = os.RemoveAll(old.dir)
			delete(m.stages, tok)
		}
	}
	m.stages[sp.token] = sp
}

// takeStage removes and returns a staged package.
func (m *Module) takeStage(token string) *stagedPackage {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp := m.stages[token]
	delete(m.stages, token)
	if sp != nil && time.Since(sp.created) > stageTTL {
		_ = os.RemoveAll(sp.dir)
		return nil
	}
	return sp
}

func (m *Module) peekStage(token string) *stagedPackage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stages[token]
}

func (m *Module) dropStages() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for tok, sp := range m.stages {
		_ = os.RemoveAll(sp.dir)
		delete(m.stages, tok)
	}
	_ = os.RemoveAll(m.stagingDir())
}

// ---------------------------------------------------------------- safe extraction

var errUnsafeArchive = errors.New("压缩包不安全")

// safeEntryPath validates one archive entry name and returns it cleaned (slash separated).
func safeEntryPath(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return "", fmt.Errorf("%w：条目名 %q 不合法", errUnsafeArchive, name)
	}
	if strings.HasPrefix(name, "/") || (len(name) > 1 && name[1] == ':') {
		return "", fmt.Errorf("%w：条目 %q 使用了绝对路径", errUnsafeArchive, name)
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w：条目 %q 指向解压目录之外（路径穿越）", errUnsafeArchive, name)
	}
	return clean, nil
}

type extractor struct {
	dest  string
	files int
	total int64
}

func (x *extractor) target(name string) (string, error) {
	clean, err := safeEntryPath(name)
	if err != nil {
		return "", err
	}
	if clean == "." {
		return "", nil
	}
	p := filepath.Join(x.dest, filepath.FromSlash(clean))
	rel, err := filepath.Rel(x.dest, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w：条目 %q 指向解压目录之外（路径穿越）", errUnsafeArchive, name)
	}
	return p, nil
}

func (x *extractor) file(name string, mode os.FileMode, declared int64, r io.Reader) error {
	p, err := x.target(name)
	if err != nil || p == "" {
		return err
	}
	x.files++
	if x.files > maxPackageFiles {
		return fmt.Errorf("%w：文件数超过 %d 个", errUnsafeArchive, maxPackageFiles)
	}
	if declared > maxToolBinary || x.total+max(declared, 0) > maxToolBinary {
		return fmt.Errorf("%w：解压后超过 %d MB 上限", errUnsafeArchive, maxToolBinary>>20)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w：条目 %q 重复", errUnsafeArchive, name)
		}
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxToolBinary-x.total+1))
	f.Close()
	x.total += n
	if err != nil {
		return err
	}
	if x.total > maxToolBinary {
		return fmt.Errorf("%w：解压后超过 %d MB 上限", errUnsafeArchive, maxToolBinary>>20)
	}
	return nil
}

func (x *extractor) dir(name string) error {
	p, err := x.target(name)
	if err != nil || p == "" {
		return err
	}
	return os.MkdirAll(p, 0o755)
}

// sniffArchive tells a zip from a gzip (tar.gz) by the first bytes.
func sniffArchive(f *os.File) (string, error) {
	head := make([]byte, 4)
	n, _ := f.ReadAt(head, 0)
	switch {
	case n >= 4 && string(head[:4]) == "PK\x03\x04":
		return "zip", nil
	case n >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return "tar.gz", nil
	}
	return "", errors.New("只支持 .zip 和 .tar.gz 压缩包")
}

// extractArchive unpacks a .zip / .tar.gz file into dest with the safety guards.
func extractArchive(file string, dest string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	kind, err := sniffArchive(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	x := &extractor{dest: dest}
	switch kind {
	case "zip":
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return fmt.Errorf("读取 zip 失败：%w", err)
		}
		for _, zf := range zr.File {
			mode := zf.Mode()
			switch {
			case mode.IsDir():
				if err := x.dir(zf.Name); err != nil {
					return err
				}
			case mode.IsRegular():
				if zf.UncompressedSize64 > maxToolBinary {
					return fmt.Errorf("%w：%s 超过 %d MB 上限", errUnsafeArchive, zf.Name, maxToolBinary>>20)
				}
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				err = x.file(zf.Name, mode, int64(zf.UncompressedSize64), rc)
				rc.Close()
				if err != nil {
					return err
				}
			default:
				return fmt.Errorf("%w：%s 是符号链接或特殊文件，已拒绝", errUnsafeArchive, zf.Name)
			}
		}
	case "tar.gz":
		gz, err := gzip.NewReader(bufio.NewReader(f))
		if err != nil {
			return fmt.Errorf("读取 tar.gz 失败：%w", err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("读取 tar.gz 失败：%w", err)
			}
			switch h.Typeflag {
			case tar.TypeDir:
				if err := x.dir(h.Name); err != nil {
					return err
				}
			case tar.TypeReg:
				if err := x.file(h.Name, os.FileMode(h.Mode), h.Size, tr); err != nil {
					return err
				}
			case tar.TypeXGlobalHeader, tar.TypeXHeader:
			default:
				return fmt.Errorf("%w：%s 是符号链接、硬链接或特殊文件，已拒绝", errUnsafeArchive, h.Name)
			}
		}
	}
	return nil
}

// packageRoot finds the directory holding the offline manifest: dest itself, or its single
// wrapping directory.
func packageRoot(dest string) (string, string, error) {
	find := func(dir string) string {
		for _, n := range ManifestFileNames {
			if fi, err := os.Lstat(filepath.Join(dir, n)); err == nil && fi.Mode().IsRegular() {
				return n
			}
		}
		return ""
	}
	if n := find(dest); n != "" {
		return dest, n, nil
	}
	entries, err := os.ReadDir(dest)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		sub := filepath.Join(dest, entries[0].Name())
		if n := find(sub); n != "" {
			return sub, n, nil
		}
	}
	return "", "", errors.New("压缩包根目录里没有 workbench-connector.json（或 dashbord-connector.json）离线清单")
}

// findPackageBin locates the platform executable inside a package root.
func findPackageBin(root, bin, goos, goarch string) (string, error) {
	names := []string{bin}
	if goos == "windows" && !strings.HasSuffix(strings.ToLower(bin), ".exe") {
		names = []string{bin + ".exe", bin}
	}
	var cands []string
	for _, n := range names {
		cands = append(cands, path.Join("bin", goos+"_"+goarch, n), path.Join("bin", goos+"-"+goarch, n), n, path.Join("bin", n))
	}
	for _, c := range cands {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c)))
		if err == nil && fi.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", fmt.Errorf("压缩包里没有适合 %s/%s 的可执行文件 %s（单平台放在根目录，多平台放在 bin/<os>_<arch>/）", goos, goarch, bin)
}

func readPackageManifest(root, name string) (*Manifest, []byte, error) {
	raw, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		return nil, nil, err
	}
	mf, err := ParseManifest(raw)
	if err != nil {
		return nil, nil, err
	}
	if mf.Runtime == nil {
		return nil, nil, errors.New("清单没有 runtime 段：这不是托管型连接器（workbench-managed-v1），请改用「接入远程地址」")
	}
	return mf, raw, nil
}

// stageArchive saves an uploaded archive, unpacks it and validates the package.
func (m *Module) stageArchive(r io.Reader) (*stagedPackage, error) {
	tok := randomHex(16)
	dir := filepath.Join(m.stagingDir(), tok)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fail := func(err error) (*stagedPackage, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	file := filepath.Join(dir, "upload")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxUploadBytes+1))
	f.Close()
	if err != nil {
		return fail(err)
	}
	if n > maxUploadBytes {
		return fail(fmt.Errorf("压缩包超过 %d MB 上限", maxUploadBytes>>20))
	}
	pkg := filepath.Join(dir, "pkg")
	if err := extractArchive(file, pkg); err != nil {
		return fail(err)
	}
	_ = os.Remove(file)
	root, name, err := packageRoot(pkg)
	if err != nil {
		return fail(err)
	}
	mf, raw, err := readPackageManifest(root, name)
	if err != nil {
		return fail(err)
	}
	binRel, err := findPackageBin(root, mf.Runtime.Bin, m.genGOOS(), m.goarch())
	if err != nil {
		return fail(err)
	}
	sp := &stagedPackage{token: tok, source: InstallSourceLocalArchive, dir: dir, root: root, binRel: binRel, mf: mf, raw: raw, size: n, created: time.Now()}
	if mf.Runtime.Repo != "" {
		sp.repo = mf.Runtime.Repo
	}
	m.newStage(sp)
	return sp, nil
}

var repoURLRe = regexp.MustCompile(`^(?:https?://)?(?:www\.)?github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// NormalizeRepo accepts owner/name or a github.com URL.
func NormalizeRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	if m := repoURLRe.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if !repoRe.MatchString(s) {
		return "", errors.New("仓库需要是 owner/name 或 github.com 链接")
	}
	return s, nil
}

// stageGitHub reads a release's offline manifest and resolves (but does not download yet) the
// platform package and its published digest.
func (m *Module) stageGitHub(ctx context.Context, repo, tag string) (*stagedPackage, error) {
	if m.Releases == nil {
		return nil, errors.New("无法访问 GitHub")
	}
	rel, err := m.Releases.GitHubRelease(ctx, repo, tag)
	if err != nil {
		return nil, err
	}
	var mfAsset *plugins.ReleaseAsset
	for _, want := range ManifestFileNames {
		for i := range rel.Assets {
			if rel.Assets[i].Name == want {
				mfAsset = &rel.Assets[i]
				break
			}
		}
		if mfAsset != nil {
			break
		}
	}
	if mfAsset == nil {
		return nil, fmt.Errorf("github.com/%s 的 Release %s 没有附带 workbench-connector.json 离线清单（托管型连接器需要它）", repo, rel.Tag)
	}
	raw, err := m.Releases.GitHubAsset(ctx, mfAsset.URL, maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("下载离线清单失败：%w", err)
	}
	mf, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	if mf.Runtime == nil {
		return nil, errors.New("清单没有 runtime 段：这不是托管型连接器（workbench-managed-v1）")
	}
	im := InstallMethod{Kind: "github_release", Repo: repo, Asset: mf.Runtime.Asset, Bin: mf.Runtime.Bin}
	asset, err := pickAsset(rel, im, m.genGOOS(), m.goarch())
	if err != nil {
		return nil, err
	}
	if asset.Size > maxToolDownload {
		return nil, fmt.Errorf("%s 超过 %d MB 上限", asset.Name, maxToolDownload>>20)
	}
	sum, from, err := m.expectedSHA256(ctx, rel, asset)
	if err != nil {
		return nil, err
	}
	tok := randomHex(16)
	sp := &stagedPackage{
		token: tok, source: InstallSourceGitHub, dir: filepath.Join(m.stagingDir(), tok), mf: mf, raw: raw,
		repo: repo, tag: rel.Tag, asset: asset, sha256: sum, shaFrom: from, size: asset.Size, created: time.Now(),
	}
	m.newStage(sp)
	return sp, nil
}

// fetchStaged downloads and unpacks a GitHub package into its staging directory.
func (m *Module) fetchStaged(ctx context.Context, sp *stagedPackage, logf func(string, ...any)) error {
	if sp.root != "" {
		return nil
	}
	if err := os.MkdirAll(sp.dir, 0o700); err != nil {
		return err
	}
	logf("下载 %s（%s，%.1f MB）", sp.asset.Name, sp.tag, float64(sp.asset.Size)/(1<<20))
	data, err := m.Releases.GitHubAsset(ctx, sp.asset.URL, maxToolDownload)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != sp.sha256 {
		return fmt.Errorf("sha256 校验失败：期望 %s（来自 %s），实际 %s。已丢弃下载内容", sp.sha256, sp.shaFrom, got)
	}
	logf("sha256 校验通过（%s）", sp.shaFrom)
	pkg := filepath.Join(sp.dir, "pkg")
	bin := sp.mf.Runtime.Bin
	switch archiveKind(sp.asset.Name) {
	case "tar.gz", "zip":
		file := filepath.Join(sp.dir, "download")
		if err := os.WriteFile(file, data, 0o600); err != nil {
			return err
		}
		if err := extractArchive(file, pkg); err != nil {
			return err
		}
		_ = os.Remove(file)
		root := pkg
		if r, _, err := packageRoot(pkg); err == nil {
			root = r
		} else if entries, err := os.ReadDir(pkg); err == nil && len(entries) == 1 && entries[0].IsDir() {
			root = filepath.Join(pkg, entries[0].Name())
		}
		rel, err := findPackageBin(root, bin, m.genGOOS(), m.goarch())
		if err != nil {
			return err
		}
		sp.root, sp.binRel = root, rel
	default:
		exe, err := extractBinary(sp.asset.Name, data, bin)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(pkg, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(pkg, bin), exe, 0o755); err != nil {
			return err
		}
		sp.root, sp.binRel = pkg, bin
	}
	// The release's offline manifest is authoritative: store it next to the program.
	for _, n := range ManifestFileNames {
		_ = os.Remove(filepath.Join(sp.root, n))
	}
	return os.WriteFile(filepath.Join(sp.root, ManifestFileNames[0]), sp.raw, 0o644)
}

// commitPackage moves a staged package to <tools>/<id>/<version>/ and returns its install record.
func (m *Module) commitPackage(sp *stagedPackage, id string) (*ManagedLocal, error) {
	if !versionDirRe.MatchString(sp.mf.Version) {
		return nil, fmt.Errorf("版本号 %q 不能作为目录名", sp.mf.Version)
	}
	if err := os.Chmod(filepath.Join(sp.root, filepath.FromSlash(sp.binRel)), 0o755); err != nil {
		return nil, err
	}
	base := filepath.Join(m.toolsDir(), id)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	dest := filepath.Join(base, sp.mf.Version)
	var replaced string
	if _, err := os.Lstat(dest); err == nil {
		// Reinstalling the same version: keep the old copy aside until the new one is in place.
		replaced = dest + ".replaced-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if err := os.Rename(dest, replaced); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(sp.root, dest); err != nil {
		if replaced != "" {
			_ = os.Rename(replaced, dest)
		}
		return nil, err
	}
	if replaced != "" {
		_ = os.RemoveAll(replaced)
	}
	_ = os.RemoveAll(sp.dir)
	ml := &ManagedLocal{
		Version: sp.mf.Version, Dir: dest, Bin: sp.binRel, Source: sp.source, Repo: sp.repo, Tag: sp.tag,
		Asset: sp.asset.Name, SHA256: sp.sha256, InstalledAt: time.Now().UTC(),
	}
	return ml, nil
}

// pruneVersions removes installed versions other than the current and previous one.
func (m *Module) pruneVersions(id string, ml *ManagedLocal) {
	keep := map[string]bool{}
	if ml != nil {
		keep[filepath.Base(ml.Dir)] = true
		if ml.Previous != nil {
			keep[filepath.Base(ml.Previous.Dir)] = true
		}
	}
	base := filepath.Join(m.toolsDir(), id)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && !keep[e.Name()] {
			_ = os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}
