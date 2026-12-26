# Workbench 完整接入文档（v0.5.2）

**Workbench Host Kernel** 是一个零业务耦合、支持白标化的 **Go + React / Tailwind CSS v4** 单二进制工作台宿主内核。业务项目只需声明自己的模块（Go 后端 + React 前端），即可自动获得：

- **白标隔离与安全 HTTP 壳**：独立端口、数据目录锁、AES-256-GCM 主密钥、会话认证、DNS-Rebinding / CSRF 防护、API 令牌。
- **模块化数据库与多端 E2EE 同步**：纯 Go SQLite、独立模块迁移与 `CacheUpSQL` 缓存库分离、Tier 2 零 DDL 集合、内容寻址加密 Blob、基于 HLC 与 S3/R2 的端到端加密同步与整机备份。
- **零耦合模块互调（v0.5）**：Go 侧 `host.Registrar` 自注册、类型安全 `broker.Capability[Req, Res]`、一对多 `broker.ExtensionPoint` 与异步 `events.Bus`；前端 `WorkbenchModuleContext` v2、6 类声明式 Slot 与宿主级 `openModal` / `openDrawer`。
- **统一前端工作台与组件体系**：`@workbench/sdk`、`@workbench/ui`（含 Design Tokens、`markdown`、`datetime`）、`@workbench/shell`（含响应式侧栏、⌘K 命令面板、可拖拽首页、通知中心、设置中心、三通道音频/视频 Dock）。
- **全栈共享 AI 服务**：内置 OpenAI 兼容 LLM、可选独立模块 `ai/anthropic`（Claude）、ASR 语音转写、TTS 语音合成（OpenAI / Gemini / 本地 Kokoro）、前端伴读面板与划词工具栏。
- **运行时扩展生态**：前端 ESM 插件（ShadowRoot 隔离、`onSlot:` 按需唤醒）与外部受管连接器（`workbench-managed-v1`）。

---

## 内核架构全景

```mermaid
flowchart TB
    subgraph Frontend["前端发行版 (@workbench/shell + @workbench/ui + @workbench/sdk)"]
        Entry["createWorkbenchApp / createWorkbenchHost"]
        Shell["WorkbenchShell (侧栏 · 首页 · ⌘K · 设置中心 · 媒体 Dock)"]
        ModsFE["业务模块 UI (WorkbenchModuleUI + setup(ctx) + lazyPage)"]
        BrokerFE["前端 Broker & Slot 体系 (capabilities + 6 类 Slots)"]
        AIUI["AI 组件 (AICompanionPanel · AIStatusCard · 划词工具栏)"]
        Entry --> Shell
        Shell --> ModsFE
        ModsFE --> BrokerFE
        ModsFE --> AIUI
    end

    subgraph Backend["Go 宿主内核 (github.com/tp-life/workbench)"]
        App["workbench.App (BrandConfig · 锁 · 密钥 · HTTP/CSRF/Auth)"]
        Reg["host.Registrar 自注册 + host.Context 平台服务注入"]
        ModsBE["业务模块 Go (module.Module + Migrator + FeatureBinder)"]
        BrokerBE["broker.Broker (Capability · ExtensionPoint · 4 道安全门)"]
        Bus["events.Bus + activity.Hub (SSE /api/events/stream)"]
        AIBE["ai.Service (LLM · ai/anthropic · ASR · TTS · SSE)"]
        Data["store (SQLite/CacheDB) + moduledata + objstore + syncer (E2EE)"]
        Ext["extensions (ESM 插件宿主 + workbench-managed-v1 连接器)"]
        App --> Reg --> ModsBE
        ModsBE --> BrokerBE
        ModsBE --> Bus
        ModsBE --> AIBE
        ModsBE --> Data
        App --> Ext
    end

    Frontend <-- "REST / SSE (/api/*) + Broker (/api/broker/v1/*)" --> Backend
```

---

## 文档目录与导航

