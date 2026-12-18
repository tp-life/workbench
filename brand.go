// Package workbench is the standalone, white-label Workbench Host Kernel.
//
// External developers import this package to build their own single-binary, cross-platform
// personal or team workbench applications with isolated branding, data directories, modular
// SQLite migrations, multi-track media playback, declarative home layouts, and a permissioned
// cross-module capability & slot broker.
package workbench

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	ProfileDesktop = "desktop"
	ProfileServer  = "server"
)

var appIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// BrandConfig defines white-label identity and runtime isolation for a workbench distribution.
// Two applications with different AppID values can run side-by-side on the same machine without
// sharing ports, data directories, flock files, encryption keys, session cookies, or R2 prefixes.
type BrandConfig struct {
	// AppID is the machine-readable identifier (required, ^[a-z][a-z0-9-]{1,31}$), e.g. "starter-hub".
	AppID string `json:"app_id"`
	// AppName is the human-facing product title, e.g. "StarterHub".
	AppName string `json:"app_name"`
	// Tagline is a short subtitle shown on the login screen, about dialog, and home header.
	Tagline string `json:"tagline,omitempty"`
	// Version is the build version string (defaults to "dev").
	Version string `json:"version,omitempty"`

	// EnvPrefix overrides the environment variable prefix (defaults to upper-snake AppID, e.g. "STARTER_HUB").
	// Reads <PREFIX>_ADDR, <PREFIX>_DATA_DIR, <PREFIX>_PROFILE, <PREFIX>_ALLOW_EXEC,
	// <PREFIX>_ALLOWED_HOSTS, and <PREFIX>_TRUSTED_PROXIES.
	EnvPrefix string `json:"env_prefix,omitempty"`

	// DefaultAddr is the listen address when <PREFIX>_ADDR is unset (defaults to "127.0.0.1:9527").
	DefaultAddr string `json:"default_addr,omitempty"`
	// DefaultDataDir overrides the default "~/.<AppID>" directory when <PREFIX>_DATA_DIR is unset.
	DefaultDataDir string `json:"default_data_dir,omitempty"`

	// Visual customisation exposed via GET /api/brand to the frontend shell.
	PrimaryColor string `json:"primary_color,omitempty"` // e.g. "#3b6cf6" or "#0d9488"
	DefaultTheme string `json:"default_theme,omitempty"` // "system" | "light" | "dark"
	LogoSVG      string `json:"logo_svg,omitempty"`

	// WebFS provides the custom frontend bundle for this distribution. When nil, the kernel falls
	// back to its embedded Blank Host UI so pure-Go or distro.json builds work out of the box.
	WebFS fs.FS `json:"-"`
}

// ResolvedBrand holds validated, concrete runtime paths and identifiers derived from BrandConfig.
type ResolvedBrand struct {
	AppID          string   `json:"app_id"`
	AppName        string   `json:"app_name"`
	Tagline        string   `json:"tagline,omitempty"`
	Version        string   `json:"version"`
	EnvPrefix      string   `json:"env_prefix"`
	ListenAddr     string   `json:"listen_addr"`
	DataDir        string   `json:"-"`
	DBPath         string   `json:"-"`
	KeyPath        string   `json:"-"`
	LockFileName   string   `json:"-"`
	SessionCookie  string   `json:"session_cookie"`
	StoragePrefix  string   `json:"storage_prefix"`
	ServicePrefix  string   `json:"service_prefix"`
	SyncPrefix     string   `json:"sync_prefix"`
	URLScheme      string   `json:"url_scheme"`
	Profile        string   `json:"profile"`
	AllowExec      bool     `json:"allow_exec"`
	AllowedHosts   []string `json:"-"`
	TrustedProxies string   `json:"-"`
	PrimaryColor   string   `json:"primary_color,omitempty"`
	DefaultTheme   string   `json:"default_theme"`
	LogoSVG        string   `json:"logo_svg,omitempty"`
	WebFS          fs.FS    `json:"-"`
}

// Resolve validates cfg, reads environment overrides under the derived EnvPrefix, and computes
// all isolated filesystem, cookie, storage, and sync identifiers.
func (cfg BrandConfig) Resolve() (*ResolvedBrand, error) {
	return cfg.ResolveWithEnv(os.Getenv, os.UserHomeDir)
}

