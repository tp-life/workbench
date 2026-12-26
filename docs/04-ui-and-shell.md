# 04. UI 组件库与 Shell 能力使用

Workbench 前端由三个分层包组成：
- **`@workbench/sdk`**：纯 TypeScript 契约与类型（无 UI 渲染依赖）。
- **`@workbench/ui`**：与业务无关的组件套件、动效 Hooks、Tailwind v4 Design Tokens，以及按需引入的 `markdown` / `datetime` 子入口。
- **`@workbench/shell`**：完整的工作台壳（响应式侧栏、首页工作台、⌘K、通知与任务托盘、设置中心、媒体 Dock、插件与连接器中心）。

---

## 1. Design Tokens 与 Tailwind CSS v4 样式约定

在业务前端的样式入口引入 `@workbench/ui/tokens.css`（置于 `@import "tailwindcss";` 之后）：

```css
@import "tailwindcss";
@import "@workbench/ui/tokens.css";
```

### 核心语义变量（自动适配亮色 & `:root[data-theme="dark"]` 暗色）

| 分类 | Tailwind 类 / CSS 变量 | 用途 |
| --- | --- | --- |
| 层级表面 | `bg-page` / `bg-canvas` / `bg-surface` / `bg-surface-sunken` / `bg-surface-strong` | 页面底色 → 卡片主面 → 柔和区块 → 凹槽/分段控件底 → 悬浮高亮 |
| 文字层次 | `text-ink` / `text-body` / `text-muted` / `text-muted-soft` | 标题主字 → 正文 → 次要说明 → 弱占位符 |
| 边框分隔 | `border-hairline` / `border-hairline-soft` / `border-hairline-strong` | 标准 1px 细线 / 极浅分隔线 / 强调边框 |
| 品牌主色 | `bg-primary` / `text-primary` / `bg-primary-soft` / `text-on-primary` | 由 `BrandConfig.PrimaryColor` 自动覆盖 `--color-primary` 与 `--color-primary-soft` |
| 状态语义 | `tone-ok` / `tone-warn` / `tone-error` / `tone-info` / `tone-muted`（各含 `-soft`、`-bright`、`-line`） | 统一状态徽章、进度条、提示条、告警卡片 |
| 动效变量 | `--ease-spring`、`--ease-spring-snappy`、`--duration-{fast,base,slow,slower}` | 轻快微弹动效体系 |

### 高频复用 `ui-*` 工具类

无需重复拼写冗长 Tailwind 类，直接使用内置组件类：
- **按钮**：`ui-btn`、`ui-btn-primary`、`ui-btn-danger`、`ui-btn-ghost`、`ui-btn-sm`、`ui-btn-lg`、`ui-icon-btn`
- **表单**：`ui-input`、`ui-textarea`、`ui-label`
- **容器与动效**：`ui-card`、`ui-card-link`、`ui-figure`（等宽数字指标）、`ui-skeleton`、`ui-live-dot`、`ui-pop`、`ui-glass`、`ui-glass-menu`

---

## 2. `@workbench/ui` 分类组件与核心 Props 速查

### 2.1 页面布局与数据展示

| 组件 | 核心 Props | 典型用法 |
| --- | --- | --- |
| `Page` | `children` | 标准页面垂直间距容器（`space-y-4 sm:space-y-6`） |
| `PageHeader` | `title`, `description?`, `actions?`, `meta?` | 页面顶部标题栏 + 右侧主操作按钮区 |
| `Card` | `title?`, `description?`, `actions?`, `flush?`, `accent?: UIKitTone`, `onClick?` | 通用卡片；`flush` 去除内边距（适合放表格/列表），`accent` 渲染顶部状态色条 |
| `StatGrid` + `StatTile` | `cols?: 3\|4`, `label`, `value`, `unit?`, `hint?`, `tone?`, `icon?`, `spark?`, `meter?`, `onClick?` | KPI 指标网格，支持内嵌迷你趋势线（`Sparkline` + `useSamples`）或进度条（`MeterBar` / `MeterStat`） |
| `Widget` | `title`, `icon`, `iconTone?`, `href?`, `linkLabel?`, `meta?`, `actions?` | 首页工作台块标准容器（带 `@container` 容器查询与右上角「全部 ↗」入口） |
| `Pill` / `Tag` / `StatusDot` | `tone?: UIKitTone`, `dot?`, `label?` / `mono?` / `live?` | 状态胶囊、等宽代码标签、呼吸状态圆点 |
| `Toolbar` / `SearchField` / `Segmented` | `end?` / `value`, `onChange`, `placeholder` / `options: {value, label, count?}[]` | 顶部工具条、带图标搜索框、带弹性滑块指示器的分段切换器 |
| `EmptyState` / `Notice` | `icon?`, `title`, `description?`, `action?` / `tone?`, `icon?`, `action?` | 空状态引导卡、左侧色条横幅提示 |

