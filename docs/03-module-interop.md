# 03. 模块声明与互相接入

Workbench v0.5 的核心架构铁律是：**任何业务模块都不得直接 `import` 另一个业务模块的实现代码，宿主 `main.go` 也不手写模块间胶水。** 所有跨模块协作均通过声明式契约完成：

- **后端 Go 协作（4 种原语）**：一对一 `broker.Capability[Req, Res]`、一对多 `broker.ExtensionPoint[Req, Res]`、异步事件 `events.Bus`、拓扑校验 `App.ValidateTopology()`。
- **前端 React/TS 协作（3 种原语）**：`ctx.capabilities`（含前端 UI 弹窗委派 + 后端能力直调）、6 类声明式容器插槽 `ctx.slots`、宿主级根挂载弹窗 `ctx.ui.openModal` / `openDrawer`。

---

## 1. 后端模块声明（Manifest v2）

实现 `module.Describer` 返回 `module.Manifest`（经 `GET /api/modules` 暴露给前端与拓扑面板）：

```go
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "notes",
		Title:           "笔记",
		Kind:            module.KindBuiltin, // builtin | plugin | connector | system
		Icon:            "notebook-pen",
		MobileReady:     true,
		Page:            &module.PageSpec{Title: "笔记", Icon: "notebook-pen", Group: "knowledge"},
		HomeBlocks: []module.HomeBlockSpec{
			{ID: "notes-recent", Title: "最近笔记", Priority: 20, DefaultSpan: 6},
		},
		// 声明本模块对外提供的能力（命名必须匹配 <module>.<action>.v<N>）
		Capabilities: []module.CapabilitySpec{
			{
				ID:              "notes.create.v1",
				Title:           "创建笔记",
				Effect:          "write",        // "read" | "write" | "privileged"
				Visibility:      "public",       // "public" | "compiled_only"
				RequiredHostCap: "",             // 可选：要求宿主具备特定能力（如 "exec"）
			},
		},
		// 声明本模块消费的上游能力（Optional: false 时拓扑校验强制存在）
		Consumes: []module.ConsumedCapability{
			{ID: "ai.chat.v1", Optional: true},
		},
		// 声明本模块开放的一对多聚合扩展点
		ExtensionPoints: []module.ExtensionPointSpec{
			{ID: "notes.reference_sources.v1", Title: "笔记引用来源"},
		},
		// 声明本模块发布的事件与订阅的事件
		Emits: []module.EventSpec{
			{Type: "notes.changed", Title: "笔记变更"},
		},
		Subscribes: []string{"schedule.changed"},
		// 可选：声明 Schema 驱动设置项，内核自动在设置中心渲染
		SettingsSchema: []module.SettingField{
			{Key: "default_folder", Type: "text", Label: "默认目录", Default: "Inbox"},
		},
	}
}
```

---

## 2. 后端一对一能力调用：`broker.Capability[Req, Res]`

### 2.1 契约叶包模式（Leaf Contract Package）

为了做到「零实现耦合 + 编译期类型安全」，能力提供方在其目录下建一个**仅含请求/响应结构与 `broker.Cap` 描述符的叶包**（不依赖 `store` 或业务逻辑）：

```go
// modules/notes/contract/contract.go
package contract

import "github.com/tp-life/workbench/broker"

type CreateNoteReq struct {
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Tags    []string `json:"tags,omitempty"`
}

type CreateNoteRes struct {
	ID string `json:"id"`
}

// 命名规范：^[a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*$
// 且前缀必须等于提供方模块 ID（或其 FeatureBinder 父模块 ID）
var CreateNoteV1 = broker.Cap[CreateNoteReq, CreateNoteRes]("notes.create.v1")
```

### 2.2 提供方注册（`Provide`）

在提供方模块的 `Register(h host.Context)` 中注册处理器：

```go
func (m *Module) Register(h host.Context) error {
	m.broker = h.Broker()
	return contract.CreateNoteV1.Provide(
		h.Broker(),
		h.ModuleID(),
		module.CapabilitySpec{
			Title:      "创建笔记",
			Effect:     "write",
			Visibility: "public",
		},
		func(ctx context.Context, caller broker.Caller, req contract.CreateNoteReq) (contract.CreateNoteRes, error) {
			id, err := m.createNote(ctx, req)
			return contract.CreateNoteRes{ID: id}, err
		},
	)
}
```

