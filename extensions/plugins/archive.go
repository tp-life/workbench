package plugins

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Package limits.
const (
	MaxPackageBytes   = 20 << 20
	MaxExtractedBytes = 50 << 20
	MaxPackageFiles   = 500
)

// extractZip unpacks data into dest safely: every entry must stay under dest after cleaning, no
// symlinks or absolute paths, and the total size / file count are capped.
func extractZip(data []byte, dest string) error {
	if len(data) > MaxPackageBytes {
		return fmt.Errorf("插件包超过 %d MB 上限", MaxPackageBytes>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("不是有效的 zip 文件：%w", err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	root, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	var total int64
	files := 0
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if name == "" || strings.HasPrefix(name, "/") || filepath.IsAbs(name) || (len(name) > 1 && name[1] == ':') {
			return fmt.Errorf("压缩包包含非法路径 %q", f.Name)
		}
		for _, seg := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
			if seg == ".." {
				return fmt.Errorf("压缩包包含越界路径 %q", f.Name)
			}
		}
		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 || (mode&fs.ModeType != 0 && !mode.IsDir()) {
			return fmt.Errorf("压缩包包含不允许的链接或特殊文件 %q", f.Name)
		}
		target := filepath.Join(root, filepath.FromSlash(path.Clean("/"+name)))
		if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return fmt.Errorf("压缩包包含越界路径 %q", f.Name)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		files++
		if files > MaxPackageFiles {
			return fmt.Errorf("插件包文件数超过 %d 个上限", MaxPackageFiles)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(rc, MaxExtractedBytes-total+1))
		rc.Close()
		cerr := out.Close()
		if err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
		total += n
		if total > MaxExtractedBytes {
			return fmt.Errorf("插件包解压后超过 %d MB 上限", MaxExtractedBytes>>20)
		}
	}
	return nil
}

// findPackageRoot locates the directory holding manifest.json: the root, dist/, or the single
// top-level directory (GitHub zipballs) and its dist/.
func findPackageRoot(dir string) (string, error) {
	candidates := []string{dir, filepath.Join(dir, "dist")}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "__MACOSX" {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) == 1 {
		top := filepath.Join(dir, dirs[0])
		candidates = append(candidates, top, filepath.Join(top, "dist"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(filepath.Join(c, "manifest.json")); err == nil && st.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", errors.New("插件包中找不到 manifest.json（应位于根目录或 dist/ 下）")
}

// readPackage reads and validates manifest.json in root and checks the entry file exists.
func readPackage(root string) (*Manifest, []byte, error) {
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("读取 manifest.json 失败：%w", err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return nil, nil, err
	}
	if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(m.Entry))); err != nil || !st.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("入口文件 %s 不存在", m.Entry)
	}
	return m, raw, nil
}
