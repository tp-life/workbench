# 06. 数据持久化、缓存迁移与多端 E2EE 同步

Workbench 内核内置了一套分层存储与多端端到端加密（E2EE）同步引擎，确保业务模块无需重复造轮子就能获得：**零 CGO SQLite、主库/缓存库分离、零 DDL 同步集合、加密文件大对象、以及跨设备离线冲突收敛与整机备份恢复**。

---

## 1. 存储分层选型指南

| 层级 | 载体与包 | 适用场景 | 同步方式 |
| --- | --- | --- | --- |
| **Tier 1：模块关系表** | `store.Store`（纯 Go SQLite + `module.Migrator`） | 复杂查询、关联索引、大规模业务数据（笔记、日程、项目、订阅） | 实现 `syncer.Provider`（`Adapter`）+ `syncer.MetaProvider` |
| **Tier 1-Cache：可再生缓存表** | `Migration.CacheUpSQL`（`store.WithCacheDB` 时落入独立 `cache.db`） | HTML 快照缓存、AI 摘要缓存、探活指标、可重算索引 | **明确不同步**，随时可清空重建 |
| **Tier 2：结构化集合** | `moduledata`（`module_records` + FTS5，前端 `ctx.collection(name)`） | 轻中量模块或 ESM 插件数据，免写 SQL/迁移，支持字段级 HLC 合并与写密字段 | 内核自动提供多端同步与设置中心数据浏览器 |
| **大对象 Blob** | `module_blobs`（`ctx.blobs`）或 `h.BlobChannel(ctx, modID)` | 图片、PDF、音频附件（`module_blobs` 单对象上限 32 MiB，SHA-256 内容寻址） | AES-256-GCM 加密后同步至 S3/R2 桶的 `blobs/<module>/<sha256>` |
| **共享便携偏好** | `app_settings` + `syncer.PrefProvider` | 主题、AI 配置、模块开关外的便携用户偏好 | 搭车共享 `preferences` 同步模块（无需单开同步适配器） |

---

## 2. 模块 SQLite 迁移与 `CacheUpSQL`（Tier 1）

### 2.1 声明规则与命名空间守卫

所有业务表**只有一个来源**：模块自身的 `Migrations() []module.Migration`。内核在 `_module_schema_versions` 表中按模块 ID 独立追踪版本，并强制执行三项安全检查（[store/store.go](../store/store.go)）：

1. **命名空间强制隔离**：模块建表名必须等于 `<module_id>` 或以 `<module_id>_` 开头（主库与 `CacheDB` 均校验），否则返回 `ErrNamespaceViolation`。（仅当从旧单库拆分历史模块时，方可通过 `Migration.LegacyTables` 豁免历史表名，新表一律遵循前缀规范。）
2. **版本不可逆与降级保护**：只允许顺序追加新版本（v2、v3…），**严禁修改已发布版本的 SQL**；若磁盘版本高于当前二进制，内核返回 `store.ErrModuleSchemaTooNew` 防止旧程序写坏新库。
3. **缓存表与主表分离（v0.5.2 `CacheUpSQL`）**：

```go
func (m *Module) Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `CREATE TABLE IF NOT EXISTS reader_articles (
				id TEXT PRIMARY KEY,
				url TEXT NOT NULL,
				title TEXT NOT NULL,
				updated_at TEXT NOT NULL
			);`,
			// 可再生、不同步的缓存表：宿主启用 store.WithCacheDB 时在 cache.db 执行，否则在主库执行。
			// 因为独立 cache.db 会先于 UpSQL 单独提交，CacheUpSQL 必须可重复执行（IF NOT EXISTS / IF EXISTS）！
			CacheUpSQL: `CREATE TABLE IF NOT EXISTS reader_ai_cache (
				article_id TEXT NOT NULL,
				kind TEXT NOT NULL,
				content_hash TEXT NOT NULL,
				result TEXT NOT NULL,
				PRIMARY KEY (article_id, kind, content_hash)
			);`,
		},
	}
}
```

---

## 3. Tier 2 零 DDL 同步集合与加密 Blob

### 3.1 前端 / 插件直连集合（`ctx.collection(name)`）

无需编写任何 Go 路由或 SQL 迁移，即可获得带索引、全文检索（FTS5）、字段级 HLC 冲突合并与加密敏感字段的同步存储：

