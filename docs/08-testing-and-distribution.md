# 08. 测试、打包与生产发行版实践

本篇涵盖质量保障工具链（模块合规测试、双设备同步测试、拓扑与前后端一致性校验）、前后端依赖与单二进制发布流程，并结合一套已成功上线 v1 的多模块生产级发行版（脱敏拆解）总结落地架构与高频避坑清单。

---

## 1. 测试与合规验证套件

### 1.1 单模块合规测试：`moduletest.VerifyModule` & `moduletest.NewHost`

每个独立 Go 模块都应在 `*_test.go` 中接入 `moduletest.VerifyModule`（[moduletest/verify.go](../moduletest/verify.go)），一次调用即可验证 4 类框架铁律：
1. Manifest v2 合法性（模块 ID、能力 ID 正则、首页块 ID 唯一性与 `DefaultSpan ∈ {0,3,4,6,8,12}`）；
2. SQLite 迁移幂等性、`<module_id>_*` 命名空间守卫、以及 `ErrModuleSchemaTooNew` 降级保护；
3. `Lifecycle.Start()` / `Stop()` 反复启停不 panic、不死锁；
4. 关闭模块开关后，`SampleGETRoute` 返回 `409 module_disabled`，且其声明的所有 Broker 能力返回 `ErrCapabilityUnavailable`。

```go
func TestModuleCompliance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, _ *wbstore.Store, _ *events.Bus, _ *broker.Broker) module.Module {
			return New()
		},
		ExpectedModuleID:     "memo",
		SampleGETRoute:       "/api/memo/items",
		ExpectedCapabilities: []string{"memo.create.v1"},
	})
}
```

对于实现了 `host.Registrar` 的模块，可用 `moduletest.NewHost(t, "memo")` 在**无其他任何业务模块存在**的纯净内核环境中测试其优雅降级行为（所有消费的上游能力均不可用时不得报错崩溃）：

```go
func TestDegradesWithoutPeers(t *testing.T) {
	app, _ := moduletest.NewHost(t, "memo")
	m := New()
	if err := app.Register(m); err != nil {
		t.Fatal(err)
	}
	// 验证在无其他模块、无 AI 配置时接口仍能正常响应
}
```

### 1.2 双设备同步合规测试：`synctest.VerifyAdapter`

所有接入多端同步的模块必须运行双设备同步验证（[synctest/verify.go](../synctest/verify.go)），重点守护 **0 字节防回环** 与 **哈希确定性**：

```go
func TestSyncAdapterCompliance(t *testing.T) {
	synctest.VerifyAdapter(t, synctest.Harness{
		DeviceA:       adapterA,
		DeviceB:       adapterB,
		DeviceBOutbox: outboxInspectorB, // 断言 ApplyRemote / RestoreSnapshot 后 outbox 待推送数为 0
		SeedDeviceA:   func(t *testing.T) (string, string) { /* 创建实体并返回 (entityType, entityID) */ },
		MutateDeviceA: func(t *testing.T) { /* 更新实体 */ },
		DeleteDeviceA: func(t *testing.T) { /* 删除实体 */ },
	})
}
```

### 1.3 宿主装配级契约测试（来自生产发行版最佳实践）

除了单模块测试，建议在 `cmd/<your-app>/` 下补充以下 3 类装配回归测试：

1. **跨模块拓扑校验（`app.ValidateTopology()`）**：
   ```go
   func TestAppTopology(t *testing.T) {
       app := buildTestApp(t)
       if issues := app.ValidateTopology(); len(issues) > 0 {
           t.Fatalf("topology issues:\n%s", strings.Join(issues, "\n"))
       }
   }
   ```
2. **前后端首页块一致性校验**：解析前端注册的首页块清单（ID、排序、`requiresFeature`）与后端 `app.HomeCatalog(systemBlocks)` 比对，彻底杜绝「前端新增了块但后端漏登记导致拖拽保存丢失」。
3. **同步目录快照 / 迁移一致性测试**：为 `app.SyncModules()` 生成 Golden Snapshot 测试（防止无意间改变同步模块顺序或漏配刷新事件）；若发行版是从历史单库迁移而来，增加 Schema Parity 测试逐表比对模块 v1 迁移与旧库表结构（列、索引、外键，主库与 `cache.db` 分别比对）。

---

## 2. 依赖联调、打包与单二进制构建

### 2.1 `@workbench/*` 前端包的两种消费方式

