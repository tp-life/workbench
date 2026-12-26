# 01. 快速上手（10 分钟跑通）

本篇带你用推荐的 **v0.5 标准模式**（后端 `host.Registrar` + `App.Register`，前端 `createWorkbenchApp`）从零搭建一个带数据库迁移、REST 接口、前端页面与首页块的最小 Workbench 应用。

> 仓库内还提供了完整的双模块可同步示例 [examples/starter-app](../examples/starter-app)（`bookmarks` + `pomodoro`），可直接运行 `cd examples/starter-app && go test ./...` 或 `make build-starter` 体验。注：`starter-app` 沿用了早期构造函数注入方式；**新建模块请遵循本文的 v0.5 `host.Registrar` 自注册模式**。

---

## 1. 推荐项目目录结构

```text
my-workbench/
├── go.mod
├── cmd/my-workbench/
│   └── main.go                 # 宿主装配：BrandConfig + App.Register + App.Run
├── modules/
│   └── memo/                   # 业务模块（前后端内聚或独立目录均可）
│       ├── contract/           # 跨模块契约叶包（无业务逻辑，仅放类型与 Capability 描述符）
│       │   └── contract.go
│       ├── module.go           # Go 模块实现（module.Module + host.Registrar + Migrator）
│       └── module_test.go      # moduletest 合规测试
├── web/
│   ├── package.json
│   ├── vite.config.ts
│   └── src/
│       ├── index.css           # Tailwind v4 + @workbench/ui/tokens.css
│       ├── main.tsx            # createWorkbenchApp 挂载入口
│       └── modules/memo/
│           ├── meta.ts         # 轻量元数据（独立文件，便于代码分割）
│           ├── index.ts        # WorkbenchModuleUI 声明（含 lazyPage / setup / homeBlocks）
│           └── MemoPage.tsx    # 业务页面组件（按需懒加载）
└── webui/
    └── embed.go                # embed.FS 嵌入 web/dist（用于单二进制发布）
```

---

## 2. 引入依赖

### Go 侧

```bash
go mod init my-workbench
go get github.com/tp-life/workbench@v0.5.2
go get github.com/go-chi/chi/v5

# 如需接入 Claude（Anthropic Messages API），再引入独立子模块：
go get github.com/tp-life/workbench/ai/anthropic@v0.2.0
```

### 前端侧

前端包可通过 **GitHub Release `.tgz`**（推荐用于独立发行版）或 **本地 pnpm workspace / `file:` 协议**（用于与 `workbench` 同仓联调）引入：

```jsonc
// web/package.json
{
  "dependencies": {
    "@workbench/sdk": "https://github.com/tp-life/workbench/releases/download/v0.5.1/workbench-sdk-0.5.1.tgz",
    "@workbench/ui": "https://github.com/tp-life/workbench/releases/download/v0.5.1/workbench-ui-0.5.1.tgz",
    "@workbench/shell": "https://github.com/tp-life/workbench/releases/download/v0.5.1/workbench-shell-0.5.1.tgz",
    "lucide-react": "^0.487.0",
    "react": "^19.1.0",
    "react-dom": "^19.1.0"
  },
  "devDependencies": {
    "@tailwindcss/vite": "^4.1.3",
    "@vitejs/plugin-react": "^4.4.1",
    "tailwindcss": "^4.1.3",
    "typescript": "~5.8.3",
    "vite": "^6.3.2"
  }
}
```

> 若使用 `@workbench/ui/markdown` 渲染 Markdown，还需在 `dependencies` 中安装 `marked`、`dompurify`、`highlight.js`、`lowlight`、`hast-util-to-html`（均为可选 peer dependency，不引入时不增加主包体积）。

---

## 3. 编写第一个 Go 业务模块

一个标准的 v0.5 模块实现以下小接口即可接入内核：
- `module.Module`（必需）：`ID()`、`Mount(r chi.Router)`、`Close()`
- `host.Registrar`（推荐）：`Register(h host.Context) error`，从 `host.Context` 按需取用 `Store`、`Broker`、`Bus`、`AI` 等服务
- `module.Migrator`（按需）：声明带 `<module_id>_` 前缀的 SQLite 迁移
- `module.Describer`（推荐）：声明 Manifest v2（含 `HomeBlocks`、`Capabilities`、`Emits` 等）

### 3.1 契约叶包（`modules/memo/contract/contract.go`）

```go
package contract

import "github.com/tp-life/workbench/broker"

type CreateReq struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type CreateRes struct {
	ID string `json:"id"`
}

// CreateV1 是类型安全的能力描述符：提供方与消费方共用，编译期保证入参/出参一致。
var CreateV1 = broker.Cap[CreateReq, CreateRes]("memo.create.v1")
```

### 3.2 模块本体（`modules/memo/module.go`）

