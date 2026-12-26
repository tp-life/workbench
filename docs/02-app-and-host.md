# 02. 应用启动、模块自注册与宿主定制

Workbench 内核既支持 **10 行代码启动独立应用**，也支持 **将内核嵌入已有大型发行版**（复写 Store、Auth、Workspace、Shell 服务等）。本篇详解后端启动、白标隔离、模块自注册、安全门禁与前端双启动模式。

---

## 1. 三种后端消费模式

| 模式 | 适用场景 | 装配方式 |
| --- | --- | --- |
| **Mode A：独立 Go 应用（推荐默认）** | 全新个人/团队工作台应用（如 `examples/starter-app`） | `workbench.New(brand, opts...)` → `app.Register(mods...)` → `app.Run(ctx)` |
| **Mode B：零编译发行版** | 纯外部连接器/插件组合、无需编写 Go 代码 | 运行内核自带的 `cmd/workbench-host --distro distro.json`（加载 `DistroManifest` + 内置 Blank Host SPA） |
| **Mode C：嵌入既有旗舰宿主** | 已有历史库/自定义认证/复杂同步调度的大型发行版 | `workbench.New(brand, WithExistingStore(...), WithAuthProvider(...), WithWorkspace(...), ...)` |

---

## 2. `BrandConfig` 白标身份与运行隔离

`BrandConfig`（[brand.go](../brand.go)）保证同一台机器上运行多个不同 `AppID` 的 Workbench 应用时，端口、数据目录、文件锁、主密钥、会话 Cookie、浏览器 `localStorage` 与云端同步前缀**完全互不冲突**。

### 核心字段与自动派生规则

```go
app, err := workbench.New(workbench.BrandConfig{
	AppID:          "my-workbench",   // 必填，正则 ^[a-z][a-z0-9-]{1,31}$
	AppName:        "MyWorkbench",    // 人类可读名称
	Tagline:        "统一工作台",       // 登录页与关于弹窗副标题
	Version:        "1.0.0",
	EnvPrefix:      "MY_WORKBENCH",   // 默认由 AppID 转大蛇形（MY_WORKBENCH）
	DefaultAddr:    "127.0.0.1:9527",
	DefaultDataDir: "~/.my-workbench",
	PrimaryColor:   "#3b6cf6",        // 前端自动注入 --color-primary / --color-primary-soft
	DefaultTheme:   "system",         // "system" | "light" | "dark"
	LogoSVG:        "<svg>...</svg>", // 可选，经 GET /api/brand 下发
	WebFS:          embeddedDistFS,   // nil 时回退内置 Blank Host UI
})
```

调用 `BrandConfig.Resolve()` 后，内核按 `<EnvPrefix>_*` 自动读取环境变量并派生运行态配置：

| 环境变量 | 作用与默认值 |
| --- | --- |
| `<PREFIX>_ADDR` | 监听地址（默认 `DefaultAddr` 或 `127.0.0.1:9527`） |
| `<PREFIX>_DATA_DIR` | 数据目录（默认 `~/.<appID>`，包含 `<appID>.db`、`master.key`、`<appID>.lock`） |
| `<PREFIX>_PROFILE` | 运行形态：`desktop`（默认）或 `server` |
| `<PREFIX>_ALLOW_EXEC` | 是否允许高危/本机执行能力（`1`/`true`/`yes`/`on`） |
| `<PREFIX>_ALLOWED_HOSTS` | 逗号分隔的额外允许 `Host` 头白名单（防 DNS Rebinding） |
| `<PREFIX>_TRUSTED_PROXIES` | 信任的反向代理 IP/CIDR（`server` 模式下默认 `127.0.0.1,::1`） |

### 进程锁、主密钥与退出码

- **目录排他锁**：`workbench.New` 自动获取 `datadir.Lock`，同目录双开返回 `datadir.ErrLocked`（建议以 `datadir.ExitLocked` 退出）。
- **版本降级保护**：当磁盘数据库版本高于当前程序时返回 `store.ErrSchemaTooNew` 或 `store.ErrModuleSchemaTooNew`（建议以 `datadir.ExitSchemaTooNew` 退出）。
- **桌面壳集成**：
  - `workbench.WithParentPID(pid)`：监测父进程（如 Tauri 桌面外壳），父进程退出时优雅关闭后端。
  - `workbench.WithMasterKeyFD(fd)`：从继承的文件描述符读取 32 字节主密钥，而非落盘 `master.key`。