| 场景 | 配置方式 | 说明 |
| --- | --- | --- |
| **稳定发布 / 独立仓库（推荐）** | `package.json` 引用 GitHub Release `.tgz` | 锁定精确版本（如 `v0.5.1`），CI 无需拉取 `workbench` 源码 |
| **内核与应用同机联调** | `pnpm` `overrides` / `file:../workbench/packages/*` + `make build-packages` | 修改 `workbench/packages/` 后执行 `WORKBENCH_NODE_ROOT=../your-app/web make build-packages` 立即生效 |

### 2.2 前端代码分割与体积预算控制

内核 Blank Host SPA 的 gzip 体积预算为 **260 KiB**（由 `scripts/check-kernel-boundary.mjs` 自动守卫）。业务发行版应同样遵循以下拆包原则保持首屏秒开：
- 每个模块的 `WorkbenchModuleMeta` 独立成小文件，`Page` 一律走 `lazyPage: () => import(...)`；
- 设置中心面板只从 `@workbench/shell/settings` 在懒加载块内导入；
- 阅读伴读面板只从 `@workbench/shell/reading` 在懒加载块内导入；
- Markdown 渲染只从 `@workbench/ui/markdown` 在懒加载块内导入；
- 切勿在主入口直接 `import()` 整个 `@workbench/shell`（否则会打散其内部 `PluginsPanelLazy` / `SettingsCenterLazy` 等独立 chunk）。

### 2.3 单二进制嵌入构建（`embed.FS`）

将前端构建产物 `web/dist` 通过 Go `embed` 打包进单个无 CGO 可执行文件：

```go
// webui/embed.go
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var raw embed.FS

func FS() fs.FS {
	sub, _ := fs.Sub(raw, "dist")
	return sub
}
```

在 `BrandConfig{ WebFS: webui.FS() }` 传入后，`CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=v1.0.0" -o bin/my-workbench ./cmd/my-workbench` 即可产出跨平台单二进制文件。

---

## 3. 脱敏版生产级多模块发行版架构拆解

基于已使用 Workbench v0.5.2 成功交付 v1 的多模块生产发行版（包含近 20 个独立业务域，覆盖知识管理、日程规划、项目管理、内容订阅与收藏、行情追踪、本地服务与部署、代码实验与工具集等），以下提炼出经实战验证的 **大型发行版标准架构模式**：

### 3.1 仓库与分层拓扑

```text
flagship-app/
├── cmd/flagship/
│   ├── main.go                 # 极薄入口：解析参数、读取配置、运行宿主
│   ├── host.go                 # Mode C 装配：Store(含 cache.db)、Brand、AI(+anthropic)、App.Register(全部模块)
│   ├── home.go                 # 宿主系统级首页块（与各模块 HomeBlocks() 经 HomeCatalog 合并）
│   └── *_test.go               # 拓扑测试、前后端首页块 parity 测试、同步目录 golden 测试、迁移一致性测试
├── modules/
│   ├── <domain-a>/             # 每个业务域高度内聚：Go 实现 + contract/ 叶包 + web/src/ 前端页面与 setup.ts
│   ├── <domain-b>/
│   └── ...
└── web/src/
    ├── shell/
    │   ├── hostConfig.ts       # 最先 import：configureShellHost / Components / MediaDocks / PluginHost
    │   ├── shellModules.tsx    # 侧栏元数据与分组（只引各模块 meta，不引 Page）
    │   ├── settingsConfig.tsx  # 组装内置设置面板 + 发行版专属面板
    │   └── globalSearch.ts     # 全局 ⌘K 兜底搜索源
    ├── workbench/
    │   ├── homeRegistry.tsx    # 注册首页块（与后端 HomeCatalog 严格对齐）
    │   └── homeConfig.tsx      # 置顶引导块 leadBlock
    └── App.tsx                 # 声明 PAGES(lazyPage) + SETUPS(setup) + Overlays，调用 createWorkbenchHost
```

### 3.2 关键架构决策拆解

1. **后端按领域完全解耦**：
   - 20 个模块之间**零跨模块 Go 实现 import**；跨模块交互全部下沉到各模块 `contract/` 叶包的 `broker.Capability`（一对一）与 `broker.ExtensionPoint`（一对多，如日程聚合项目里程碑）。
   - 子模块依附父功能时：需连同路由与能力一起关闭的用 `module.FeatureBinder`；仅需暂停后台轮询而保持共享 API 可用的用 `module.FeatureFollower`。
   - 需要高吞吐缓存的模块（内容抓取快照、AI 摘要缓存、本地索引）统一把缓存表写在 `Migration.CacheUpSQL`，宿主通过 `store.WithCacheDB(cacheDB)` 自动将其分流至独立 `cache.db`，保持主库小巧、备份与同步干净。