### 2.2 表单、菜单与设置行

| 组件 | 核心 Props | 典型用法 |
| --- | --- | --- |
| `Field` | `label`, `hint?`, `children` | 标准表单字段包装（标签 + 输入框 + 辅助说明） |
| `Switch` | `checked`, `onChange`, `busy?`, `disabled?`, `label?` | 带微弹动画与加载态的开关 |
| `SettingRow` | `title`, `description?`, `children?` | 响应式设置项行（桌面端左右分布，移动端上下堆叠） |
| `PaneSaveBar` | `saving`, `onSave`, `disabled?`, `label?` | 吸底毛玻璃保存栏（适合表单型设置页） |
| `RowMenu` | `items: MenuEntry[]`, `size?: 'sm'\|'md'`, `icon?` | Portal 悬浮操作菜单（自动防视口溢出、支持 `danger`/`separator`/`checked`） |
| `EnvVarsEditor` | 配合 `parseEnvText` / `formatEnvText` | 环境变量键值对与 `.env` 文本双模式编辑器 |

### 2.3 弹窗、抽屉与无障碍安全保护

| 组件 / Hook | 核心 Props / 能力 | 关键特性 |
| --- | --- | --- |
| `Dialog` | `open?`, `title`, `description?`, `onClose`, `footer?`, `maxWidth?`, `wide?: boolean\|'xl'`, `mobileFullscreen?` | **内置 `useFormGuard`（未保存改动拦截确认）+ `useFocusTrap` + LIFO `useEscape` + 手机端全屏表单模式** |
| `Drawer` | 同类抽屉容器 | 侧边滑出详情/编辑抽屉 |
| `FullscreenComposer` | 自动追踪 `visualViewport` | 适配移动端软键盘的全屏编辑器 |
| `ModalShell` | 底层自定义模态壳 | 用于自定义无框弹窗 |
| `useEscape(open, onClose)` | LIFO Escape 栈 | 多层弹窗按 `Esc` 仅关闭最顶层，互不误伤 |
| `useFormGuard` / `UIConfirmProvider` | 表单脏检查 | 监听表单改动并在误点遮罩或 `Esc` 时弹出「放弃更改？」确认 |

### 2.4 动效与阅读划词工具栏

- **动效 Hooks**：`usePresence(open, exitMs)`（卸载前播放退出动画）、`useSlidingIndicator`、`useFlip`、`useEnterOnChange`、`useMediaQuery(MOBILE_QUERY | COMPACT_QUERY)`。
- **划词工具栏（`useSelectionToolbar` + `SELECTION_PROMPTS`）**：只需将 `attach` 绑定到正文容器 DOM，并传入动作列表，即可在鼠标划选或移动端长按选词时自动弹出工具栏（详见 [05. AI 全栈接入](./05-ai-integration.md) 与 `AICompanionPanel` 配合用法）。

### 2.5 按需子入口（保持主包精简）

为了避免不渲染 Markdown 的应用打入 `marked`/`DOMPurify`/`highlight.js`，以下能力以独立子入口导出（**请在懒加载 chunk 中 import**）：

