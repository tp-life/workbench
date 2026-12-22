// Package pomodoro is a companion module in StarterHub demonstrating:
//  1. Zero-DDL persistence via Kernel Tier 2 structured sync collections (`module_records`)
//  2. Schema-driven module settings (`SettingsSchema`) rendered automatically in Unified Settings
//  3. Consuming `bookmarks.quick_save.v1` and contributing an action into `bookmarks.item.actions`
package pomodoro

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

type Module struct {
	st *store.Store
}

func New(st *store.Store) *Module {
	return &Module{st: st}
}

func (m *Module) ID() string          { return "pomodoro" }
func (m *Module) Mount(_ chi.Router)  {}
func (m *Module) Close() error        { return nil }

func (m *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{
			ID:          "pomodoro",
			Title:       "专注电台与番茄钟",
			Description: "联动宿主三轨播放器（主音轨 + 白噪音自动闪避 + 结束提示音）与灵感快速沉淀",
			FeatureID:   "pomodoro",
			Priority:    30,
			DefaultSpan: 6,
		},
	}
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "pomodoro",
		Title:           "专注电台",
		Description:     "驱动宿主三轨播放器并可将专注复盘一键写入灵感书签模块",
		Version:         "0.1.0",
		Kind:            module.KindBuiltin,
		Icon:            "timer",
		Group:           "core",
		Enabled:         true,
		MobileReady:     true,
		HomeBlocks:      m.HomeBlocks(),
		SettingsSchema: []module.SettingField{
			{
				Key:         "focus_minutes",
				Type:        "number",
				Label:       "单次专注时长（分钟）",
				Description: "新建专注番茄钟的默认倒计时分钟数",
				Default:     25,
			},
			{
				Key:         "auto_duck_ambient",
				Type:        "boolean",
				Label:       "主音轨播放时自动压低白噪音（Auto-Ducking）",
				Description: "开启后播放播客/专注引导音时，雨声/海浪环境音自动平滑降至 28%",
				Default:     true,
			},
		},
		Consumes: []module.ConsumedCapability{
			{ID: "bookmarks.quick_save.v1", Optional: true},
		},
		SlotItems: []module.SlotContribution{
			{
				Target: "bookmarks.item.actions",
				ID:     "pomodoro.focus_on_bookmark",
				Label:  "专注研读",
				Icon:   "timer",
			},
		},
	}
}

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	records, _, _ := m.st.QueryModuleRecords(store.ModuleRecordQuery{ModuleID: "pomodoro", Collection: "sessions", Limit: 200})
	totalSessions := len(records)
	var totalMinutes float64
	for _, r := range records {
		totalMinutes += r.IdxNum1
	}
	return module.Summary{
		ModuleID: "pomodoro",
		Title:    "专注电台",
		Kind:     module.KindBuiltin,
		State:    module.ToneOK,
		Headline: "三轨混音底座与 HLC 同步集合就绪",
		Metrics: []module.Metric{
			{Key: "sessions", Label: "累计专注", Value: strconv.Itoa(totalSessions), Unit: "次", Tone: module.ToneOK},
			{Key: "minutes", Label: "累计时长", Value: fmt.Sprintf("%.0f", totalMinutes), Unit: "分钟"},
			{Key: "tracks", Label: "混音通道", Value: "3", Unit: "轨"},
			{Key: "sync", Label: "存储层级", Value: "Tier 2", Tone: module.ToneInfo},
		},
		Alerts:    []module.Alert{},
		UpdatedAt: time.Now().UTC(),
	}, nil
}