2. **前端极轻主包 + 按需保活**：
   - `App.tsx` 只把每个模块的极小 `setup.ts` 同步导入（用于注册插槽与前端 UI 能力），而重量级 `Page` 全部通过 `lazyPage` 拆分独立 chunk，首次点击才加载，切走后保活不丢滚动位置和草稿态。
   - 无独立主页面的功能模块依然注册 `{ id, title, setup }`，以便其 Slot 贡献与模块开关联动。
   - 需要全局常驻监听提醒/抽屉的轻量组件（如日程提醒、全局快捷收藏浮层）作为懒加载 `overlays` 挂在 `createWorkbenchHost`，不等待用户打开对应主页面即可响应该模块的深链 `openLink`。
3. **AI 能力统一收口**：
   - 后端统一装配 `app.AI()` + `aianthropic.Register(svc)`，并接入宿主代理解析器 `WithProxyResolver`。
   - 业务模块统一从 `h.AI()` 取用，未配置返回 `412`；阅读类模块直接复用 `@workbench/shell/reading` 的 `AICompanionPanel` + `@workbench/ui` 的 `useSelectionToolbar`，模块设置页统一放 `<AIStatusCard />` 引导到全局 `#settings/ai`。

---

## 4. 高频避坑清单（踩坑速查）

| 症状 | 根本原因 | 正确做法 |
| --- | --- | --- |
| 首页组件编辑时能拖动，保存/刷新后弹回原位 | 仅在前端注册了首页块，后端 `HomeBlocks()` / `HomeCatalog` 未登记相同 ID，被 `/api/workspace/layout` 的 `Merge` 静默丢弃 | 前后端同时登记完全一致的 `ID`、`Priority` 与 `FeatureID`，并加 parity 测试 |
| 两台设备开启同步后反复不停上传 | 同步回放路径（`ApplyRemote` / `SyncUpsert*`）误调了 `RecordSyncChange`，或导出 JSON 含易变运行态字段 | 回放路径严禁写 outbox；时间戳截断到秒；跑 `synctest.VerifyAdapter` 验收 0 字节二次同步 |
| `App.Register` 报 `ErrNamespaceViolation` | 模块迁移 SQL 中创建了不以 `<module_id>_` 开头（且不等于 `<module_id>`）的表 | 新表名一律加 `<module_id>_` 前缀；历史迁移表才填 `LegacyTables` |
| `App.Register` 之后再调 `app.Register` 不生效或行为异常 | 提前调用了 `app.Sync()`、`app.Blobs()` 或 `app.BuildHandler()` 触发了注册表冻结 | 所有 `app.Register(...)` 全部完成后，再调用 `Sync()` / `Blobs()` / `BuildHandler()` / `Run()` |
| 前端 `localStorage` 键名或事件串台 | 使用 `createWorkbenchHost` 时未在入口最顶部调用 `configureShellHost({ keyPrefix })` | 将所有 `configure*` 收拢在独立 `hostConfig.ts` 并在 `main.tsx` 第一行 import |
| 页面进入死循环重渲染 | 在 `useRegisterShellCommands` 或组件里每次渲染都传入新数组/新匿名回调 | 用 `useMemo` / `useCallback` 稳定命令数组与回调引用 |
| 单个模块后台协程 panic 导致整个单二进制崩溃 | 直接写 `go func() { ... }()` 启动后台任务 | 始终使用 `h.Go("worker-name", func() { ... })` 或 `module.Go(...)` |
| 关闭某模块后，笔记/文档里的内嵌块数据被清掉 | 容器在反序列化时丢弃了不认识的 `dataAttr` 元素 | Block Slot 容器必须字节级原样保留未激活块的 HTML 与原始属性，仅渲染 `fallbackText` |
| `server` 模式下某些接口报 `403` 而用户去开关里找按钮 | 混淆了「宿主能力缺失（403 `capability_unavailable`）」与「用户模块开关（409 `module_disabled`）」 | 403 场景使用 `<CapabilityUnavailable />`（不提供启用按钮），409 场景使用 `<ModuleDisabled />` |