> **零拷贝快路径**：当调用方同为已编译 Go 模块且经 `Invoke` 调用时，内核直接走进程内 `localHandler` 传递强类型 `Req`/`Res`（无 JSON 编解码）；当调用方是前端、ESM 插件或外部连接器（走 `POST /api/broker/v1/call`）时，内核自动完成 JSON 反序列化与权限检查。

### 2.3 消费方调用与优雅降级（`Available` / `Invoke` / `InvokeVoid`）

消费方只导入 `modules/notes/contract`，在 `Register` 中声明消费关系，在运行时检查可用性或调用：

```go
// 1. 可选：在 Register 中声明拓扑依赖（顺序无关，与 Manifest.Consumes 等效）
contract.CreateNoteV1.Consume(h.Broker(), h.ModuleID())

// 2. 运行前探测（当提供方未注册、被开关关闭或宿主能力不满足时返回 false）
if contract.CreateNoteV1.Available(m.broker) {
	res, err := contract.CreateNoteV1.Invoke(ctx, m.broker, m.ID(), contract.CreateNoteReq{
		Title:   "文章摘录",
		Content: markdown,
	})
	if broker.IsUnavailable(err) {
		// 优雅降级：提供方刚好被关闭，不视为系统故障
		return nil
	}
	if err != nil {
		return err
	}
	_ = res.ID
}

// 若无需返回值，可用 broker.InvokeVoid(ctx, m.broker, m.ID(), "notes.ping.v1", req)
```

### 2.4 Broker 的 4 道安全门与熔断保护

每一次能力调用都自动经过 Broker 防护（[broker/broker.go](../broker/broker.go)）：
1. **Gate 1（开关检查）**：调用方与提供方模块均必须处于开启状态，否则返回 `broker.ErrCapabilityUnavailable`（包装 `module.ErrModuleDisabled`）。
2. **Gate 2（可见性检查）**：`Visibility: "compiled_only"` 拒绝前端插件与外部连接器，返回 `broker.ErrCapabilityDenied`。
3. **Gate 3（非编译调用方授权）**：插件或连接器必须在清单 `permissions` 中显式声明 `cap:<capability_id>`。
4. **Gate 4（特权与宿主能力）**：`Effect: "privileged"` 或声明了 `RequiredHostCap` 时，校验当前运行环境（如 `server` 模式禁止 `exec`）。
5. **环路、超时与 Panic 隔离**：调用深度上限 `broker.MaxCallDepth = 4`（防循环返回 `broker.ErrCapabilityCycle`），默认超时 10s（上限 45s，超时返回 `broker.ErrCapabilityTimeout`），处理器 panic 被捕获并转为 error，同时记录调用遥测（`GET /api/broker/v1/topology`）。

---

## 3. 后端一对多聚合：`broker.ExtensionPoint[Req, Res]`

当一个宿主模块需要聚合**多个不特定模块**的数据时（例如：日程模块汇总来自项目、习惯、订阅源的日历事件；全局搜索聚合各模块结果），使用 `broker.ExtensionPoint`（[broker/extension.go](../broker/extension.go)）：

```go
// 1. 契约叶包（modules/schedule/contract/contract.go）
package contract

import "github.com/tp-life/workbench/broker"

type CalendarQuery struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type CalendarItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Start string `json:"start"`
}

var CalendarSourcesV1 = broker.Ext[CalendarQuery, []CalendarItem]("schedule.calendar_sources.v1")
```

```go
// 2. 拥有方（schedule 模块）声明扩展点并收集结果
_ = contract.CalendarSourcesV1.Declare(h.Broker(), h.ModuleID(), broker.ExtensionSpec{
	Title: "外部日历来源",
})

// 收集时：并行调用所有已启用的贡献方，单方超时或 panic 互不影响，结果按 ContributorID 排序
results, err := contract.CalendarSourcesV1.Collect(ctx, m.broker, m.ID(), contract.CalendarQuery{From: from, To: to})
if err == nil {
	for _, r := range results {
		if r.Err != nil {
			continue // 单个贡献方失败可单独忽略/记录，不拖垮整体
		}
		allItems = append(allItems, r.Value...)
	}
}
```

```go
// 3. 任意贡献方（如 projects 模块）在 Register 中挂载，无需 schedule 知道它的存在
_ = contract.CalendarSourcesV1.Contribute(h.Broker(), h.ModuleID(),
	func(ctx context.Context, _ broker.Caller, q contract.CalendarQuery) ([]contract.CalendarItem, error) {
		return m.listMilestoneEvents(ctx, q.From, q.To)
	},
)
```

