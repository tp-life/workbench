# 07. 插件体系与外部受管连接器

Workbench 通过 `extensions` 子系统（[extensions/](../extensions)）支持两类运行时扩展，无需重新编译主二进制即可扩展工作台功能：
1. **前端 ESM 插件（`extensions/plugins`）**：纯前端 ESM 包，运行在 ShadowRoot 隔离上下文中，共享内核存储、Blob、Broker 能力与代理 AI 调用。
2. **外部连接器（`extensions/connectors`）**：用任意语言（Go / Python / Node / Rust…）编写的独立后端服务，支持**远程动态接入**与 **v0.5 受管进程托管（`workbench-managed-v1`）** 两种运行模式。

> 如发行版完全不需要运行时扩展，可在 `workbench.New` 中传入 `workbench.WithoutExtensions()` 裁剪掉全部扩展路由与同步适配器。

---

## 1. 前端 ESM 插件体系

### 1.1 安装来源与目录形态

支持从 **GitHub Release**、**本地 `.zip` 包** 或 **本地开发目录** 安装；插件配置与启停状态自动通过内置 `plugins` 同步模块跨设备同步。

### 1.2 `manifest.json`（Manifest v2）

```json
{
  "manifest_version": 2,
  "id": "quick-clipper",
  "name": "快速剪藏",
  "version": "1.0.0",
  "description": "在阅读页提供一键摘录卡片与 AI 提炼",
  "entry": "index.js",
  "style": "style.css",
  "shadow_dom": true,
  "activation_events": [
    "onSlot:reader.article.actions",
    "onCapability:quick-clipper.extract.v1"
  ],
  "permissions": [
    "storage",
    "ai:invoke",
    "cap:notes.create.v1"
  ],
  "host_permissions": [
    "https://api.example.com/*"
  ],
  "provides": {
    "capabilities": [
      { "id": "quick-clipper.extract.v1", "title": "提取要点", "effect": "read" }
    ]
  },
  "consumes": {
    "capabilities": [
      { "id": "notes.create.v1", "optional": true }
    ]
  },
  "settings_schema": [
    { "key": "default_tag", "type": "text", "label": "默认标签", "default": "clip" }
  ],
  "contributes": {
    "page": { "title": "快速剪藏", "icon": "sparkles" },
    "slots": [
      { "target": "reader.article.actions", "id": "clip-btn", "label": "剪藏", "icon": "bookmark", "kind": "action" }
    ]
  }
}
```

### 1.3 按需激活与权限边界

- **懒激活事件（`activation_events`）**：
  - `onPage:<id>`：访问插件主页面时激活；
  - `onSlot:<slot_id>`：当任意容器挂载了 `<SlotActionBar>` / `<SlotCardHost>` / `useSlot*` 时自动唤醒插件；
  - `onCapability:<cap_id>`：当其他模块调用该插件提供的能力时自动唤醒；
  - `onStartup`：应用启动后立即激活（谨慎使用，避免拖慢首屏）。
- **权限门禁**：
  - 调用后端或其他模块的能力必须在 `permissions` 中显式声明 `cap:<capability_id>`（且目标能力的 `Visibility` 不能是 `compiled_only`）；
  - 调用全局 AI 必须声明 `ai:invoke`（通过 `ctx.ai.complete(...)` 经宿主 `/api/plugin-host/v1/{id}/ai/complete` 代理，插件永远接触不到 API Key）；
  - 外网请求受 `host_permissions` 白名单限制（通过 `ctx.net.fetch` 代理，防 SSRF）。
- **多标签页防重复执行**：插件上下文内置基于 Web Lock 的 `ctx.runAsLeader(...)`，确保多开浏览器标签页时后台轮询只在一个标签页运行。

---

## 2. 外部动态连接器（External Connectors）

适合已独立运行的本地或远程服务（例如视频下载器、媒体转码器、代码索引器）。

### 2.1 发现清单（`workbench-connector.json`）

内核优先读取 `workbench-connector.json`（同时兼容历史文件名 `dashbord-connector.json`），核心字段包括：
- `id`、`name`、`version`、`health_path`、`api_prefix`、`sync_path`、`settings_path`、`settings_schema`
- `ui`：支持 **ESM 模块模式** 或 **沙箱 iframe 模式**（`bridge: true`）
- `contributes`（页面、首页 Widget、Slot 贡献）、`permissions`、`host_permissions`、`services`

### 2.2 同源反向代理与沙箱 iframe 桥接 SDK

- 宿主将连接器 API 统一同源反代到 **`/api/x/<connector_id>/*`**（同时支持 WebSocket），外部服务无需操心跨域与登录态。
- 若连接器前端使用独立技术栈并在沙箱 iframe 中渲染，只需引入宿主免鉴权提供的 `/sdk/dashbord-embed-sdk.js` 或导入 `@workbench/sdk` 的 `connectEmbedBridge()`：