// ResolveWithEnv is the testable core of Resolve.
func (cfg BrandConfig) ResolveWithEnv(getenv func(string) string, homeDir func() (string, error)) (*ResolvedBrand, error) {
	id := strings.TrimSpace(cfg.AppID)
	if !appIDRe.MatchString(id) {
		return nil, fmt.Errorf("workbench: invalid app_id %q (must match ^[a-z][a-z0-9-]{1,31}$)", cfg.AppID)
	}
	name := strings.TrimSpace(cfg.AppName)
	if name == "" {
		name = id
	}
	ver := strings.TrimSpace(cfg.Version)
	if ver == "" {
		ver = "dev"
	}

	prefix := strings.TrimSpace(cfg.EnvPrefix)
	if prefix == "" {
		prefix = strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
	}
	prefix = strings.TrimSuffix(prefix, "_")

	env := func(suffix string) string {
		return strings.TrimSpace(getenv(prefix + "_" + suffix))
	}

	addr := env("ADDR")
	if addr == "" {
		addr = strings.TrimSpace(cfg.DefaultAddr)
	}
	if addr == "" {
		addr = "127.0.0.1:9527"
	}

	dataDir := env("DATA_DIR")
	if dataDir == "" {
		dataDir = strings.TrimSpace(cfg.DefaultDataDir)
	}
	if dataDir == "" {
		home, err := homeDir()
		if err != nil {
			return nil, fmt.Errorf("workbench: resolve home dir: %w", err)
		}
		dataDir = filepath.Join(home, "."+id)
	} else if strings.HasPrefix(dataDir, "~/") {
		home, err := homeDir()
		if err != nil {
			return nil, fmt.Errorf("workbench: expand ~ in data dir: %w", err)
		}
		dataDir = filepath.Join(home, dataDir[2:])
	}

	profile := ProfileDesktop
	if strings.EqualFold(env("PROFILE"), ProfileServer) {
		profile = ProfileServer
	}

	allowExec := parseEnvBool(env("ALLOW_EXEC"))

	theme := strings.ToLower(strings.TrimSpace(cfg.DefaultTheme))
	if theme != "light" && theme != "dark" && theme != "system" {
		theme = "system"
	}

	snakeID := strings.ReplaceAll(id, "-", "_")
	trusted := env("TRUSTED_PROXIES")
	if trusted == "" && profile == ProfileServer {
		trusted = "127.0.0.1,::1"
	}

	return &ResolvedBrand{
		AppID:          id,
		AppName:        name,
		Tagline:        strings.TrimSpace(cfg.Tagline),
		Version:        ver,
		EnvPrefix:      prefix,
		ListenAddr:     addr,
		DataDir:        dataDir,
		DBPath:         filepath.Join(dataDir, id+".db"),
		KeyPath:        filepath.Join(dataDir, "master.key"),
		LockFileName:   id + ".lock",
		SessionCookie:  snakeID + "_session",
		StoragePrefix:  id + ":",
		ServicePrefix:  id + "-connector-",
		SyncPrefix:     id + "/",
		URLScheme:      id,
		Profile:        profile,
		AllowExec:      allowExec,
		AllowedHosts:   splitCSV(env("ALLOWED_HOSTS")),
		TrustedProxies: trusted,
		PrimaryColor:   strings.TrimSpace(cfg.PrimaryColor),
		DefaultTheme:   theme,
		LogoSVG:        cfg.LogoSVG,
		WebFS:          cfg.WebFS,
	}, nil
}

// IsServer reports whether the runtime profile is "server".
func (b *ResolvedBrand) IsServer() bool {
	return b != nil && b.Profile == ProfileServer
}

// RequireAuth reports whether authentication is mandatory (server profile or non-loopback address).
func (b *ResolvedBrand) RequireAuth() bool {
	if b == nil {
		return true
	}
	return b.IsServer() || !IsLoopbackListen(b.ListenAddr)
}

// IsLoopbackListen reports whether addr binds strictly to a loopback interface.
func IsLoopbackListen(addr string) bool {
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseEnvBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func splitCSV(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ErrInvalidDistro indicates a malformed distro.json file.
var ErrInvalidDistro = errors.New("workbench: invalid distro manifest")
