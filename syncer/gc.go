package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// ComputeUsage scans the bucket under prefix and aggregates byte usage by sync module and backup device.
func ComputeUsage(ctx context.Context, be Backend, quotaMB int) (UsageReport, error) {
	objs, err := be.List(ctx, "")
	if err != nil {
		return UsageReport{}, err
	}
	return summarizeObjects(objs, quotaMB), nil
}

func summarizeObjects(objs []ObjectInfo, quotaMB int) UsageReport {
	if quotaMB <= 0 {
		quotaMB = 512
	}
	quotaBytes := int64(quotaMB) * 1024 * 1024
	rep := UsageReport{
		QuotaBytes:  quotaBytes,
		ObjectCount: len(objs),
		ByModule:    map[string]int64{},
		ByBackup:    map[string]int64{},
		UpdatedAt:   time.Now().UTC(),
	}
	for _, o := range objs {
		rep.TotalBytes += o.Size
		parts := strings.Split(o.Key, "/")
		switch {
		case len(parts) >= 2 && parts[0] == "sync":
			rep.ByModule[parts[1]] += o.Size
		case len(parts) >= 3 && parts[0] == "blobs":
			// Optional file content channels (e.g. blobs/collect/<sha256>) count toward their module.
			rep.ByModule[parts[1]] += o.Size
		case len(parts) >= 2 && parts[0] == "backups":
			rep.ByBackup[parts[1]] += o.Size
		}
	}
	if quotaBytes > 0 {
		rep.Percent = float64(rep.TotalBytes) * 100.0 / float64(quotaBytes)
	}
	rep.Warning = rep.Percent >= 80.0
	rep.QuotaBlocked = rep.TotalBytes >= quotaBytes
	return rep
}

// parseLogKey parses "sync/<module>/logs/<device_id>/<08d>.enc".
func parseLogKey(key string) (module, deviceID string, seq int64, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 5 || parts[0] != "sync" || parts[2] != "logs" || !strings.HasSuffix(parts[4], ".enc") {
		return "", "", 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(parts[4], ".enc"), 10, 64)
	if err != nil {
		return "", "", 0, false
	}
	return parts[1], parts[3], n, true
}

// parseSnapshotKey parses "sync/<module>/snapshots/<YYYYMMDDTHHMMSSZ>_<device>.enc".
func parseSnapshotKey(key string) (module, deviceID string, ts time.Time, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != "sync" || parts[2] != "snapshots" || !strings.HasSuffix(parts[3], ".enc") {
		return "", "", time.Time{}, false
	}
	base := strings.TrimSuffix(parts[3], ".enc")
	tsPart, dev, found := strings.Cut(base, "_")
	if !found {
		return "", "", time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", tsPart)
	if err != nil {
		return "", "", time.Time{}, false
	}
	return parts[1], dev, t.UTC(), true
}

// parseBackupKey parses "backups/<device_id>/<YYYYMMDDTHHMMSSZ>_full.enc".
func parseBackupKey(key string) (deviceID string, ts time.Time, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 3 || parts[0] != "backups" || !strings.HasSuffix(parts[2], "_full.enc") {
		return "", time.Time{}, false
	}
	tsPart := strings.TrimSuffix(parts[2], "_full.enc")
	t, err := time.Parse("20060102T150405Z", tsPart)
	if err != nil {
		return "", time.Time{}, false
	}
	return parts[1], t.UTC(), true
}

// selectGFSSnapshots returns the set of snapshot keys to KEEP under GFS retention:
// always keep the newest 1; keep 1 per UTC day for dailyKeep days; keep 1 per ISO week for weeklyKeep weeks.
// In aggressive mode, only keeps the newest 1 snapshot.
func selectGFSSnapshots(snaps []ObjectInfo, now time.Time, dailyKeep, weeklyKeep int, aggressive bool) map[string]bool {
	keep := map[string]bool{}
	if len(snaps) == 0 {
		return keep
	}
	// Sort newest first (by key/timestamp descending).
	sorted := append([]ObjectInfo(nil), snaps...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key > sorted[j].Key })

	// Always retain the latest snapshot as the safety floor.
	keep[sorted[0].Key] = true
	if aggressive {
		return keep
	}
	if dailyKeep < 1 {
		dailyKeep = 1
	}
	dailyCutoff := now.UTC().AddDate(0, 0, -dailyKeep)
	weeklyCutoff := now.UTC().AddDate(0, 0, -7*weeklyKeep)
	seenDay := map[string]bool{}
	seenWeek := map[string]bool{}

	for _, s := range sorted {
		_, _, ts, ok := parseSnapshotKey(s.Key)
		if !ok {
			ts = s.LastModified
		}
		if !ts.Before(dailyCutoff) {
			day := ts.UTC().Format("2006-01-02")
			if !seenDay[day] {
				seenDay[day] = true
				keep[s.Key] = true
			}
		} else if weeklyKeep > 0 && !ts.Before(weeklyCutoff) {
			y, w := ts.UTC().ISOWeek()
			wk := fmt.Sprintf("%04d-W%02d", y, w)
			if !seenWeek[wk] {
				seenWeek[wk] = true
				keep[s.Key] = true
			}
		}
	}
	return keep
}