```go
package memo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"

	"my-workbench/modules/memo/contract"
)

type Module struct {
	st  *store.Store
	bus *events.Bus
}

func New() *Module { return &Module{} }

func (m *Module) ID() string   { return "memo" }
func (m *Module) Close() error { return nil }

// Migrations 声明模块专属 SQLite 表（表名必须以 "memo_" 开头或等于 "memo"）。
func (m *Module) Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `CREATE TABLE IF NOT EXISTS memo_items (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL,
				body TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
		},
	}
}

// Register 由 App.Register 自动调用：获取内核服务并注册对外能力。
func (m *Module) Register(h host.Context) error {
	m.st = h.Store()
	m.bus = h.Bus()

	return contract.CreateV1.Provide(
		h.Broker(),
		h.ModuleID(),
		module.CapabilitySpec{
			Title:  "创建便签",
			Effect: "write",
		},
		func(ctx context.Context, _ broker.Caller, req contract.CreateReq) (contract.CreateRes, error) {
			id, err := m.create(ctx, req.Title, req.Body)
			return contract.CreateRes{ID: id}, err
		},
	)
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "memo",
		Title:           "随手记",
		Description:     "轻量级便签与灵感记录",
		Kind:            module.KindBuiltin,
		Icon:            "file-text",
		MobileReady:     true,
		Page:            &module.PageSpec{Title: "随手记", Icon: "file-text", Group: "workspace"},
		HomeBlocks: []module.HomeBlockSpec{
			{ID: "memo-recent", Title: "最近便签", Priority: 100, DefaultSpan: 6},
		},
		Capabilities: []module.CapabilitySpec{
			{ID: contract.CreateV1.ID, Title: "创建便签", Effect: "write"},
		},
		Emits: []module.EventSpec{
			{Type: "memo.changed", Title: "便签变更"},
		},
	}
}

// Mount 挂载在 /api 下（内核自动加挂认证、CSRF、Feature 开关门禁）。
func (m *Module) Mount(r chi.Router) {
	r.Get("/memo/items", m.handleList)
	r.Post("/memo/items", m.handleCreate)
}