- **`@workbench/ui/markdown`**：`renderMarkdown`（GFM + DOMPurify 清洗 + highlight.js 高亮）、`CODE_LANGUAGES`、`highlightCode`、`lowlight`、`CODE_THEMES`、`PROSE_THEMES`、`useCodeTheme`。
- **`@workbench/ui/datetime`**：零依赖本地日期算术与格式化、法定节假日/调休工具（`holidayOf`、`isWorkday`、`setHolidayDays`）、中文自然语言快速录入解析（`parseQuick`、`parseQuickTodo`）、重复规则文案（`REPEAT_LABEL`、`repeatText`、`todoDueLabel`、`whenLabel`）。

---

## 3. `@workbench/shell` 布局组件与全局 Hooks

### 3.1 模块内二级侧栏布局（`ModuleSidebarLayout`）

复杂模块声明 `fullBleed: true` 后，使用 `ModuleSidebarLayout` 与 `SidebarNav` 即可获得与 Shell 完全一致的响应式体验（桌面可拖拽侧栏宽度、< 1024px 悬浮抽屉、< 768px 移动端底部导航）：

```tsx
import { ModuleSidebarLayout, SidebarNav, ModuleFooterSettings } from '@workbench/shell'

export default function NotesModule({ activeTab, onSelectTab }: WorkbenchPageProps) {
  return (
    <ModuleSidebarLayout
      nav={
        <SidebarNav
          items={[
            { id: 'all', label: '全部笔记', badge: 42 },
            { id: 'starred', label: '星标' },
          ]}
          active={activeTab}
          onSelect={onSelectTab}
        />
      }
      footer={
        <ModuleFooterSettings label="笔记设置" title="笔记模块设置">
          {(close) => <NotesSettings onDone={close} />}
        </ModuleFooterSettings>
      }
    >
      {/* 主内容区 */}
    </ModuleSidebarLayout>
  )
}
```

### 3.2 高频 Shell Hooks 速查

| Hook / 函数 | 用途 |
| --- | --- |
| `useShellChrome()` | 弹出 toast（`notify`）、确认框（`confirm`）、打开设置（`openPanelSettings(tab, focus)`）、打开 ⌘K（`openPalette`）、读取 `mobileLayout`/`compactLayout` 与主题 |
| `useFeatures()` / `useCapability(cap)` / `useHostInfo()` | 响应式订阅 `/api/features`、宿主能力（如 `exec`）与宿主元信息 |
| `useLive()` / `useLiveEvent(cb)` / `useModuleSummary(id)` | 订阅全局 SSE 事件流与模块汇总状态 |
| `useSettingsChanged(scope, cb)` / `emitSettingsChanged(scope)` | 跨模块设置变更通知 |
| `useRegisterShellCommands(cmds)` / `useRegisterShellSearch(provider)` | 动态注册 ⌘K 命令与异步搜索源（**注意用 `useMemo`/`useCallback` 保持回调引用稳定，避免重渲染循环**） |
| `usePolling(fn, intervalMs, opts)` / `usePageVisible()` | 页面可见性感知轮询（切后台或 `active=false` 自动暂停） |
| `useAudioPlayer()` / `useAudioProgress()` / `useVideoPlayer()` / `useHostLater()` | 全局三通道音频/视频 Dock 与发行版「稍后看」列表 |
| `CapabilityUnavailable` / `CapabilityNotice` / `ModuleDisabled` | 当功能被关闭（409）或宿主环境不允许某能力（403，如 `server` 模式禁用本机执行）时的标准占位组件 |

---

## 4. 设置中心（`@workbench/shell/settings`）

设置中心本身通过 `SettingsCenterLazy` 独立拆包，路由格式为 `#settings/<tab>[/<focus>]`。内核内置面板全部从 `@workbench/shell/settings` 导出（**仅在懒加载设置页代码中 import，勿在主入口直接导入**）：

- `GeneralPane`（外观、主题、面板密码）
- `FeaturesPane`（本机功能模块开关）
- `SyncSettingsPane` + `SyncConflictDialog`（多端 E2EE 同步、冲突解决与备份恢复；支持通过 `SYNC_MODULE_COPY` 传入各模块的包含/排除文案，以及 `renderModuleExtra` 挂载模块专属同步选项）
- `AISettingsPane`（全局 LLM / ASR / TTS 配置、连通性测试与语音试听）
- `APITokensPane`（作用域 API 令牌管理）
- `ModuleDataPane` / `ModuleDataExplorer`（Tier 2 `module_records` 集合数据浏览器）
- `CapabilityBusPanel`（可视化查看 Broker 能力、扩展点、插槽与调用次数）
- `ModuleSchemaPane` / `ExtensionSettingsPane`（按后端 Manifest 的 `SettingsSchema` 自动生成表单）

