# Workbench Host Kernel

Zero-business-coupling, white-label Go + React/Tailwind host kernel for building single-binary personal and team workbench applications.

## Included

- **Go Kernel (`github.com/tp-life/workbench`)**:
  - `App` lifecycle, white-label `BrandConfig`, directory flock (`datadir`), AES-256-GCM sealing (`crypto`)
  - Pure-Go SQLite store + module-scoped migrations + Tier 2 structured collections (`store`, `moduledata`)
  - Multi-device E2EE sync & backup engine (`syncer`, `objstore`, `synctest`)
  - Async event bus + delivery log + SSE stream (`events`)
  - Declarative home layout & catalog engine (`workspace`)
  - Permissioned cross-module Capability & Slot Broker (`broker`, `extensions`)
  - HTTP shell with DNS-rebinding/CSRF guards, trusted proxies, login rate limiter, idempotency middleware (`core`, `httpx`)
  - Blank Host binary (`cmd/workbench-host`) with embedded SPA (`webui/dist`, < 260 KiB gzipped)
- **Frontend Kernel Packages (`packages/`)**:
  - `@workbench/sdk` — TypeScript contracts (`WorkbenchModuleUI`, `WorkbenchModuleContext`, capabilities, slots, events)
  - `@workbench/ui` — Shared UI kit, motion hooks, and Tailwind v4 design tokens (`styles.css`)
  - `@workbench/shell` — White-label workbench shell (see below), settings center, multi-device Sync & Backup UI, plugin runtime
- **Showcase (`examples/starter-app`)**: Two-device syncable demo app (`bookmarks` + `pomodoro`).

## Quick Start

```bash
go test ./...
cd examples/starter-app && go test ./...
make build-host
```

## Documentation（中文接入文档）

Complete onboarding, integration, and architecture documentation (aligned with **v0.5.2**) lives in [`docs/`](./docs/README.md) and [`AGENTS.md`](./AGENTS.md):

| Doc | Topic |
| --- | --- |
| [docs/README.md](./docs/README.md) | 架构全景、文档导航与按角色阅读路径 |
| [01. 快速上手](./docs/01-quickstart.md) | 10 分钟端到端跑通首个前后端模块（`host.Registrar` + `createWorkbenchApp`） |
| [02. 启动、注册与宿主定制](./docs/02-app-and-host.md) | `BrandConfig`、`App.Register`、`FeatureBinder`/`FeatureFollower`、安全/API Tokens、`createWorkbenchHost` |
| [03. 模块声明与互相接入](./docs/03-module-interop.md) | `broker.Capability`、`ExtensionPoint`、`events.Bus`、前端 `Context` v2 与 6 类声明式 Slot |
| [04. UI 组件与 Shell 能力](./docs/04-ui-and-shell.md) | `@workbench/ui` 分类组件与 Design Tokens、`markdown`/`datetime`、首页工作台前后端双登记与设置中心 |
| [05. AI 全栈接入与能力暴露](./docs/05-ai-integration.md) | `ai.Service`（LLM / `ai/anthropic` / ASR / TTS / SSE）、前端伴读与划词、向 AI 暴露模块能力 |
| [06. 数据存储与多端同步](./docs/06-data-and-sync.md) | `store` 模块迁移与 `CacheUpSQL`、`moduledata`、`objstore`、`syncer` 多端 E2EE 同步 8 条实战铁律 |
| [07. 插件与外部受管连接器](./docs/07-extensions-and-connectors.md) | 前端 ESM 插件（`onSlot:` 唤醒）、动态连接器与 `workbench-managed-v1` 受管连接器协议 |
| [08. 测试、打包与生产发行版实践](./docs/08-testing-and-distribution.md) | `moduletest`、`synctest`、前后端契约校验、单二进制构建与脱敏版多模块发行版架构拆解 |
| [AI Coding Agent 指南](./docs/ai-agent-guide.md) | 面向 AI 编程助手的接入规范、反模式与检查清单（另见根目录 [AGENTS.md](./AGENTS.md)） |

## Service registry (v0.5)

Modules reach each other only through declared capabilities, extension points and slots: no module
imports another module's code, and the host wires nothing by hand.

- **Self-registration (`host`)**: a module implements `host.Registrar`; `App.Register` hands it a
  `host.Context` (store, events, tokens, AI, broker) and collects its sync metadata
  (`syncer.MetaProvider`), home blocks and feature bindings (`module.FeatureBinder`). The
  distribution's `main` only lists modules.
- **Typed capabilities (`broker`)**: `broker.Capability[Req, Res]` descriptors live in each provider's
  contract leaf package; providers `Provide` and consumers `Invoke` / `InvokeVoid` with the same
  descriptor, and `Available` follows feature switches. Extension points (`CollectExtensions`)
  aggregate many providers (e.g. calendar sources).
