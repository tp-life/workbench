package store

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/google/uuid"
)

// SyncSettingsKey is the app_settings key holding the sealed sync configuration.
const SyncSettingsKey = "sync"

// SyncSettings holds the R2/S3 sync & backup configuration. It is local to the device (sealed in
// app_settings, never synced). Modules is keyed by sync module ID (an adapter's Module()); a
// missing key means "not selected". Its JSON is byte-compatible with flagship Dashbord's typed
// struct, whose field tags are the module IDs.
type SyncSettings struct {
	Enabled         bool              `json:"enabled"`
	DeviceID        string            `json:"device_id"`
	DeviceName      string            `json:"device_name"`
	Provider        string            `json:"provider"` // r2 | s3 | cos | oss | minio | custom
	Endpoint        string            `json:"endpoint"`
	Region          string            `json:"region"`
	Bucket          string            `json:"bucket"`
	Prefix          string            `json:"prefix"`
	AccessKey       string            `json:"access_key"`
	SecretKey       string            `json:"secret_key,omitempty"`
	HasSecret       bool              `json:"has_secret"`
	PathStyle       bool              `json:"path_style"`
	Passphrase      string            `json:"passphrase,omitempty"`
	HasPassphrase   bool              `json:"has_passphrase"`
	KeyEpoch        int               `json:"key_epoch"`
	IntervalMinutes int               `json:"interval_minutes"`
	Modules         map[string]bool   `json:"modules"`
	SyncCredentials bool              `json:"sync_credentials"`
	ApplyModes      map[string]string `json:"apply_modes,omitempty"` // module -> "preview" | "auto" (PendingPreviewer adapters)

	// Remote space control & GC limits (defaults stay well inside the R2 10 GB free tier).
	QuotaMB            int  `json:"quota_mb"`
	LogRetentionDays   int  `json:"log_retention_days"`
	SnapshotDailyKeep  int  `json:"snapshot_daily_keep"`
	SnapshotWeeklyKeep int  `json:"snapshot_weekly_keep"`
	MaxDeviceBackups   int  `json:"max_device_backups"`
	AutoBackupEnabled  bool `json:"auto_backup_enabled"`
}

// ModuleEnabled reports whether the user selected sync module id.
func (c SyncSettings) ModuleEnabled(id string) bool { return c.Modules[id] }

// ApplyMode returns the apply mode for a previewing module ("preview" unless set to "auto").
func (c SyncSettings) ApplyMode(module string) string {
	if c.ApplyModes[module] == "auto" {
		return "auto"
	}
	return "preview"
}

// Clone returns a deep copy (maps included).
func (c SyncSettings) Clone() SyncSettings {
	out := c
	if c.Modules != nil {
		out.Modules = make(map[string]bool, len(c.Modules))
		for k, v := range c.Modules {
			out.Modules[k] = v
		}
	}
	if c.ApplyModes != nil {
		out.ApplyModes = make(map[string]string, len(c.ApplyModes))
		for k, v := range c.ApplyModes {
			out.ApplyModes[k] = v
		}
	}
	return out
}

// DefaultSyncSettings returns safe defaults (Cloudflare R2 preset, 512 MB quota cap, no module selected).
func DefaultSyncSettings() SyncSettings {
	host, _ := os.Hostname()
	if strings.TrimSpace(host) == "" {
		host = "Workbench"
	}
	return SyncSettings{
		DeviceName:         host,
		Provider:           "r2",
		Region:             "auto",
		Prefix:             "workbench-sync",
		PathStyle:          true,
		IntervalMinutes:    5,
		Modules:            map[string]bool{},
		QuotaMB:            512,
		LogRetentionDays:   14,
		SnapshotDailyKeep:  7,
		SnapshotWeeklyKeep: 4,
		MaxDeviceBackups:   5,
		AutoBackupEnabled:  true,
	}
}