---

## 3. 后端 `workbench.Option` 常用选项速查

### 通用功能开关与配置

| Option | 说明 |
| --- | --- |
| `WithFeatures(catalog ...features.Feature)` | 声明本机可开关的功能目录（`GET/PUT /api/features`，仅存本机 `features_local`，不同步） |
| `WithCapRules(rules ...features.CapRule)` | 绑定 `/api` 路由与宿主能力门禁（缺失时返回 `403 capability_unavailable`）；模块也可实现 `CapRuleProvider` 自声明 |
| `WithTokenPrefix(prefix)` | 自定义 API 令牌前缀（默认 `wbt_`；修改后已有令牌失效） |
| `WithExtraHomeBlocks(blocks...)` | 注入声明式首页块（常用于 `distro.json`） |
| `WithProxyResolver(fn)` | 注入出站代理地址解析器（供 `host.Context.ProxyResolver()` 与 `ai.Service` 使用） |
| `WithActivitySetup(fn)` | 启动前定制活动中心（持久化策略、装饰器、`OnChange`） |
| `WithSyncModuleMeta(meta...)` / `WithSyncSetup(fn)` | 覆写同步模块元数据或在启动前定制 `*syncer.Engine` |
| `WithBeforeMigrate(fn)` | 模块迁移前钩子（例如升级前自动备份数据库） |
| `WithoutAI()` / `WithoutSync()` / `WithoutExtensions()` | 精简裁剪对应内核子系统 |

### Mode C 深度嵌入选项（旗舰宿主常用）

当你的发行版已有自己的 `store.Store`、认证系统、工作台首页或同步引擎时，可通过以下选项接管对应部件而不重写 HTTP 壳：

- **接管存储与迁移**：`WithExistingStore(st)`（内核不加目录锁、不读主密钥、不关闭 Store）、`WithHostSchema()`（跳过 `module.Migrator`）、`WithModuleData(svc)` / `WithoutKernelRecords()`。
- **接管核心服务**：`WithBus(bus)`、`WithBroker(b)`、`WithAIService(svc)`、`WithFeatureRegistry(reg)`、`WithCapabilities(caps)`、`WithActivityHub(h)` / `WithActivityStore(st)`、`WithTokenService(svc)`、`WithBlobChannelProvider(p)`、`WithDeviceInfoProvider(fn)`。
- **接管 HTTP、认证与首页**：`WithAuthProvider(p)`、`WithOriginPolicy(mw)`、`WithIdempotencyStore(st)`、`WithHealthExtender(fn)`、`WithWorkspace(factory)`、`WithoutKernelSettings()`、`WithHostLifecycle()`、`WithBrandOverrides(fn)`、`WithStartupLogger(fn)`。

---

## 4. 模块自注册流程（`App.Register` 与 `host.Registrar`）

`app.Register(m1, m2, ...)` 对每个模块按严格顺序执行以下自注册动作（见 [registry.go](../registry.go)）：

```mermaid
sequenceDiagram
    participant Main as main.go
    participant App as workbench.App
    participant Mod as module.Module
    participant Broker as broker.Broker

    Main->>App: app.Register(mod)
    alt 实现 module.Migrator (且未设 WithHostSchema)
        App->>App: store.MigrateModule(mod.ID(), mod.Migrations())
    end
    App->>App: 记录 FeatureOf(mod) (FeatureBinder 映射)
    alt 实现 host.Registrar
        App->>Mod: mod.Register(app.HostContext(mod.ID()))
        Mod->>Broker: 注册 Capability / Extension 贡献 / 订阅事件
    end
    App->>Mod: module.Describe(mod) 收集 Manifest v2
    App->>Broker: 自动登记 Slots / SlotItems / Consumes / ExtensionPoints
    alt 实现 syncer.Provider / MetaProvider / PrefProvider
        App->>App: 自动收集同步适配器、元数据、刷新事件与偏好项
    end
    App->>App: 追加至已注册模块列表
```