```ts
const snippets = ctx.collection<{ title: string; code: string; lang: string }>('snippets')

// 写入：支持 2 个字符串索引 + 1 个数值索引 + FTS5 全文检索字段 + 写密字段（secrets 永不回读明文）
await snippets.put('snip-1', { title: 'Go HTTP', code: '...', lang: 'go' }, {
  idxStr1: 'go',
  searchText: 'Go HTTP server template',
  secrets: { webhook_secret: 's3cr3t' }, // 仅在 sync_credentials 开启时加密同步
  // localOnly: true,                    // 若仅存本机不同步可设为 true
})

// 局部更新：仅变更的顶层字段推进 HLC 时钟，降低多端合并冲突
await snippets.patch('snip-1', { title: 'Go HTTP Server' })

// 查询（支持索引过滤、数值区间、FTS5 全文检索与排序分页）
const { items, total } = await snippets.list({ idxStr1: 'go', q: 'HTTP', orderBy: 'updated_desc', limit: 20 })
```

### 3.2 内容寻址加密 Blob（`ctx.blobs` 与 `h.BlobChannel`）

- **前端上传与访问**：`const { sha256, url } = await ctx.blobs.put(file, file.type)`，访问时用 `ctx.blobs.url(sha256)`（走 `/api/blobs/v1/*`）。
- **后端直接操作同步桶加密通道**：调用 `h.BlobChannel(ctx, "")` 获取 `*syncer.SealedBlobStore`（建议先用无网络开销的 `h.BlobChannelHint("")` 检查是否具备同步条件，避免无谓报错）。

---

## 4. 接入多端 E2EE 同步（`syncer`）

每当你新增一个业务模块、新增 SQLite 表/字段、或新增持久化设置项时，**必须在设计阶段显式完成「同步归属三选一」**：
1. **纳入现有同步模块**（或通过 `syncer.PrefProvider` 搭车共享 `preferences` 模块）；
2. **新增独立同步模块**（实现 `syncer.Provider` + `syncer.MetaProvider`）；
3. **明确排除（不同步）**：本机绑定路径、运行态探活指标、可再生缓存（`CacheUpSQL` / 内存缓存）、本机服务进程状态、活动流水、本机私钥与 API Tokens——**务必在代码注释或文档中注明排除原因**。

### 4.1 注册独立同步模块（`syncer.Provider` + `syncer.MetaProvider`）

实现这两个接口后，`App.Register` 会自动收集同步适配器、展示顺序、优先级、默认勾选状态和远端合并后的 SSE 刷新事件，无需在 `main.go` 逐一硬编码登记：

```go
func (m *Module) SyncAdapter() syncer.Adapter { return m.syncAdapter }

func (m *Module) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{
		ID:             "memo",
		Title:          "随手记",
		Order:          40,    // 设置页展示顺序
		Priority:       50,    // 同步/恢复顺序（数值越小越先执行；被依赖的凭据类模块优先级应更小）
		DefaultEnabled: true,  // 新设备无配置时默认勾选
		PerMachine:     false, // true 表示作用于本机的配置（新设备默认不勾选）
		BlobChannel:    false, // true 表示拥有独立 blobs/<module>/<sha256> 通道
	}
}

// 远端变更合并成功后，内核通过 PublishSyncRefresh 自动向前端广播以下刷新事件
func (m *Module) SyncRefreshEvents() []syncer.RefreshEvent {
	return []syncer.RefreshEvent{
		{Type: "memo.changed", Summary: "随手记已从云端同步更新"},
	}
}
```

### 4.2 搭车共享 `preferences` 模块（`syncer.PrefProvider`）

如果模块只有少量轻量便携配置（例如用户阅读偏好、显示选项），无需单开同步适配器，只需实现 `syncer.PrefProvider` 返回 `[]syncer.PrefEntitySpec`，`App.Register` 会自动把它挂入内置的 `PreferencesAdapter`。

### 4.3 高级可选接口

- **`syncer.ConflictResolver`**：接入冲突中心，让用户二选一（保留本机 / 采用远端 / 删除）后写回并继续同步。
- **`syncer.ConflictCopyDiscarder`**：支持清理已生成的冲突副本（`ApplyResult.Conflict.CopyID`）。
- **`syncer.PendingPreviewer`**：适用于影响本机运行的敏感配置（如本机代理/隧道规则），远端拉取后不直接覆盖本机，而是暂存到 `/api/sync/pending/{module}` 等待用户预览确认后再应用（若预览期间本机变化返回 `syncer.ErrPendingPreviewStale`）。
- **`syncer.PartialDeleteGuard`**：适用于外部进程/单机专属实体，防止因进程临时离线导致同步引擎误判为本地删除。