---

## 5. 首页工作台块（`workspace`）：前后端双登记铁律

> **高发踩坑警示（来自生产发行版实战）**：首页布局（排序、拖入/拖出右侧栏、宽度 3/4/6/8/12 列、隐藏）由后端 `/api/workspace/layout` 统一合并落盘。后端 `Merge` **只保留后端首页目录认识的块 ID，未在后端登记的 ID 会在保存时被静默丢弃**——现象是编辑态下能拖动，一保存或刷新就打回原位。

因此，新增任何首页组件**必须前后端同时登记完全一致的块 ID**：

### 5.1 后端登记（推荐在模块内实现 `module.HomeContributor` 或写入 `Manifest.HomeBlocks`）

```go
func (m *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{
			ID:          "memo-recent", // 必须与前端 id 完全一致
			Title:       "最近便签",
			FeatureID:   "memo",        // 省略时默认取模块的 FeatureOf(m)
			Priority:    100,           // 数值越小默认越靠前，与前端保持一致
			DefaultSpan: 6,             // 仅允许 3 | 4 | 6 | 8 | 12
			DefaultSide: false,         // true 表示默认放在右侧栏
			Lead:        false,         // true 表示置顶引导块
		},
	}
}
```

如果发行版使用 `WithWorkspace` 自管显式目录，通过 `app.HomeCatalog(systemBlocks)` 自动汇总系统块与所有注册模块的 `HomeBlocks()`，无需在 `main.go` 手动抄写每个模块。

### 5.2 前端登记

- **使用 `createWorkbenchApp`**：直接在 `WorkbenchModuleUI.homeBlocks` 声明（`id`、`priority`、`defaultSpan`、`side`、`feature` 与后端对齐），内核会自动调用 `registerHomeBlock`。
- **使用 `createWorkbenchHost`**：在发行版的首页注册表（如 `homeRegistry.tsx`）中调用 `registerHomeBlock({...})` 注册块；置顶引导块通过 `configureShellHome({ leadBlock })` 配置。

### 5.3 验收清单

1. 编写自动化测试比对前后端所有首页块的 `ID`、默认排序 `Priority` 与所属 `FeatureID` 一致。
2. 手动进入首页编辑模式，依次执行：**拖动换位 → 拖入/拖出右侧栏 → 调整宽度 → 隐藏再恢复 → 保存并刷新页面**，确认布局完全持久保留。

---

## 6. 全局集成点：⌘K 命令面板、通知与媒体 Dock

- **⌘K 搜索与命令**：
  - 静态命令写入 `WorkbenchModuleUI.commands`；页面级动态命令用 `useRegisterShellCommands`（记得用 `useMemo` 稳定引用）。
  - 跨模块全局搜索在 `WorkbenchModuleUI.searchProviders` 中声明，用户未访问过该模块也能立即搜到其内容（输入满 2 个字符触发，传入 `AbortSignal` 自动取消过期请求）。
- **通知中心与任务托盘**：后端通过 `activity.Hub` 上报长任务进度与告警（`events.TypeTaskStarted`/`Progress`/`Finished`），前端壳自动在右上角渲染 `TaskTray` 与 `NotificationBell`。
- **全局三通道音频与视频 Dock**：
  - `main`：主音轨（播客/朗读/音频笔记），支持断点续播与倍速；
  - `ambient`：白噪音/专注环境音，内置离线 WebAudio 合成预设（`rain`、`brown`、`white`、`waves`、`focus-tone`），当主音轨发声时自动触发 **28% Auto-Ducking 闪避**；
  - `sfx`：短提示音（`chime`、`done`）。
  - 模块可通过 `ctx.media`（非 React/插件）或 `useAudioPlayer()` / `useVideoPlayer()` 操控，无需自建全局播放器。