> **重要注册顺序禁忌**：`app.Register` 之间无先后顺序要求（能力、扩展点、事件均为晚绑定），但调用 `app.Sync()`、`app.Blobs()` 或 `app.BuildHandler()` 会冻结模块注册表。**务必在完成所有 `app.Register(...)` 后再调用它们或执行 `app.Run(ctx)`。**

### `host.Context` 提供的平台服务一览

每个实现 `host.Registrar` 的模块在 `Register(h host.Context)` 中可按需获取：

| 方法 | 返回值 | 用途与空值注意 |
| --- | --- | --- |
| `h.ModuleID()` | `string` | 本模块 ID（作为 Broker 调用方身份） |
| `h.Store()` | `*store.Store` | 内核 SQLite 存储（只读写自己的 `<module>_*` 表） |
| `h.Broker()` | `*broker.Broker` | 跨模块能力与扩展点总线 |
| `h.Bus()` | `*events.Bus` | 异步事件总线（同时向前端推送 SSE） |
| `h.AI()` | `*ai.Service` | 共享 AI 服务；**宿主启用 `WithoutAI()` 时返回 `nil`，务必判空** |
| `h.Features()` | `*features.Registry` | 本机功能开关；未配置目录时可能为 `nil` |
| `h.Capabilities()` | `*features.Capabilities` | 宿主环境能力探测（如 `exec`） |
| `h.Tokens()` | `*apitokens.Service` | 作用域 API 令牌服务 |
| `h.DataDir()` | `string` | 宿主数据根目录 |
| `h.ModuleEnabled(id)` | `bool` | 查询指定模块在本机是否开启（自动穿透 `FeatureBinder`） |
| `h.ProxyResolver()` | `func(context.Context) (string, error)` | 出站代理地址解析（永不为 `nil`，无代理返回 `""`） |
| `h.BlobChannel(ctx, modID)` | `(*syncer.SealedBlobStore, error)` | 打开同步桶上的加密文件通道（`""` 表示当前模块）；`BlobChannelHint` 可无网络预检原因 |
| `h.ObjectStore(cfg)` | `(*objstore.Client, error)` | 创建经宿主代理路由的 S3 兼容客户端 |
| `h.DeviceInfo()` | `(id, name string)` | 当前设备同步 ID 与名称 |
| `h.Go(name, fn)` | — | **必须用此方法启动模块后台协程**：内置 panic 恢复与结构化日志，避免单模块崩溃拖垮单二进制宿主 |

---

## 5. 模块可选接口与开关绑定（`FeatureBinder` vs `FeatureFollower`）

除了必选的 `module.Module`（`ID`、`Mount`、`Close`），Go 模块可按需组合以下契约接口（[module/module.go](../module/module.go)）：

| 接口 | 签名 | 职责 |
| --- | --- | --- |
| `module.Starter` | `Start()` | 启动常驻后台任务（必须幂等；`Close()` 时清理） |
| `module.Lifecycle` | `Start()`, `Stop()` | 支持随 Feature 开关动态启停的可暂停后台任务（必须可重复调用且不泄漏 goroutine） |
| `module.Migrator` | `Migrations() []Migration` | 声明模块独立 SQLite 迁移（含 `CacheUpSQL`） |
| `module.Describer` | `Manifest() Manifest` | 声明 Manifest v2（页面、首页块、能力、插槽、事件、设置 Schema） |
| `module.HomeContributor` | `HomeBlocks() []HomeBlockSpec` | 声明首页工作台块（若 `Manifest.HomeBlocks` 为空会自动填充） |
| `module.Summarizer` | `Summary(ctx) (Summary, error)` | 为首页汇总卡片提供指标（最多 4 项）与告警 |
| `module.WeeklyReporter` | `WeeklyStats(ctx, from, to) (WeeklySection, error)` | 向周报/回顾聚合贡献统计指标 |
| `module.UngatedMounter` | `MountUngated(r chi.Router)` | 挂载**不受 Feature 开关 409 拦截**的共享跨模块路由 |
| `module.RootMounter` | `MountRoot(r, auth)` | 在 `/api` 外挂载路由（如静态插件包），必须使用内核传入的 `auth` 中间件保护 |
| `module.APIHandlerAware` | `SetAPIHandler(h http.Handler)` | 获取最终根 Handler（供需内部二次转发的系统模块使用） |
| `apitokens.ScopeProvider` | `TokenScopes()`, `TokenRoutes()` | 向外部 API 令牌开放作用域与受控路由 |
| `workbench.CapRuleProvider` | `CapabilityRules() []features.CapRule` | 声明需要宿主能力（如 `exec`）才放行的路由规则 |