// Normalized clamps every field into range, filling blanks from d (the host's defaults).
func (c SyncSettings) Normalized(d SyncSettings) SyncSettings {
	c = c.Clone()
	c.Provider = strings.TrimSpace(strings.ToLower(c.Provider))
	switch c.Provider {
	case "r2", "s3", "cos", "oss", "minio", "custom":
	default:
		c.Provider = d.Provider
	}
	c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	c.Region = strings.TrimSpace(c.Region)
	if c.Region == "" {
		if c.Provider == "r2" {
			c.Region = "auto"
		} else {
			c.Region = "us-east-1"
		}
	}
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.Prefix = strings.Trim(strings.TrimSpace(c.Prefix), "/")
	if c.Prefix == "" {
		c.Prefix = strings.Trim(d.Prefix, "/")
	}
	c.AccessKey = strings.TrimSpace(c.AccessKey)
	c.DeviceName = strings.TrimSpace(c.DeviceName)
	if c.DeviceName == "" {
		c.DeviceName = d.DeviceName
	}
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 1440 {
		c.IntervalMinutes = d.IntervalMinutes
	}
	if c.Modules == nil {
		c.Modules = map[string]bool{}
		for k, v := range d.Modules {
			c.Modules[k] = v
		}
	}
	for k, v := range c.ApplyModes {
		if v != "auto" {
			c.ApplyModes[k] = "preview"
		}
	}
	if c.QuotaMB < 128 {
		c.QuotaMB = 128
	}
	if c.QuotaMB > 8192 {
		c.QuotaMB = 8192
	}
	if c.LogRetentionDays < 1 || c.LogRetentionDays > 365 {
		c.LogRetentionDays = d.LogRetentionDays
	}
	if c.SnapshotDailyKeep < 1 || c.SnapshotDailyKeep > 90 {
		c.SnapshotDailyKeep = d.SnapshotDailyKeep
	}
	if c.SnapshotWeeklyKeep < 0 || c.SnapshotWeeklyKeep > 52 {
		c.SnapshotWeeklyKeep = d.SnapshotWeeklyKeep
	}
	if c.MaxDeviceBackups < 1 || c.MaxDeviceBackups > 30 {
		c.MaxDeviceBackups = d.MaxDeviceBackups
	}
	c.HasSecret = c.SecretKey != ""
	c.HasPassphrase = c.Passphrase != ""
	return c
}

// Redacted returns a copy safe to send to the web UI (no secret key or passphrase plaintext).
func (c SyncSettings) Redacted() SyncSettings {
	c = c.Clone()
	c.HasSecret = c.SecretKey != ""
	c.HasPassphrase = c.Passphrase != ""
	c.SecretKey = ""
	c.Passphrase = ""
	return c
}

// SetSyncDefaults overrides the defaults used for a device without saved sync settings and for
// blank fields (the app injects its brand prefix and default-selected modules).
func (s *Store) SetSyncDefaults(fn func() SyncSettings) { s.syncDefaults = fn }

func (s *Store) defaultSyncSettings() SyncSettings {
	if s.syncDefaults != nil {
		return s.syncDefaults()
	}
	return DefaultSyncSettings()
}

// GetSyncSettings returns the sealed sync configuration, initializing a stable device_id once.
func (s *Store) GetSyncSettings() (SyncSettings, error) {
	def := s.defaultSyncSettings()
	out := def.Clone()
	raw, found, err := s.GetSealedSetting(SyncSettingsKey)
	if err != nil {
		return def, err
	}
	if found && raw != "" {
		out.Modules = nil // a saved config's module set replaces the defaults instead of merging
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return def, err
		}
	}
	if strings.TrimSpace(out.DeviceID) == "" {
		out.DeviceID = uuid.NewString()
		out = out.Normalized(def)
		return out, s.saveSyncSettings(out)
	}
	return out.Normalized(def), nil
}

// SaveSyncSettings persists sync settings while preserving SecretKey, Passphrase, DeviceID and
// KeyEpoch when the caller leaves them blank (the UI only ever sees redacted settings).
func (s *Store) SaveSyncSettings(in SyncSettings) (SyncSettings, error) {
	cur, err := s.GetSyncSettings()
	if err != nil {
		return SyncSettings{}, err
	}
	if in.DeviceID == "" {
		in.DeviceID = cur.DeviceID
	}
	if in.SecretKey == "" {
		in.SecretKey = cur.SecretKey
	}
	if in.Passphrase == "" {
		in.Passphrase = cur.Passphrase
	}
	if in.KeyEpoch == 0 {
		in.KeyEpoch = cur.KeyEpoch
	}
	in = in.Normalized(s.defaultSyncSettings())
	if err := s.saveSyncSettings(in); err != nil {
		return SyncSettings{}, err
	}
	return in, nil
}

func (s *Store) saveSyncSettings(c SyncSettings) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.SyncPutSealedSetting(SyncSettingsKey, string(raw))
}