```ts
import { connectEmbedBridge } from '@workbench/sdk'

const bridge = await connectEmbedBridge()
// 自动同步亮/暗主题与 --color-* CSS 变量（严格过滤不安全 CSS 值）
const stopTheme = bridge.onThemeChange((theme) => console.log('theme:', theme))

// 通过带 channelNonce 校验的 postMessage RPC 通知宿主或调用授权能力
bridge.notify('任务完成', '已导出 3 个文件')
const res = await bridge.callCapability('notes.create.v1', { title: '导出记录', content: '...' })
```

---

## 3. 受管外部连接器（`workbench-managed-v1`，v0.5）

相比要求用户手动下载启动后台进程的动态连接器，**受管连接器（Managed Connector）** 允许 Workbench 宿主直接从 GitHub Release 或本地压缩包安装、校验、启停、重启、收集日志并原子升级外部程序。

### 3.1 清单中的 `runtime` 段声明

在 `workbench-connector.json` 中补充 `runtime` 字段即可声明为受管连接器（[extensions/connectors/manifest.go](../extensions/connectors/manifest.go)）：

```json
{
  "manifest_version": 2,
  "id": "media-worker",
  "name": "媒体处理助手",
  "version": "1.2.0",
  "health_path": "/health",
  "api_prefix": "/api",
  "runtime": {
    "protocol": "workbench-managed-v1",
    "repo": "owner/media-worker",
    "asset": "media-worker-{version}-{os}-{arch}.tar.gz",
    "bin": "media-worker",
    "args": ["serve"],
    "transports": ["unix", "tcp"],
    "preferred_transport": "unix",
    "graceful_timeout_sec": 10,
    "ready_timeout_sec": 15
  }
}
```

### 3.2 宿主安全机制与生命周期保障

1. **安装与校验**：
   - 支持 GitHub Release（SHA-256 校验）与本地 `.tar.gz` / `.zip`（内置 Zip Slip 路径穿越防护）；
   - 安装前先执行**预览（Preview）**，用户确认权限后再落盘与启动。
2. **进程隔离与通信**：
   - 通信方式：优先 Unix Domain Socket（跨平台自动回退 loopback TCP `127.0.0.1` 随机端口）；
   - 认证隔离：每次启动生成**仅存内存的一次性启动 Token**，绝不落盘；
   - 环境最小化：仅传入白名单环境变量，并注入 `WORKBENCH_PARENT_PID`；
   - 进程退出保障：整进程组终止（Process Group Stop），Linux 下自动启用 `Pdeathsig` 防止宿主崩溃留下孤儿进程；
   - 高可用与升级：指数退避重启 + 连续崩溃熔断器、滚动日志（`<data>/logs/connectors`）、数据目录隔离（`<data>/connectors-data/<id>`）、**原子版本切换与启动失败自动回滚**。
3. **同步边界**：
   - 连接器注册信息（`install_source`、`source_repo`、`installed_version`、`runtime_mode`）会跨设备同步，方便其他设备一键提示安装；
   - **二进制文件、Socket、一次性 Token 与运行日志永不同步**。

### 3.3 宿主安全闸门（必须配置）

受管连接器涉及下载和拉起本机可执行程序，**在生产发行版（尤其是 `server` 模式）必须显式设置闸门**：

```go
// 1. 设置连接器数据目录与安装开关
connMod := app.Extensions().Connectors
connMod.DataDir = app.Brand().DataDir
connMod.InstallAllowed = func() bool {
	// 例如：仅桌面端或显式开启 ALLOW_EXEC 时允许安装/启动受管连接器
	return !app.Brand().IsServer() || app.Brand().AllowExec
}

// 2. 在 CapRule 中为受管安装接口加挂宿主能力门禁（未允许时返回 403 capability_unavailable）
//    POST /api/connectors/managed/*
//    POST /api/connectors/dynamic/{id}/managed
```

> **从 v0.4 升级注意**：v0.5 为 `ext_connectors` 与 `dynamic_connector_local` 表新增了受管连接器字段，老数据库请确保调用 `app.Extensions().Migrate()`（或连接器模块自身的迁移）升级表结构。

### 3.4 前端现成的管理界面组件

`@workbench/shell` 已将插件与连接器管理 UI 全部以独立懒加载 chunk 导出（渲染时包在 `<Suspense>` 内即可）：
- `PluginsPanelLazy`（插件安装、权限预览、启停、开发目录监听）
- `ManagedInstallWizardLazy`、`ManagedRuntimePanelLazy`、`ManagedPendingPanelLazy`、`ConnectorSourceTabsLazy`
- `AddConnectorWizardLazy`、`DynamicConnectorDetailLazy`、`DynamicConnectorListItemLazy`