### `FeatureBinder` 与 `FeatureFollower` 的关键区别

当一个子模块依附于某个父功能模块时（例如 `deploy` 依附于 `projects`，或基础探活模块跟随某功能启停）：

- **`module.FeatureBinder`（`FeatureID() string`）**：**完全绑定**。父功能关闭时，子模块的 HTTP 路由返回 `409 {"error":"module_disabled"}`、Broker 能力返回 `ErrCapabilityUnavailable`、首页块隐藏、且后台 `Lifecycle` 停止。
- **`module.FeatureFollower`（`LifecycleFeatureID() string`，v0.5.2）**：**仅生命周期跟随**。父功能关闭时只停止子模块的后台 `Lifecycle`（如周期轮询），但其 HTTP 路由、Broker 能力与 Manifest **保持可用**（适合共享基础设施模块，其他兄弟模块仍需调其 API）。

---

## 6. 安全、认证、HTTP 中间件与 API Tokens

### 请求处理管线

1. **免鉴权端点**：`GET /api/health`、`GET /api/brand`、`/api/auth/{status,login,logout}`、`/sdk/dashbord-embed-sdk.js`。
2. **Host & 同源防护**：所有 `/api/*` 请求默认经过 DNS-Rebinding `Host` 校验与 Same-Origin CSRF 校验（`httpx.CheckSameOrigin`），浏览器扩展携带作用域 API Token 时由 `apitokens.Service.ExtensionCORS` 放行。
3. **身份认证判定（`ResolvedBrand.RequireAuth()`）**：
   - `desktop` 模式且监听回环地址（`127.0.0.1` / `localhost` / `::1`）且未设密码时免登录；
   - `server` 模式或监听非回环地址时**强制鉴权**（首次启动自动生成一次性 setup token 用于设置初始密码）。
4. **能力门禁（`features.CapGate`）**：命中 `CapRule` 且宿主不具备对应能力时返回 `403 {"code":"capability_unavailable"}`。
5. **幂等中间件**：若配置了 `WithIdempotencyStore`，自动处理 `Idempotency-Key` 请求头。
6. **模块开关门禁**：若模块（或其 `FeatureBinder` 父级）被关闭，其 `Mount` 路由自动返回 `409 {"error":"module_disabled","module":"<id>"}`。

### 作用域 API Tokens（`apitokens`）

API 令牌仅存 SHA-256 哈希，明文只在创建时返回一次，且**明确不参与多端同步**（每台设备独立签发和吊销）。模块通过实现 `apitokens.ScopeProvider` 即可将部分路由安全开放给浏览器插件、脚本或外部 AI Agent：

```go
func (m *Module) TokenScopes() []apitokens.ScopeSpec {
	return []apitokens.ScopeSpec{
		{
			ID:               "memo:write",
			Title:            "写入便签",
			Description:      "允许外部程序创建新便签",
			ExtensionDefault: true, // 浏览器扩展默认勾选
		},
	}
}

func (m *Module) TokenRoutes() []apitokens.ScopeRoute {
	return []apitokens.ScopeRoute{
		{Method: http.MethodPost, Path: `^/api/memo/items$`, Scope: "memo:write"},
	}
}
```

> 作用域支持通配族（如 `inbound:*`），可通过 `ScopeSpec.Valid` 校验具体成员名；`Scope: "*"` 表示任何有效令牌均可访问。