---

## 4. 后端事件总线与前后端实时联动（`events.Bus`）

事件用于**解耦广播**（如数据变更通知、后台同步完成刷新、跨模块联动）：

```go
// 发布事件（事件类型命名必须匹配 ^[a-z0-9][a-z0-9-]*(\.[a-z0-9_-]+)+$）
m.bus.Publish(events.Event{
	Type:    "memo.changed",
	Source:  m.ID(),
	Summary: "新增一条便签",
	Payload: map[string]any{"id": id},
})

// 后端订阅（在 Register 中订阅，Close 时调用返回的取消函数）
unsub := h.Bus().Subscribe(func(ev events.Event) {
	if ev.Type == "notes.changed" {
		// 异步响应其他模块变更
	}
})
```

后端发布的事件会自动通过 `GET /api/events/stream`（支持 `Last-Event-ID` 断线重放）推送给前端；前端通过 `ctx.events.subscribe(...)` 或 `@workbench/shell` 的 `useLiveEvent(...)` 订阅。

### 拓扑自检（`App.ValidateTopology()`）

在宿主集成测试中调用 `issues := app.ValidateTopology()`，可一次性抓出以下跨模块声明错误：
- 非法的能力 ID / 越权命名空间（模块 A 注册了以 `b.` 开头的能力）；
- `Consumes` 中 `Optional: false` 的必需能力无人提供；
- 订阅了已注册模块的某个事件，但该模块未在 `Emits` 中声明（订阅未注册模块的事件会被视为合法休眠）；
- 悬空的扩展点贡献（贡献了无人声明的 `ExtensionPoint`）。

---

## 5. 前端模块声明与 `WorkbenchModuleContext` v2

### 5.1 元数据与主实现分离（防止打包膨胀）

务必将 `WorkbenchModuleMeta` 与页面/逻辑拆分：

```ts
// modules/notes/meta.ts —— 极轻量，供侧栏、命令面板和路由表在首屏直接读取
import type { WorkbenchModuleMeta } from '@workbench/sdk'
import { NotebookPen } from 'lucide-react'

export const notesMeta: WorkbenchModuleMeta = {
  id: 'notes',
  title: '笔记',
  subtitle: '双链知识库与文档编辑',
  iconComponent: NotebookPen,
  group: '知识',
  isNew: false,
  // mergedInto: 'projects', // 若该模块被合入另一模块页面，Shell 会自动把路由重定向到目标模块
}
```

```ts
// modules/notes/index.ts —— 完整声明，Page 用 lazyPage 代码分割，setup 仅放轻量注册
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { notesMeta } from './meta'
import { setupNotes } from './setup'

export const notesModule: WorkbenchModuleUI = {
  ...notesMeta,
  fullBleed: true,                         // 页面使用 ModuleSidebarLayout/ShellLayout 自管布局
  activationEvents: ['onStartup'],         // 默认按需 onPage:<id>；需全局提供能力/插槽时配 onStartup
  setup: setupNotes,                       // 模块启用时执行一次，返回清理函数
  lazyPage: () => import('./NotesModule'), // 首次访问才加载 chunk，之后保活
  homeBlocks: [/* 与后端 HomeBlocks() ID 一致 */],
  searchProviders: [/* 无需先打开页面即可参与 ⌘K 全局搜索 */],
}
```

> **重要模式（来自生产发行版经验）**：即使某个子模块没有独立主页面（例如仅向其他模块贡献 Slot 面板或后台能力），也可以在 `modules` 列表中注册仅含 `{ id, title, setup }` 的声明项，以便内核在模块开关变化时自动执行与清理其 `setup(ctx)`。

### 5.2 `WorkbenchModuleContext` v2 能力全览

`setup(ctx)` 与 `Page({ ctx })` 均接收同一个强类型上下文（[packages/sdk/src/index.ts](../packages/sdk/src/index.ts)）：

