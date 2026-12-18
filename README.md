# StarterHub — 基于 Workbench Host Kernel 独立构建的样板应用

`StarterHub` 展示了外部开发者如何直接基于独立提取的主框架（`github.com/tp-life/dashbord/pkg/workbench` 与前端 `@workbench/{sdk,ui,shell}`），在不到 80 行 `main.go` 代码内打造一个完全独立品牌、独立数据目录与独立模块生态的桌面/自托管应用。

## 1. 同机多应用完全隔离验证

`StarterHub` 可以与原版 `dashbord` 在同一台电脑上同时运行，互不干扰：

| 隔离维度 | 原版 `dashbord` | 独立样板应用 `StarterHub` |
| --- | --- | --- |
| 应用标识 (`AppID`) | `dashbord` | `starter-hub` |
| 默认监听地址 | `127.0.0.1:9621` | `127.0.0.1:9627` |
| 数据目录与文件锁 | `~/.dashbord/` (`dashbord.lock`) | `~/.starter-hub/` (`starter-hub.lock`) |
| 数据库与主密钥 | `dashbord.db` + 独立 `master.key` | `starter-hub.db` + 独立 `master.key` |
| 环境变量前缀 | `DASHBORD_*` | `STARTER_HUB_*` |
| 会话 Cookie / Storage 前缀 | `dashbord_session` / `dashbord:` | `starter_hub_session` / `starter-hub:` |

## 2. 本样板涵盖的核心框架能力

1. **双层独立 SQLite 迁移**：
   - 宿主内核自动管理 `PRAGMA user_version` 系统表（`settings`、`activity`、`sync_changes`、`module_records`、`_module_schema_versions`）。
   - `modules/bookmarks` 实现 `module.Migrator` 接口，独立管理 `bookmarks_items` 表版本。
2. **Tier 2 免建表 HLC 同步集合**：
   - `modules/pomodoro` 无需编写任何 DDL，直接通过 `ctx.collection('sessions')` 读写宿主 `module_records` 表，天然支持字段级 HLC 合并与同步队列追踪。
3. **双向能力总线与强类型插槽（零模块硬耦合）**：
   - **能力开放与消费**：`bookmarks` 在内核 Broker 注册 `bookmarks.quick_save.v1`；`pomodoro` 无需 import `bookmarks` 包即可检测 `ctx.capabilities.isAvailable('bookmarks.quick_save.v1')` 并一键将专注复盘写入书签库。
   - **功能反向注入**：`bookmarks` 开放 `bookmarks.item.actions` 扩展插槽；`pomodoro` 向该插槽注入「送入专注电台」按钮。在统一设置中关闭「专注电台」模块后，书签列表上的注入按钮与跨模块调用均会自动优雅卸载，绝无白屏报错。
4. **宿主三轨播放器与顶层 UI 委托**：
   - `ctx.media` 支持 `main`（主音轨）、`ambient`（白噪音环境轨，主音轨播放时自动平滑压低至 28% Auto-Ducking）与 `sfx`（完成提示音）三轨并发。
   - `ctx.ui.confirm` / `ctx.ui.openDrawer` / `ctx.ui.toast` 统一在宿主顶层根节点渲染。

## 3. 快速运行方式

### 方式 A：Go SDK 编译构建（全功能）

在仓库根目录执行：

```bash
# 重新打包前端（仓库内已预置构建好的 dist 产物，可直接跳到下一步）
make build-workbench-web

# 编译并启动 StarterHub (http://127.0.0.1:9627)
make build-starter
./bin/starter-app
```

### 方式 B：零 Go 编译（纯配置发行版模式 `--distro`）

如果其他创作者不写 Go 代码，也可以直接使用纯净空壳二进制 `workbench-host` 加载声明式 `distro.example.json`：

```bash
make build-host
./bin/workbench-host --distro examples/starter-app/distro.example.json
# 自动以 ResearchDesk 品牌运行在 http://127.0.0.1:9628，使用 ~/.research-desk 独立数据目录
```