---

## 7. 前端启动模式：`createWorkbenchApp` vs `createWorkbenchHost`

`@workbench/shell` 提供两个应用入口函数，共享同一个 `<WorkbenchShell />`：

### 模式一：`createWorkbenchApp`（标准发行版推荐）

开箱即用，自动完成路由注册、`keyPrefix` 配置、侧栏分组派生、首页块注册、设置中心懒加载（开启 `manifestSwitches: true`）、插件 Broker 桥接（`kernelBrokerPort`）以及 `/api/brand` 自动拉取与主色 CSS 变量注入：

```tsx
import './index.css'
import { createWorkbenchApp } from '@workbench/shell'
import { bookmarksModule } from './modules/bookmarks'
import { pomodoroModule } from './modules/pomodoro'

createWorkbenchApp({
  modules: [bookmarksModule, pomodoroModule], // 决定侧栏默认顺序
  keyPrefix: 'starter-hub',                   // localStorage / Web Lock / window 事件前缀
  sidebarGroups: ['工作区', '效率'],            // 可选，显式指定分组顺序
  routeAliases: { old: 'bookmarks' },         // 兼容旧路由 "#old/..." → "#bookmarks/..."
  settingsTabs: [],                           // 追加自定义设置标签页
  overlays: [],                               // 挂载在壳层的常驻浮层/全局守护组件
  providers: [],                              // 注入到 Shell 内部的业务 Context Provider
}).mount('#root')
```

### 模式二：`createWorkbenchHost`（旗舰发行版深度定制）

当发行版需要深度接管网络请求、自定义侧栏元数据、媒体“稍后看”队列、Markdown/代码编辑器组件实现、或自有插件挂载方式时，使用 `createWorkbenchHost`。

**铁律：必须在任何 Shell 服务运行之前（在入口最顶部单独 import 的配置文件中）调用 `configure*` 函数**，以确保 `hostKey()`、路由表与组件覆写生效：

```ts
// web/src/shell/hostConfig.ts（务必在 main.tsx 中最先 import）
import {
  configureShellHost,
  configureRouting,
  configureShellModules,
  configureShellFrame,
  configureShellHome,
  configureShellComponents,
  configureFeatures,
  configureMedia,
  configureMediaDocks,
  configureHostUI,
  configurePluginHost,
} from '@workbench/shell'

configureShellHost({
  keyPrefix: 'my-flagship',
  api: customApiFetch, // 可覆写全局 HTTP 客户端（如统一处理 401 登录态）
})

configureShellComponents({
  Markdown: MyCustomMarkdown,   // 让内核组件（如 AICompanionPanel）复用发行版 Markdown 渲染器
  CodeEditor: MyCodeEditor,
})

configureMediaDocks({
  useLater: useMyWatchLater,    // 将发行版的「稍后看」状态暴露给所有模块（useHostLater）
})
```

然后在 `App.tsx` / `main.tsx` 中挂载：

```tsx
import './shell/hostConfig' // 必须置于所有依赖 Shell 服务的导入之前
import { createWorkbenchHost } from '@workbench/shell'

createWorkbenchHost({
  modules: MODULES,
  providers: [MyCustomProvider],
  overlays: [<GlobalAlerts key="alerts" />],
  cornerDock: <MyQuickDock />,
  settings: mySettingsCenterConfig,
  useCommands: useExtraPaletteCommands,
  searches: FALLBACK_SEARCHES,
}).mount('#root')
```

### 前端页面保活与渲染机制

- 所有业务页面在**首次访问时才挂载**（`useLazyVisitMount`），切换路由后**保持挂载不销毁**（`KeptAlivePage`），通过 `props.active`（`boolean`）感知当前是否在前台可见（后台不可见时应暂停高频轮询或动画）。
- 普通页面（`fullBleed: false`）自动包裹在内核 `FrameLayout` 中；带有自有二级侧栏或全宽画布的复杂模块（如笔记、项目、日程）声明 `fullBleed: true`，并在页面内部使用 `ModuleSidebarLayout` 或 `ShellLayout` 自管布局。