// RunGC deletes covered old incremental logs, prunes module snapshots via GFS, and enforces per-device backup caps.
// When aggressive is true (triggered at >= 100% quota), it deletes all covered logs and keeps only the newest 1 snapshot
// per module and newest 1 backup per device.
func RunGC(ctx context.Context, be Backend, key []byte, cfg store.SyncSettings, now time.Time, aggressive bool) (GCReport, error) {
	objs, err := be.List(ctx, "")
	if err != nil {
		return GCReport{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	modSnaps := map[string][]ObjectInfo{}
	modLogs := map[string][]ObjectInfo{}
	devBackups := map[string][]ObjectInfo{}

	for _, o := range objs {
		if mod, _, _, ok := parseSnapshotKey(o.Key); ok {
			modSnaps[mod] = append(modSnaps[mod], o)
			continue
		}
		if mod, _, _, ok := parseLogKey(o.Key); ok {
			modLogs[mod] = append(modLogs[mod], o)
			continue
		}
		if dev, _, ok := parseBackupKey(o.Key); ok {
			devBackups[dev] = append(devBackups[dev], o)
			continue
		}
	}

	var rep GCReport
	remaining := map[string]ObjectInfo{}
	for _, o := range objs {
		remaining[o.Key] = o
	}

	// 1. Prune snapshots & covered logs per module.
	logCutoff := now.Add(-time.Duration(cfg.LogRetentionDays) * 24 * time.Hour)
	for mod, snaps := range modSnaps {
		keep := selectGFSSnapshots(snaps, now, cfg.SnapshotDailyKeep, cfg.SnapshotWeeklyKeep, aggressive)
		// Find latest snapshot to determine which log sequences are safely covered.
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].Key > snaps[j].Key })
		var covered map[string]int64
		if len(snaps) > 0 && len(key) > 0 {
			if raw, err := be.Get(ctx, snaps[0].Key); err == nil {
				if plain, err := Open(key, snaps[0].Key, raw); err == nil {
					var snap ModuleSnapshot
					if json.Unmarshal(plain, &snap) == nil {
						covered = snap.Cursors
					}
				}
			}
		}

		for _, s := range snaps {
			if keep[s.Key] {
				continue
			}
			if err := be.Delete(ctx, s.Key); err == nil {
				rep.DeletedSnapshots++
				rep.FreedBytes += s.Size
				delete(remaining, s.Key)
			}
		}

		// Delete logs already covered by the latest snapshot and past retention (or immediately when aggressive).
		if len(covered) > 0 {
			for _, lg := range modLogs[mod] {
				_, dev, seq, ok := parseLogKey(lg.Key)
				if !ok {
					continue
				}
				maxSeq, isCovered := covered[dev]
				if !isCovered || seq > maxSeq {
					continue
				}
				if !aggressive && !lg.LastModified.IsZero() && lg.LastModified.After(logCutoff) {
					continue
				}
				if err := be.Delete(ctx, lg.Key); err == nil {
					rep.DeletedLogs++
					rep.FreedBytes += lg.Size
					delete(remaining, lg.Key)
				}
			}
		}
	}

	// 2. Enforce max backups per device (always keep at least 1).
	maxBackups := cfg.MaxDeviceBackups
	if maxBackups < 1 {
		maxBackups = 1
	}
	if aggressive {
		maxBackups = 1
	}
	for _, bks := range devBackups {
		sort.Slice(bks, func(i, j int) bool { return bks[i].Key > bks[j].Key })
		if len(bks) <= maxBackups {
			continue
		}
		for _, old := range bks[maxBackups:] {
			if err := be.Delete(ctx, old.Key); err == nil {
				rep.DeletedBackups++
				rep.FreedBytes += old.Size
				delete(remaining, old.Key)
			}
		}
	}

	remList := make([]ObjectInfo, 0, len(remaining))
	for _, o := range remaining {
		remList = append(remList, o)
	}
	rep.Usage = summarizeObjects(remList, cfg.QuotaMB)
	return rep, nil
}