| 属性 | 核心方法 | 说明 |
| --- | --- | --- |
| `ctx.capabilities` | `provide`, `isAvailable`, `onAvailabilityChange`, `call`, `getTopology`, `refreshTopology` | 统一前端本地能力与后端 Go 能力（`/api/broker/v1/call`），支持懒唤醒 `onCapability:<id>` 插件 |
| `ctx.slots` | `declareSlot`, `getSlot`, `contributeAction`, `contributeCard`, `contributeSlash`, `contributeBlock`, `contributePanel`, `get*`, `subscribe` | 6 类声明式跨模块插槽总线 |
| `ctx.ui` | `toast`, `confirm`, `openModal`, `openDrawer`, `openSettings`, `openPalette` | 宿主根级交互弹窗、抽屉与全局入口 |
| `ctx.events` | `subscribe(cb)` | 订阅后端 SSE 实时事件流 |
| `ctx.features` | `enabled(id)`, `allows(cap)`, `subscribe(cb)` | 本机模块开关与宿主能力探测 |
| `ctx.commands` | `register(items)` | 动态注册 ⌘K 命令面板条目 |
| `ctx.search` | `register(provider)` | 动态注册 ⌘K 异步搜索源 |
| `ctx.settings` | `onChanged(cb)`, `emitChanged(scope)` | 跨模块设置变更广播（如 `'ai'`、`'preferences'`） |
| `ctx.route` / `ctx.navigate` | `current()`, `subscribe(cb)`, `navigate(target)` | 路由读写与跨模块跳转（支持 `tab`、`ref`） |
| `ctx.collection(name)` / `ctx.blobs` | `list`, `get`, `put`, `patch`, `remove` / `put`, `url` | Tier 2 多端同步集合与内容寻址加密 Blob |
| `ctx.media` | `playMain`, `playAmbient`, `playSfx`, `setAutoDuck`, ... | 全局三通道音频服务 |
| `ctx.apiFetch` | `apiFetch<T>(path, init)` | 自动携带宿主认证与错误处理的 API 请求客户端 |

---

## 6. 前端模块互调：Level-3 UI 能力委派与根级弹窗

当模块 B 想唤起模块 A 的复杂表单弹窗（例如在日程或笔记中点击「新建项目任务」），**不要直接 `import` 模块 A 的弹窗组件**，而是采用 **UI 能力委派 + `ctx.ui.openModal`**：

```tsx
// 提供方（projects/setup.ts）
export function setupProjects(ctx: WorkbenchModuleContext) {
  return ctx.capabilities.provide<{ defaultTitle?: string }, { saved: boolean; id?: string } | null>(
    'projects.open_task_editor.v1',
    (input) =>
      new Promise((resolve) => {
        let settled = false
        const finish = (val: { saved: boolean; id?: string } | null) => {
          if (settled) return
          settled = true
          resolve(val)
        }
        const close = ctx.ui.openModal({
          title: '新建任务',
          width: 560,
          // 若已有自带框架的复杂弹窗组件，可设 chromeless: true 仅借用宿主根挂载点
          onClose: () => finish(null),
          render: ({ close: dismiss }) => (
            <LazyTaskForm
              defaultTitle={input?.defaultTitle}
              onSaved={(id) => {
                finish({ saved: true, id })
                dismiss()
              }}
              onCancel={dismiss}
            />
          ),
        })
        void close
      }),
  )
}
```

```tsx
// 消费方（任意其他模块组件内）
import { useCapabilityAvailable } from '@workbench/shell'

function NoteToolbar({ ctx, title }: { ctx: WorkbenchModuleContext; title: string }) {
  const canCreateTask = useCapabilityAvailable('projects.open_task_editor.v1', ctx)
  if (!canCreateTask) return null // 提供方关闭或未安装时自动隐身

  return (
    <button
      type="button"
      className="ui-btn ui-btn-sm"
      onClick={async () => {
        const res = await ctx.capabilities.call('projects.open_task_editor.v1', { defaultTitle: title })
        if (res?.saved) ctx.ui.toast({ tone: 'ok', message: '已创建关联任务' })
      }}
    >
      转为任务
    </button>
  )
}
```

---

## 7. 前端 6 类声明式容器插槽（Declarative Slots）

容器模块（如笔记编辑器、文章阅读器、项目详情页）通过 `ctx.slots.declareSlot(...)` 开放插槽并渲染所有已启用贡献者的内容，**永远不在代码里写死贡献者名称**。