| 序号 | 文档 | 核心内容 |
| :---: | --- | --- |
| 01 | [快速上手（10 分钟跑通）](./01-quickstart.md) | 依赖引入、目录约定、Go `App.Register` + `host.Registrar`、前端 `createWorkbenchApp`、端到端跑通首个前后端模块 |
| 02 | [应用启动、模块自注册与宿主定制](./02-app-and-host.md) | 三种消费模式、`BrandConfig` 白标与环境变量、`host.Registrar` / `host.Context`、`FeatureBinder` vs `FeatureFollower`、安全/鉴权/API Tokens、`createWorkbenchApp` vs `createWorkbenchHost` |
| 03 | [模块声明与互相接入](./03-module-interop.md) | Go 契约叶包、`broker.Capability[Req, Res]`、`broker.ExtensionPoint`、`events.Bus`、拓扑校验 `ValidateTopology()`；前端 `WorkbenchModuleMeta`/`UI`/`Context` v2、`ctx.capabilities`、6 类声明式 Slot、`openModal`/`openDrawer` |
| 04 | [UI 组件库与 Shell 能力使用](./04-ui-and-shell.md) | `@workbench/ui` 分类组件与 Props 摘要、Tailwind v4 Design Tokens、`markdown`/`datetime` 子入口、划词工具栏；`@workbench/shell` 布局/Hooks、设置中心、首页工作台前后端双登记、⌘K 搜索、通知与媒体 Dock |
| 05 | [AI 全栈接入与能力暴露](./05-ai-integration.md) | 后端 `ai.Service`（OpenAI / `ai/anthropic` / 代理 / `StartSSE` / ASR / TTS / 加密同步）；前端 `AICompanionPanel` / `AIStatusCard` / `AISettingsPane`；模块消费 AI（`h.AI()` / `ai.chat.v1`）、插件 `ai:invoke`、基于 `broker.Capability` 与 `apitokens` 向 AI/外部 Agent 暴露能力 |
| 06 | [数据持久化、缓存迁移与多端同步](./06-data-and-sync.md) | `store` 模块迁移与 `CacheUpSQL`、命名空间守卫、Tier 2 `moduledata` 集合与 `objstore` 加密 Blob、`syncer` 适配器与 `MetaProvider`、多端同步 8 条实战铁律 |
| 07 | [插件体系与外部受管连接器](./07-extensions-and-connectors.md) | 前端 ESM 插件清单与 `onSlot:` 唤醒、ShadowRoot 隔离；外部动态连接器与 iframe 桥接 SDK；`workbench-managed-v1` 受管进程协议、`InstallAllowed` 闸门与原子回滚 |
| 08 | [测试、打包与生产发行版实践](./08-testing-and-distribution.md) | `moduletest.VerifyModule` / `NewHost`、`synctest.VerifyAdapter`、前后端契约 parity 校验、依赖联调与单二进制构建、脱敏版生产级发行版架构拆解与避坑清单 |
| AI | [AI Coding Agent 接入指南](./ai-agent-guide.md) | 面向 Claude / Cursor / Antigravity 等编程助手的 Workbench 接入约束、反模式与检查清单（可直接复制到业务仓库） |

---

## 按角色推荐阅读路径

- **首次接入的新项目开发者**：`01 快速上手` → `02 启动注册` → `03 模块互调` → `04 UI 与 Shell`
- **为已有发行版开发新业务模块**：`03 模块互调` → `04 UI 与 Shell` → `05 AI 接入`（按需）→ `06 数据与同步` → `08 测试与契约校验`
- **构建深度定制的旗舰发行版（多模块、自定义 Shell / Auth / CacheDB）**：`02 启动注册（Mode C & createWorkbenchHost）` → `06 数据与同步` → `07 插件与连接器` → `08 生产发行版架构拆解`
- **使用 AI 编程助手协助开发**：先阅读根目录 [AGENTS.md](../AGENTS.md) 与 [AI Coding Agent 接入指南](./ai-agent-guide.md)，再按需查阅对应专题文档。

---

## 内核版本与兼容性约定

本文档严格对应 **`github.com/tp-life/workbench` v0.5.2** 及配套前端包 **`@workbench/sdk`、`@workbench/ui`、`@workbench/shell`（v0.5.1+）**：

- **Go 模块**：`github.com/tp-life/workbench`（Go 1.26+，纯 Go SQLite，无需 CGO）；Claude 支持通过独立子模块 `github.com/tp-life/workbench/ai/anthropic` 按需引入。
- **前端运行环境**：React 19、TypeScript 5.8+、Tailwind CSS v4、`lucide-react`。
- **关键架构演进**：v0.5 起推荐使用 `host.Registrar` 自注册与类型化 `broker.Capability[Req, Res]` / `broker.ExtensionPoint[Req, Res]`，不再在 `main.go` 手动拼装模块间回调；前端推荐使用 `WorkbenchModuleContext` v2 与 6 类声明式 Slot。