func (m *Module) create(ctx context.Context, title, body string) (string, error) {
	id := uuid.NewString()
	_, err := m.st.DB().ExecContext(ctx, `INSERT INTO memo_items (id, title, body) VALUES (?, ?, ?)`, id, strings.TrimSpace(title), body)
	if err != nil {
		return "", err
	}
	if m.bus != nil {
		m.bus.Publish(events.Event{Type: "memo.changed", Source: m.ID(), Summary: "新建便签"})
	}
	return id, nil
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	rows, err := m.st.DB().QueryContext(r.Context(), `SELECT id, title, body, created_at FROM memo_items ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
	}
	out := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Title, &it.Body, &it.CreatedAt); err == nil {
			out = append(out, it)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req contract.CreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Title) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("标题不能为空"))
		return
	}
	id, err := m.create(r.Context(), req.Title, req.Body)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, contract.CreateRes{ID: id})
}
```

---

## 4. 编写宿主入口（`cmd/my-workbench/main.go`）

`main.go` 只负责配置品牌身份与罗列模块，不手写模块间胶水代码：

```go
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/datadir"
	"github.com/tp-life/workbench/store"

	"my-workbench/modules/memo"
)

func main() {
	app, err := workbench.New(workbench.BrandConfig{
		AppID:        "my-workbench", // ^[a-z][a-z0-9-]{1,31}$，决定数据目录、锁、Cookie 隔离
		AppName:      "MyWorkbench",
		Tagline:      "个人模块化工作台",
		Version:      "0.1.0",
		DefaultAddr:  "127.0.0.1:9527",
		PrimaryColor: "#3b6cf6",
		// WebFS 留空时自动回退到内核内置 Blank Host UI；发布时传入 embed 的 web/dist
	})
	if errors.Is(err, datadir.ErrLocked) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitLocked)
	}
	if errors.Is(err, store.ErrSchemaTooNew) || errors.Is(err, store.ErrModuleSchemaTooNew) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init app: %v", err)
	}

	if err := app.Register(memo.New()); err != nil {
		log.Fatalf("register modules: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil {
		log.Fatalf("run app: %v", err)
	}
}
```

---

## 5. 编写前端模块与挂载 Shell

### 5.1 样式入口（`web/src/index.css`）

```css
@import "tailwindcss";
@import "@workbench/ui/tokens.css";
```

### 5.2 模块轻量元数据与声明（`web/src/modules/memo/meta.ts` & `index.ts`）

元数据拆在独立文件里，避免主包拉入业务页面代码：

```ts
// web/src/modules/memo/meta.ts
import type { WorkbenchModuleMeta } from '@workbench/sdk'
import { FileText } from 'lucide-react'

export const memoMeta: WorkbenchModuleMeta = {
  id: 'memo',
  title: '随手记',
  subtitle: '轻量级便签与灵感记录',
  iconComponent: FileText,
  group: '工作区',
}
```

```tsx
// web/src/modules/memo/index.ts
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { FileText } from 'lucide-react'
import { memoMeta } from './meta'

export const memoModule: WorkbenchModuleUI = {
  ...memoMeta,
  lazyPage: () => import('./MemoPage'),
  homeBlocks: [
    {
      // 重要：ID 必须与 Go 侧 Manifest.HomeBlocks / HomeBlocks() 完全一致
      id: 'memo-recent',
      title: '最近便签',
      icon: FileText,
      defaultSpan: 6,
      priority: 100,
      lazyComponent: () => import('./MemoHomeBlock'),
    },
  ],
}
```

### 5.3 业务页面（`web/src/modules/memo/MemoPage.tsx`）

```tsx
import { useCallback, useEffect, useState } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { Card, EmptyState, Field, Page, PageHeader } from '@workbench/ui'
import { FileText, Plus } from 'lucide-react'

interface MemoItem {
  id: string
  title: string
  body: string
  created_at: string
}

export default function MemoPage({ ctx }: WorkbenchPageProps) {
  const [items, setItems] = useState<MemoItem[]>([])
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')

  const reload = useCallback(() => {
    ctx.apiFetch<{ items: MemoItem[] }>('/api/memo/items').then((r) => setItems(r.items || []))
  }, [ctx])

  useEffect(() => {
    reload()
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'memo.changed') reload()
    })
  }, [ctx, reload])

  const submit = async () => {
    if (!title.trim()) return
    await ctx.apiFetch('/api/memo/items', {
      method: 'POST',
      body: JSON.stringify({ title, body }),
    })
    setTitle('')
    setBody('')
    ctx.ui.toast({ tone: 'ok', message: '已保存便签' })
  }

  return (
    <Page>
      <PageHeader title="随手记" description="基于 Workbench Kernel 构建的第一个模块" />
      <Card title="新建便签">
        <div className="space-y-3">
          <Field label="标题">
            <input className="ui-input" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="记下此刻的想法…" />
          </Field>
          <Field label="内容">
            <textarea className="ui-textarea" rows={3} value={body} onChange={(e) => setBody(e.target.value)} />
          </Field>
          <button type="button" className="ui-btn ui-btn-primary" onClick={submit}>
            <Plus className="h-4 w-4" /> 保存
          </button>
        </div>
      </Card>

      {items.length === 0 ? (
        <EmptyState icon={FileText} title="还没有便签" description="在上方写下第一条内容吧。" />
      ) : (
        <div className="grid gap-3 sm:grid-cols-2">
          {items.map((it) => (
            <Card key={it.id} title={it.title} description={it.created_at}>
              <p className="whitespace-pre-wrap text-[13px] text-body">{it.body || '（无正文）'}</p>
            </Card>
          ))}
        </div>
      )}
    </Page>
  )
}
```

### 5.4 应用挂载入口（`web/src/main.tsx`）

```tsx
import './index.css'
import { createWorkbenchApp } from '@workbench/shell'
import { memoModule } from './modules/memo'

createWorkbenchApp({
  modules: [memoModule],
  keyPrefix: 'my-workbench',
  strictMode: true,
}).mount('#root')
```

---

## 6. 本地开发与前后端联调

在 `web/vite.config.ts` 中把 `/api` 与 `/sdk` 代理到 Go 后端即可实现前端 HMR + 后端热重启联调：

```ts
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      '/api': { target: 'http://127.0.0.1:9527', changeOrigin: true, ws: true },
      '/sdk': { target: 'http://127.0.0.1:9527', changeOrigin: true },
    },
  },
})
```

分别启动前后端：

```bash
# 终端 1：启动 Go 宿主
go run ./cmd/my-workbench

# 终端 2：启动前端 Vite 开发服务器
cd web && pnpm dev
```

打开浏览器访问 Vite 地址，你已经自动拥有：侧栏导航、首页工作台、⌘K 全局命令面板、实时 SSE 刷新、暗色主题、设置中心（含同步 / AI / API 令牌 / 能力总线面板）以及多设备隔离的数据目录 `~/.my-workbench/`。

---

## 7. 下一步

- 需要自定义认证、安全策略、Feature 开关或使用 `createWorkbenchHost` 深度定制 Shell？继续阅读 [02. 应用启动、模块自注册与宿主定制](./02-app-and-host.md)。
- 需要让多个模块通过能力、扩展点、事件与前端插槽解耦协作？继续阅读 [03. 模块声明与互相接入](./03-module-interop.md)。
- 需要为模块添加合规测试与拓扑校验？参考 [08. 测试、打包与生产发行版实践](./08-testing-and-distribution.md)。