| SlotKind | 注册方法 | 容器消费组件 / Hook | 典型场景 |
| --- | --- | --- | --- |
| `'action'` | `ctx.slots.contributeAction` | `<SlotActionBar slot="..." payload={...} />` / `useSlotActions` | 文章顶部工具栏注入「存为笔记」「加入日程」等按钮（复用宿主 `ui-btn` 样式，不注入异构 DOM） |
| `'selection-action'` | `ctx.slots.contributeAction` | `useSlotActions`（配合 `useSelectionToolbar`） | 划词浮条动作（翻译、解释、摘录到某模块） |
| `'card'` | `ctx.slots.contributeCard` | `<SlotCardHost slot="..." payload={...} />` | 侧栏挂载 ShadowRoot 隔离卡片（兼容 SDK 卡片与 ESM 插件卡片） |
| `'slash-command'` | `ctx.slots.contributeSlash` | `useSlotSlashItems(slotId, meta)` | 富文本 `/` 斜杠菜单命令，通过 `CommandInsertContext` 插入 Markdown、块或弹窗 |
| `'block'` | `ctx.slots.contributeBlock` | `useSlotBlocks(slotId)` | 文档内嵌可编辑内容块（如图表、任务卡片、行情快照），**支持模块关闭时原样保真不丢数据** |
| `'panel'` | `ctx.slots.contributePanel` | `<SlotPanels slot="..." payload={...} wrap={...} />` / `useSlotPanels` | 在目标模块页面内按 `order` 顺序渲染共享样式的 React 区块（内置 ErrorBoundary + Suspense 隔离） |

### 示例 1：贡献动作与面板（`setup(ctx)`）

```tsx
export function setupSchedule(ctx: WorkbenchModuleContext) {
  const cleanups = [
    // 向阅读器工具栏注入动作按钮
    ctx.slots.contributeAction<{ title: string; url: string }>({
      id: 'add-todo',
      contributorId: 'schedule',
      target: 'reader.article.actions',
      label: '加到待办',
      icon: 'sparkles',
      when: (p) => Boolean(p?.title),
      run: async (payload, myCtx) => {
        await myCtx.apiFetch('/api/schedule/todos', {
          method: 'POST',
          body: JSON.stringify({ title: `阅读：${payload.title}` }),
        })
        myCtx.ui.toast({ tone: 'ok', message: '已加入待办清单' })
      },
    }),

    // 向项目详情页注入日程关联面板
    ctx.slots.contributePanel<{ projectId: string }>({
      id: 'project-schedule-panel',
      contributorId: 'schedule',
      target: 'projects.detail.panels',
      title: '相关日程',
      order: 20,
      when: (p) => Boolean(p?.projectId),
      render: ({ payload, ctx: myCtx }) => <ProjectScheduleSection projectId={payload.projectId} ctx={myCtx} />,
    }),
  ]

  return () => cleanups.forEach((fn) => fn())
}
```

### 示例 2：容器渲染插槽（自动响应开关切换与 `onSlot:` 插件唤醒）

```tsx
import { SlotActionBar, SlotCardHost, SlotPanels } from '@workbench/shell'

function ProjectDetailPage({ projectId }: { projectId: string }) {
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h1>项目详情</h1>
        {/* 壳内使用时无需传 ctx，会自动接通 Shell Broker 并唤醒 onSlot: 插件 */}
        <SlotActionBar slot="projects.detail.actions" payload={{ projectId }} iconOnly />
      </div>

      {/* 渲染所有贡献给此页面的 React 面板（内置异常边界） */}
      <SlotPanels
        slot="projects.detail.panels"
        payload={{ projectId }}
        wrap={(panel, body) => (
          <section className="ui-card p-4">
            <h3 className="mb-2 text-sm font-semibold">{panel.title}</h3>
            {body}
          </section>
        )}
      />

      {/* 渲染 ShadowRoot 隔离的扩展卡片 */}
      <SlotCardHost slot="projects.detail.sidebar" payload={{ projectId }} />
    </div>
  )
}
```

### Block Slot 内容保真铁律

实现 `BlockSlotContribution` 时必须同时提供 `dataAttr`、`parseAttrs`、`serializeAttrs`、`serializeMarkdown`、`render`（可选 `fallbackText` 与 `removal` 删除后二次确认提示）。**容器模块必须遵守字节级保真契约**：当某个块的贡献模块被关闭或卸载时，容器必须原样保留该 HTML 元素的 `dataAttr` 与原始属性字符串并渲染 `fallbackText` 占位，**严禁清洗或丢弃未知块**，确保重新开启模块后用户文档毫发无损。
