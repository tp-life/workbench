# AI Coding Agent 开发接入指南（Workbench v0.5.2）

> 本文档面向 **Claude Code / Cursor / Antigravity 等 AI Coding Agent** 设计。下游基于 Workbench 构建的应用仓库可直接引用本文档，或将其核心规则复制到自己仓库的 `AGENTS.md` 中。

---

## 1. 开发前必读的 10 条架构铁律

在基于 `github.com/tp-life/workbench`（v0.5.2）与 `@workbench/{sdk,ui,shell}` 编写或修改任何模块代码前，必须严格遵守以下规则：

1. **禁止跨模块直接导入实现（Zero Cross-Module Import）**
   - Go 侧模块只允许通过契约叶包（`contract/`）里的 `broker.Capability[Req, Res]`、`broker.ExtensionPoint[Req, Res]` 与 `events.Bus` 通信；严禁 `import` 其他业务模块的实现包。
   - 前端模块之间禁止直接 `import` 对方的业务组件或弹窗，必须使用 `ctx.capabilities.provide/call` + `ctx.ui.openModal` 或 `ctx.slots`（6 类声明式插槽）。
2. **Go 模块采用 v0.5 自注册（`host.Registrar`）**
   - 模块实现 `Register(h host.Context) error`，从 `h` 获取 `Store()`、`Broker()`、`Bus()`、`AI()`、`Tokens()` 等服务；**所有可选服务（尤其是 `h.AI()`、`h.Features()`）必须判空**，以兼容裁剪宿主。
   - 所有模块后台协程**必须使用 `h.Go(name, fn)` 或 `module.Go(...)`**，禁止裸写 `go func()`，防止单模块 panic 崩溃整个单二进制进程。
   - 完成所有 `app.Register(...)` 之后才能调用 `app.Sync()`、`app.Blobs()`、`app.BuildHandler()` 或 `app.Run(ctx)`。
3. **数据库表只走模块迁移 + 命名空间强制隔离**
   - 表名必须等于 `<module_id>` 或以 `<module_id>_` 开头（否则触发 `ErrNamespaceViolation`）。
   - 只允许追加新版本迁移（v2、v3…），**禁止修改已发布版本的 SQL**。
   - 可再生、不同步的缓存表必须写在 `Migration.CacheUpSQL`，且必须支持重复执行（`IF NOT EXISTS` / `IF EXISTS`）。
4. **任何数据模型变更必须显式完成多端同步决策（三选一）**
   - 纳入现有同步模块 / 搭车 `syncer.PrefProvider`；
   - 或实现 `syncer.Provider` + `syncer.MetaProvider` 新增独立同步模块；
   - 或在代码注释中明确声明排除同步及原因（本机路径、运行态探活、可再生缓存、API Token、本机私钥）。
5. **多端同步绝对禁止回环与自增主键**
   - 本地用户写操作必须调用 `st.RecordSyncChange(mod, entityType, entityID, deleted)`；
   - 同步回放路径（`ApplyRemote` / `RestoreSnapshot` / `SyncUpsert*`）**绝对禁止**调用 `RecordSyncChange`；
   - 严禁使用 SQLite 自增整数 ID 作为 `EntityID`，必须使用 UUID 或 `store.SyncDeterministicUUID5(...)`；
   - 导出时间戳截断到秒精度 `UTC().Truncate(time.Second)`；敏感凭据必须受 `opts.IncludeCredentials` 控制。
6. **新增首页工作台块必须前后端同时登记完全相同的 ID**
   - 后端必须在 `HomeBlocks()`（或 `Manifest.HomeBlocks` / 宿主 `HomeCatalog`）中登记相同 `ID`、`Priority` 与 `FeatureID`；
   - `DefaultSpan` 只能取 `3 | 4 | 6 | 8 | 12`；
   - 仅前端注册而后端漏登记会导致 `/api/workspace/layout` 保存时静默丢弃该块。
7. **区分 Feature 开关（409）与宿主能力门禁（403）**
   - `module.FeatureBinder`：父功能关闭时，路由（409）、Broker 能力、首页块与后台 `Lifecycle` 全部关闭；
   - `module.FeatureFollower`：仅暂停后台 `Lifecycle`，路由与 Broker 能力保持可用；
   - 宿主环境限制（如 `server` 模式禁用本机 `exec`）走 `CapRule`（403 `capability_unavailable`），前端使用 `<CapabilityUnavailable />`，不得引导用户去开关里启用。
8. **AI 能力统一收口到内核服务**
   - 业务模块通过 `h.AI()` 调用 LLM/ASR/TTS，未配置时 HTTP 接口返回 **412**（与前端 `AICompanionPanel` 联动）；
   - 模块设置页直接放置 `<AIStatusCard />`，严禁在业务模块重复实现 API Key 输入框；
   - 不要虚构内核内置的 Tool-Calling 循环或 MCP Server：v0.5.2 向 AI 暴露能力的标准方式是 `broker.Capability`（带清晰 `Effect` 和 `CapabilitySpec`）+ `apitokens.ScopeProvider`。