- **Frontend**: `ctx.capabilities` / `useCapabilityAvailable`, declarative container slots
  (`slash`, `block`, `selection`, `panel` — `useSlotSlashItems`, `useSlotBlocks`, `SlotPanels`) and
  `ctx.ui.openModal` / `openDrawer` (rendered inside the shell's providers). `@workbench/ui` adds the
  `markdown` and `datetime` sub-entries.
- **Managed external connectors** (`extensions/connectors`, protocol `workbench-managed-v1`):
  install a connector package from a GitHub release (sha256 verified) or a local `.tar.gz` / `.zip`
  (Zip Slip guarded), preview before anything runs, and let the host run it — Unix socket or
  loopback TCP, a per-launch token held only in memory, an allow-listed environment, process-group
  stop, Linux parent-death signal, backoff restarts with a crash circuit breaker, rolling logs,
  atomic versions with automatic rollback. The registration (source, repo, version) syncs; binaries,
  sockets, tokens and logs never do. Installing and starting are refused unless
  `Module.InstallAllowed` says so.
- **Cache-table migrations** (v0.5.2): a module's migrations may carry `CacheUpSQL`: DDL for regenerable cache tables. It runs on the
  host's cache database (`store.WithCacheDB`, such as the flagship's `cache.db`) and on the main
  database when there is none; the version is tracked once, in the main database. Make it safe to
  run again (`IF NOT EXISTS`).

### Upgrading from v0.4

- Modules that used host-side adapters should implement `host.Registrar` and expose their
  cross-module surface as capabilities in a contract package; `module.FeatureBinder` replaces
  hand-written route gating.
- `ext_connectors` gains `runtime_mode`, `install_source`, `source_repo`, `installed_version` and
  `dynamic_connector_local` gains `managed_json`: call `Connectors().Migrate()` (or the connectors
  module's own migration) on existing databases. External connectors' sync payloads are unchanged.
- Set `connectors.Module.DataDir` so managed connectors get `<data>/connectors-data/<id>` and
  `<data>/logs/connectors`; set `InstallAllowed` and gate `POST /connectors/managed/*` and
  `POST /connectors/dynamic/{id}/managed` in your capability gate (the flagship uses
  `connectors.install`).
- The Blank Host gzip budget is 260 KiB (was 250).

## Frontend shell (v0.4)

`@workbench/shell` is one shell for every distribution: the rail and module panel (with the
< 1024 px floating panel and the < 768 px phone layout with bottom navigation), modules mounted on
first visit and kept alive, ⌘K with search sources, the home page (drag, side column, widths,
hidden blocks), the notification center, the settings center (`#settings/<tab>[/<focus>]`), audio
and video docks, plugins and external connectors.

```tsx
import { createWorkbenchApp } from '@workbench/shell'

createWorkbenchApp({
  modules: [bookmarks, pomodoro],      // WorkbenchModuleUI declarations, in rail order
  keyPrefix: 'starter-hub',            // localStorage keys, Web Lock names and window events
  routeAliases: { old: 'bookmarks' },  // merged / renamed modules ("#old/…" opens bookmarks)
  settingsTabs: [], overlays: [], providers: [],
}).mount('#root')
```

- `createWorkbenchApp` brings the kernel defaults; `createWorkbenchHost` is for a distribution that
  configures the shell services itself before anything renders (`configureShellHost`,
  `configureRouting`, `configureShellModules`, `configureShellFrame`, `configureShellHome`,
  `configureShellComponents`, `configureMedia`, `configureMediaDocks`, `configureHostUI`).
- Module metadata (title, subtitle, icon, group, `mergedInto`, `isNew`) lives in a `WorkbenchModuleMeta`
  object the declaration spreads; keep it in its own file so the shell's main chunk does not pull in
  module pages.
- Module contract v2: every `ctx` carries `features`, `search`, `settings` and `route` next to `ui`
  (`openSettings`, `openPalette`), `capabilities`, `slots`, `commands`, `media`, `collection` and
  `blobs`. React code inside the shell may use the matching hooks instead (`useFeatures`,
  `useRegisterShellSearch`, `useSettingsChanged`, `readHash`, `useShellChrome`).
- Slot hosts: `SlotActionBar` / `SlotCardHost` read the shell's broker (wake `onSlot:<slot>`
  plugins) and render plugin and SDK contributions alike; outside a shell pass `ctx`.
- Settings panes (sync, AI, API tokens, module data, capability bus) are exported from
  `@workbench/shell/settings`, so a distribution's main chunk stays small.
- Reading views share pieces: `@workbench/ui` has the selection toolbar (`useSelectionToolbar`,
  `SELECTION_PROMPTS`), `@workbench/shell/reading` the AI companion (`AICompanionPanel`: SSE chat
  endpoint, optional kept conversation and save-to-note callback; it renders answers with the
  host's `Markdown`). `useHostLater` exposes the distribution's 稍后看 list (`configureMediaDocks`
  `useLater`) to modules.

### Upgrading from v0.3

- `ShellApp` and the old kernel media player are gone: mount `createWorkbenchApp` (or
  `createWorkbenchHost`).
- `WorkbenchModuleContext.features/search/settings/route` and `ui.openSettings/openPalette` are
  required: code that builds its own context must provide them (or use `createModuleContext`).
- `SlotActionBar` / `SlotCardHost`: `ctx` is optional, `compact` became `iconOnly` (icon buttons).
- Local keys and window events come from `keyPrefix` (`hostKey('_audio_positions')`, …): pass the
  prefix your app used before to keep its stored state.