---

## 5. 多端同步 8 条实战铁律（来自生产发行版踩坑总结）

任何实现 `syncer.Adapter` 的模块都必须逐条落实以下 8 条铁律，否则极易出现幽灵墓碑、无限同步死循环或凭据泄露：

1. **Outbox 写入钩子与 EntityID 完全一致**
   - 所有**本地用户发起的写操作**（增、改、删、排序、开关、批量更新）都必须调用 `st.RecordSyncChange(module, entityType, entityID, deleted)`。
   - 传入的 `entityID` 必须与 `ExportAll` / `ExportEntity` / `sync_state` 使用的 `EntityID` **完全一致**；**禁止使用 SQLite 自增整型 ID**，应使用稳定 UUID 或 `store.SyncDeterministicUUID5(parts...)` 自然键，否则会导致 `local_dirty` 失效或产生幽灵墓碑。
2. **严格防回环（No Re-Emit，二次同步必须 0 字节）**
   - 供同步引擎回放调用的 `SyncUpsert*` / `SyncDelete*` / `SyncSave*` 路径**严禁调用 `RecordSyncChange`**，否则两台设备会陷入无限乒乓上传死循环。
   - 导出的 JSON payload 必须做规范化（剔除运行态/本机字段，时间戳统一截断到秒精度 `UTC().Truncate(time.Second)`），保证同步收敛后二次导出哈希完全一致、二次同步上传 **0 字节**。
3. **跨模块弱引用与级联删除安全**
   - 禁止建立跨模块 SQLite 硬外键；业务层校验跨模块引用时，仅在新建或修改引用目标时检查（`old == nil || newID != old.ID`），允许保留远端先行到达的悬空 ID。
   - 谨慎评估 `ON DELETE CASCADE`，防止主表同步删除时误删本机未同步表的关联数据。
4. **凭据与本机路径隔离**
   - 密码、私钥、Token 等敏感字段必须受 `opts.IncludeCredentials`（对应 `sync_credentials` 开关）控制：关闭时导出必须剔除敏感字段，且远端合入时必须保留本机已有凭据不被空值覆盖。
   - 涉及本机目录路径时做 `~/` 归一化或提供独立的不同步本机覆写表，**严禁自动读取并上传 `~/.ssh/` 等本机磁盘私钥文件**。
5. **离线并发与确定性收敛**
   - `ApplyRemote` 遇到 `base != nil && base.LocalDirty` 时，不得仅因远端 HLC 大于旧 `base.BaseHLC` 就盲目覆盖本机尚未推送的新改动；含子集合或独立状态字段的实体应优先按字段/子项合并，合并结果需要再推出时置 `ApplyResult.NeedsPush = true`。
   - 周期性自动生成类实体或冲突副本应使用确定性 ID（`SyncDeterministicUUID5`），避免双端离线各生成一份重复记录。
6. **快照与整机备份完整往返**
   - 完整实现 `ExportAll`、`ExportEntity`、`ApplyRemote` 与 `RestoreSnapshot`，确保模块时间点回滚与整机按模块恢复都能无损还原（含子表、标签与关联项）。
   - 注意单实体未压缩体积上限为 `syncer.MaxEntityPayloadBytes`（2 MiB），超大数据体应拆到 Blob 通道。
7. **实时刷新（SSE）与设置页文案同步**
   - 在 `SyncRefreshEvents()` 中声明刷新事件并在前端页面通过 `useLiveEvent` / `ctx.events.subscribe` 监听刷新；同步引擎本身只上报通用 `Notice`，不硬编码业务模块名。
   - 若发行版使用了 `@workbench/shell/settings` 的 `SyncSettingsPane`，同步在 `SYNC_MODULE_COPY` 中补齐新模块的「包含同步 / 排除不同步」说明文案。
8. **双设备合规回归测试（强制）**
   - 为每个同步适配器编写基于 `synctest.VerifyAdapter` 的双设备回归测试（见 [08. 测试与发行版实践](./08-testing-and-distribution.md)），覆盖双向增删改、离线冲突、0 字节防回环、凭据开关与快照恢复。