9. **前端代码分割与配置顺序**
   - `WorkbenchModuleMeta` 独立放小文件，页面必须使用 `lazyPage`；
   - `@workbench/shell/settings`、`@workbench/shell/reading`、`@workbench/ui/markdown` 只能在懒加载块中导入；
   - 使用 `createWorkbenchHost` 时，所有 `configureShell*` 必须在入口第一行 import 的文件中完成；
   - `useRegisterShellCommands` 传入的命令数组与回调必须用 `useMemo` / `useCallback` 稳定引用。
10. **文档/容器 Block Slot 必须字节级保真**
    - 容器模块遇到已关闭或未注册的 `BlockSlotContribution` 元素时，必须原样保留 `dataAttr` 和原始属性字符串并渲染 `fallbackText`，严禁静默删除。

---

## 2. 新增业务模块执行清单（Checklist）

当用户要求「新增一个 `<foo>` 模块」时，按以下顺序逐项落地与验收：

- [ ] **Go 契约层**：如需对外暴露能力或扩展点，创建 `modules/<foo>/contract/contract.go`，定义 `broker.Cap[Req, Res]("<foo>.<action>.v1")` 或 `broker.Ext[Req, Res]("<foo>.<ext>.v1")`。
- [ ] **Go 模块实现**：实现 `module.Module` + `host.Registrar` + `module.Describer`；有建表则实现 `module.Migrator`（表名 `<foo>_*`，缓存表写 `CacheUpSQL`）；有后台任务实现 `module.Lifecycle` 并用 `h.Go(...)`。
- [ ] **同步决策**：明确归属（独立 `syncer.Provider`+`MetaProvider` / `PrefProvider` / 注释声明排除）；接入同步时落实 8 条同步铁律并写 `synctest.VerifyAdapter` 测试。
- [ ] **AI 与令牌（按需）**：使用 `h.AI()`（判空 + 412）与 `ai.StartSSE`；如需开放外部调用，实现 `apitokens.ScopeProvider`。
- [ ] **首页块（按需）**：后端 `HomeBlocks()` 与前端 `homeBlocks`/`homeRegistry` 登记完全一致的 `ID`、`Priority`、`FeatureID`。
- [ ] **前端实现**：拆分 `meta.ts` + `setup.ts` + `index.ts` + `lazyPage`；优先复用 `@workbench/ui` 组件与 `ui-*` 样式类，不硬编码亮/暗色值（统一使用语义 token 如 `text-ink`、`bg-surface`、`border-hairline`）。
- [ ] **宿主装配与测试验收**：
  - 在宿主 `App.Register(...)` 中注册模块；
  - 单模块运行 `moduletest.VerifyModule` 与 `moduletest.NewHost` 优雅降级测试；
  - 宿主运行 `app.ValidateTopology()` 拓扑测试；
  - 有同步则运行 `synctest.VerifyAdapter`；
  - 有首页块则核对前后端块 ID/次序/Feature 一致性。

---

## 3. 常见反模式速查（严禁生成此类代码）

| 反模式（错误） | 正确做法 |
| --- | --- |
| 在 `modules/a` 里 `import "app/modules/b"` 调用对方方法 | 在 `modules/b/contract` 定义 `broker.Cap`，`modules/a` 仅导入 `contract` 并用 `Available` + `Invoke` |
| 在 `ApplyRemote` 中调用了普通业务保存函数（内部触发了 `RecordSyncChange`） | 为同步引擎提供独立的 `SyncUpsert*`/`SyncDelete*` 路径，不写 outbox |
| 使用 `CREATE TABLE items (...)`（未带模块前缀） | 使用 `CREATE TABLE <module_id>_items (...)` |
| 在 `main.tsx` 顶层直接 `import { AISettingsPane } from '@workbench/shell/settings'` | 仅在 `lazy(() => import(...))` 懒加载 chunk 中导入子入口 |
| 使用硬编码颜色如 `bg-white text-gray-900 border-gray-200` | 使用语义 Token：`bg-canvas text-ink border-hairline`（自动兼容暗色模式） |
| 裸启 `go m.pollLoop()` | 使用 `h.Go("poll-loop", m.pollLoop)` |
| 认为 `h.AI()` 永不为 `nil` | 先判断 `m.ai == nil \|\| !m.ai.Configured()`，返回 `412` 或优雅降级 |

---

## 4. 按需查阅专题文档

- 架构与启动注册：[docs/02-app-and-host.md](./02-app-and-host.md)
- 能力/扩展点/插槽契约：[docs/03-module-interop.md](./03-module-interop.md)
- UI 组件、Token 与首页双登记：[docs/04-ui-and-shell.md](./04-ui-and-shell.md)
- AI 全栈与能力暴露：[docs/05-ai-integration.md](./05-ai-integration.md)
- 存储迁移与多端同步 8 条铁律：[docs/06-data-and-sync.md](./06-data-and-sync.md)
- 插件与受管连接器：[docs/07-extensions-and-connectors.md](./07-extensions-and-connectors.md)
- 测试套件与打包实践：[docs/08-testing-and-distribution.md](./08-testing-and-distribution.md)
