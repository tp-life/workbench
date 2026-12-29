# 05. AI 全栈接入与能力暴露

Workbench v0.5.2 内置了统一、加密存储、跨模块共享的 AI 运行时服务（[ai/](../ai)），并在前端提供开箱即用的配置页、状态卡、阅读伴读面板与划词工具栏。

本篇严格区分两部分内容：
1. **内核已内置的能力（v0.5.2 真实 API）**：Go `ai.Service`（OpenAI 兼容 LLM、可选 `ai/anthropic` Claude 模块、ASR 语音转写、TTS 语音合成、SSE 流式辅助、安全设置同步）、前端 AI 组件与插件 `ai:invoke`。
2. **模块与 AI 协作及向外暴露能力的发行版模式**：模块如何消费 AI（`h.AI()` 与 `ai.chat.v1` 回退）、模块如何用 `broker.Capability` + `CapabilitySpec` 声明结构化能力、以及基于 `broker.ListCapabilities` + `apitokens` 对接外部 Agent / Tool-Calling 的推荐桥接实践（明确标注哪些属于发行版自建层）。

---

## 1. 内核内置后端 AI 服务（`github.com/tp-life/workbench/ai`）

`workbench.New` 默认自动装配 `*ai.Service`（除非传入 `workbench.WithoutAI()`），自动挂载路由：
- `GET /api/ai/settings`（自动脱敏，API Key 永不下发浏览器，仅返回 `has_key`/`has_asr_key`/`has_tts_key`）
- `PUT /api/ai/settings`（AES-256-GCM 加密落盘至 `app_settings["ai"]`）
- `POST /api/ai/test`（一键连通性探测）
- `POST /api/ai/speech`（TTS 语音合成，带 48 MiB 内存 LRU 缓存）

### 1.1 装配 Claude（Anthropic）提供方（可选独立子模块）

内核默认仅内置标准库实现的 **OpenAI 兼容接口**（DeepSeek、通义千问、Kimi、OpenAI、本地 Ollama 等），保持核心 `go.mod` 零第三方 LLM SDK 依赖。如需启用 Claude，单独引入 `github.com/tp-life/workbench/ai/anthropic` 并在 `main.go` 注册即可：

```go
import (
	"github.com/tp-life/workbench"
	aianthropic "github.com/tp-life/workbench/ai/anthropic"
)

app, err := workbench.New(brand, workbench.WithProxyResolver(myProxyResolver))
// ...
if svc := app.AI(); svc != nil {
	aianthropic.Register(svc) // 注册 Settings.Provider == "anthropic"，支持多模态图像与 Effort 思考强度
}
```

### 1.2 在业务模块中调用 LLM（流式 SSE 与同步补全）

在模块的 `Register(h host.Context)` 中获取 `h.AI()`（注意：**务必判空**，以兼容 `WithoutAI()` 宿主）：

```go
func (m *Module) Register(h host.Context) error {
	m.ai = h.AI()
	return nil
}

// 1. 同步调用（适合结构化抽取、摘要、后台任务）
func (m *Module) summarize(ctx context.Context, text string) (ai.Result, error) {
	if m.ai == nil || !m.ai.Configured() {
		return ai.Result{}, ai.ErrNotConfigured
	}
	return m.ai.Complete(ctx, ai.Request{
		System:    "你是精准的内容摘要助手。",
		Messages:  []ai.Message{{Role: "user", Content: text}},
		MaxTokens: 2048,
	})
}

// 2. 流式 SSE HTTP 接口（可直接对接前端 streamSSE 与 AICompanionPanel）
func (m *Module) handleChatSSE(w http.ResponseWriter, r *http.Request) {
	if m.ai == nil || !m.ai.Configured() {
		// 约定：返回 HTTP 412 Precondition Failed，前端 AICompanionPanel 会自动显示「去设置」引导条
		httpx.WriteErr(w, http.StatusPreconditionFailed, ai.ErrNotConfigured)
		return
	}
	var body struct {
		Messages  []ai.Message `json:"messages"`
		Selection string       `json:"selection"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	sse := ai.StartSSE(w) // 自动设置 text/event-stream 头并立即 flush
	res, err := m.ai.Stream(r.Context(), ai.Request{
		System:   buildSystemPrompt(body.Selection),
		Messages: body.Messages,
	}, func(delta string) {
		sse.Delta(delta) // 推送 {"delta": "..."}
	})
	sse.Finish(res, err) // 成功推送 {"done":true,"model":"..."}，失败推送 {"error":"..."}
}
```

> **多模态视觉输入**：在 `ai.Message.Images` 中传入 `[]ai.ImagePart{{MediaType: "image/png", Base64Data: rawBase64}}`（不含 `data:` 前缀），OpenAI 兼容接口与 `ai/anthropic` 均原生支持。

### 1.3 ASR 语音转写与 TTS 语音合成

- **ASR（`ai/asr.go`）**：对接任意 OpenAI 兼容 `/audio/transcriptions`（Whisper、Groq、SiliconFlow、本地 faster-whisper），单文件上限 `ai.MaxASRBytes`（25 MiB）：
  ```go
  if m.ai != nil && m.ai.ASRConfigured() {
      segments, lang, err := m.ai.TranscribeFile(ctx, audioPath, "zh")
      // segments: []ai.TranscriptSegment{Start, End, Text}
  }
  ```
- **TTS（`ai/tts.go`）**：支持 OpenAI 兼容 `/audio/speech`（MP3，如 `gpt-4o-mini-tts`、CosyVoice、本地 Kokoro）与 **Gemini 原生语音模型**（`gemini-*-tts`，自动识别 URL 并封装 WAV，通过 `speechMetadata.style` 控制语气）。单段上限 `ai.MaxSpeechChars`（1500 字），内置 48 MiB 内存 LRU 缓存（可再生缓存，不落盘、不同步）：
  ```go
  if m.ai != nil && m.ai.TTSConfigured() {
      audioBytes, err := m.ai.Speak(ctx, ai.SpeechRequest{Text: paragraph})
      _ = audioBytes
  }
  ```

### 1.4 代理、密钥安全与多端同步

- **出站代理**：用户在设置里勾选「经本机代理请求」（`ViaProxy`）时，LLM、ASR、TTS 均自动走 `Service.ProxyResolver` 返回的 HTTP/SOCKS5 代理。
- **同步安全**：AI 配置作为实体 `("pref", "ai")` 随共享 `preferences` 模块同步；**只有开启 `sync_credentials` 开关时 API Key（含 ASR/TTS Key）才会加密上传**，关闭时 `ai.PrepareSync` 会完整保留接收端本机已有密钥，绝不覆盖清空。

---

## 2. 前端内置 AI 组件与工具

### 2.1 `streamSSE` / `streamEvents` 与 `aiApi`（`@workbench/shell`）

```ts
import { aiApi, streamSSE, MODEL_PRESETS, TTS_PRESETS } from '@workbench/shell'

const ctl = new AbortController()
const { model } = await streamSSE(
  '/api/memo/ai/chat',
  { messages: [{ role: 'user', content: '帮我提炼行动项' }] },
  (delta) => setAnswer((prev) => prev + delta),
  ctl.signal,
)
```

### 2.2 `AIStatusCard`（在业务模块设置页复用全局 AI 配置）

不要在每个业务模块里重复做 API Key 输入框！在模块专属设置页放置 `<AIStatusCard />`，自动展示当前全局模型状态、监听设置变更与 SSE 同步刷新，并一键深链到 `#settings/ai`：

```tsx
import { AIStatusCard } from '@workbench/shell'

export function MemoSettingsPane() {
  return (
    <div className="space-y-4">
      <AIStatusCard />
      {/* 模块自身的其他业务设置 */}
    </div>
  )
}
```

### 2.3 `AICompanionPanel` + `useSelectionToolbar`（阅读伴读标准组合）

适用于文章、网页快照、电子书、文档等任意阅读场景。**注意：`AICompanionPanel` 必须从懒加载入口 `@workbench/shell/reading` 导入**：

```tsx
import { useState } from 'react'
import { Languages, Lightbulb, Sparkles } from 'lucide-react'
import { SELECTION_PROMPTS, useSelectionToolbar } from '@workbench/ui'
import { AICompanionPanel } from '@workbench/shell/reading'
import { useShellChrome } from '@workbench/shell'

export function ArticleReader({ articleId, title, html }: { articleId: string; title: string; html: string }) {
  const { openPanelSettings } = useShellChrome()
  const [aiOpen, setAiOpen] = useState(false)
  const [pending, setPending] = useState<{ quote: string; prompt?: string; seq: number } | null>(null)

  const askAbout = (quote: string, prompt?: string) => {
    setAiOpen(true)
    setPending({ quote, prompt, seq: Date.now() })
  }

  const { attach, toolbar } = useSelectionToolbar(() => [
    { label: '翻译', icon: Languages, run: (text) => askAbout(text, SELECTION_PROMPTS.translate) },
    { label: '解释', icon: Lightbulb, run: (text) => askAbout(text, SELECTION_PROMPTS.explain) },
    { label: '问 AI', icon: Sparkles, run: (text) => askAbout(text) },
  ])

  return (
    <div className="flex h-full">
      <article ref={(el) => el && attach(el)} className="flex-1 overflow-y-auto p-6" dangerouslySetInnerHTML={{ __html: html }} />
      {toolbar}
      {aiOpen && (
        <AICompanionPanel
          articleId={articleId}
          chatURL={`/api/articles/${articleId}/ai/chat`}
          logURL={`/api/articles/${articleId}/ai/log`} // 可选：GET/PUT 持久化问答记录
          subject={() => ({ title })}
          pending={pending}
          onConsumed={() => setPending(null)}
          onClose={() => setAiOpen(false)}
          onOpenSettings={() => openPanelSettings('ai')}
          onSaveNote={(md, noteTitle) => {/* 调用 notes.create.v1 存为笔记 */}}
        />
      )}
    </div>
  )
}
```

### 2.4 缓存与成本控制实战建议（来自生产发行版经验）

- **按内容哈希缓存 AI 生成物**：对于摘要、关键要点、翻译等静态内容生成结果，建议用 `(item_id, kind, content_sha256)` 存入模块的 **`CacheUpSQL` 缓存表**（或主表），原文未变时直接命中缓存不重复计费。
- **使用 `412` 状态码统一提示未配置**：后端在 `!m.ai.Configured()` 时返回 `HTTP 412`，前端 `AICompanionPanel` 自动渲染「去设置」跳转按钮。

---

### 2.5 在全局 AI 设置中组合朗读选项

`@workbench/shell/settings` 导出的 `AISettingsPane` 默认展示可折叠的朗读接口表单。宿主可传入可选的 `renderTTS(fields, configured)` 来组合这一栏。将 `fields` 放入返回的布局即可保留原有的接口预设、密钥、保存与试听逻辑。切换分组时可隐藏表单，让输入框保持挂载。

`configured` 表示当前草稿已填写接口地址，适合决定首次展开的分组。地址编辑过程中该值会变化，不能据此判断服务可用性或切换实际播放方式。宿主自行管理额外的服务，业务模块继续维护自己的播放偏好。布局入口不新增存储、同步或备份数据。

## 3. 插件与模块消费 AI 的解耦路径

### 3.1 前端 ESM 插件调用 AI（内核已内置 `ai:invoke`）

ESM 插件**永远拿不到 API Key**。在插件 `manifest.json` 的 `permissions` 中声明 `"ai:invoke"` 后，宿主会向插件注入 `ctx.ai.complete({ system, prompt, maxTokens })`，后端通过 `POST /api/plugin-host/v1/{id}/ai/complete` 代理调用全局 `ai.Service`。

### 3.2 模块通过 `ai.chat.v1` 能力解耦调用（生产发行版验证模式）

若业务模块希望既能在标准宿主下直调 `h.AI()`，又能在自定义宿主（例如 `h.AI() == nil` 但通过 Broker 暴露了 `ai.chat.v1` 的环境）下工作，可在 `Manifest.Consumes` 声明 `{ID: "ai.chat.v1", Optional: true}`，运行时优先使用 `h.AI()`，为 `nil` 时回退调用 `broker.Invoke(ctx, m.broker, m.ID(), "ai.chat.v1", req)`。

---

## 4. 业务模块如何向 AI 暴露自身能力

> **现状边界说明（v0.5.2）**：Workbench v0.5.2 **内核已内置** `broker.Capability`（带元信息 `CapabilitySpec`、4 道安全门与自省接口 `Broker.ListCapabilities()` / `GET /api/broker/v1/topology`）以及 `apitokens`（作用域令牌）；**内核暂未内置** LLM Function-Calling Agent 循环或 MCP Server 协议实现。
>
> 下面明确区分「**模块侧标准声明（内核原生支持）**」与「**发行版侧桥接给站内/外部 Agent（推荐扩展模式）**」。

### 4.1 模块侧：用 `broker.Capability` 暴露结构化能力（内核原生）

只要每个业务模块坚持把核心读写动作注册为带清晰语义的 `broker.Capability[Req, Res]`，你就已经拥有了一份**天然可自省、带权限分级、带开关感知的能力目录**：

1. **清晰的命名与意图分级**：
   - ID 遵循 `<module>.<domain_action>.v<N>`（如 `notes.search.v1`、`notes.create.v1`、`schedule.create_todo.v1`）。
   - `Effect` 准确标明 `"read"`（只读，可由 AI 自动执行）、`"write"`（变更状态，建议 Agent 执行前确认或记录审计）、`"privileged"`（高危操作，默认对非特权调用拒绝）。
   - `Title` 与 `Description` 写清入参语义与边界条件——它们既是能力总线面板的展示文案，也是后续生成 Tool 描述的来源。
2. **输入输出使用简洁、带 `json` tag 的结构体**：避免传递不可序列化的句柄或隐式上下文，保证通过进程内 `Invoke` 与通过 HTTP JSON `/api/broker/v1/call` 语义完全一致。
3. **跨模块上下文聚合使用 `broker.ExtensionPoint`**：例如规划类 AI（如「每日计划 / 现下做什么」助手）可以声明一个 `planner.context_sources.v1` 扩展点，让各个已启用模块按需贡献自己的今日待办/提醒/进度片段，而无需 AI 模块硬编码依赖每个业务模块。

### 4.2 发行版侧：基于 `broker.ListCapabilities` + `apitokens` 对接 AI Agent / Tool-Calling（发行版模式）

> 以下为**发行版层推荐实现模式**（非内核内置 API），基于 v0.5.2 真实存在的 `Broker.ListCapabilities()`、`Broker.Call()`、`apitokens.ScopeProvider` 搭建：

#### 方式 A：站内 AI Agent / Tool-Calling 桥接层（Go 侧）

发行版可新增一个独立的 `agent` 业务模块，利用 `h.Broker()` 发现所有可用能力并安全调度：

```go
// 发行版自定义 agent 模块示例（非内核内置，基于 v0.5.2 真实 Broker API）
func (a *AgentModule) listSafeToolsForAI() []broker.CapabilityStatus {
	var tools []broker.CapabilityStatus
	for _, cap := range a.broker.ListCapabilities() {
		if !cap.Available {
			continue
		}
		// 安全边界：过滤 compiled_only 内部能力与高危 privileged 能力
		if cap.Visibility == "compiled_only" || cap.Effect == "privileged" {
			continue
		}
		tools = append(tools, cap)
	}
	return tools
}

// 当 LLM 决定调用某个 tool（capabilityID + rawJSONArgs）时：
func (a *AgentModule) executeTool(ctx context.Context, capID string, args json.RawMessage) (any, error) {
	// 以受限调用方身份执行，自动经过 Broker 4 道安全门、超时、环路保护与遥测统计
	caller := broker.Caller{
		ID:     "ai-agent",
		Kind:   module.KindPlugin,       // 触发 Visibility 与显式 Grants 校验
		Grants: a.allowedAgentGrants(),  // 例如仅允许白名单内的 "cap:<id>"
	}
	return a.broker.Call(ctx, caller, capID, args)
}
```

#### 方式 B：向外部 AI Agent / MCP Client 暴露能力（`apitokens` + REST / Broker）

若希望外部的 Claude Code、Cursor、Antigravity 或独立 MCP Bridge 接入你的 Workbench 实例：
1. 在业务模块实现 `apitokens.ScopeProvider`，把允许外部 Agent 调用的只读/受控写入路由绑定到细粒度 Scope（如 `notes:read`、`notes:write`、`schedule:read`）。
2. 用户在「面板设置 → 接入令牌」按最小权限签发本机令牌（`wbt_...`，仅本机有效、不跨设备同步、随时一键吊销）。
3. 外部 MCP Server 或脚本使用 `Authorization: Bearer wbt_...` 调用对应 REST API（或受 Scope 保护的 `POST /api/broker/v1/call` 代理路由）。

### 4.3 向 AI 暴露能力的安全铁律

- **默认只读优先**：未经用户显式确认，不要把 `Effect: "write"` 或删除类能力自动放行给无人值守的 AI 循环。
- **绝不暴露凭据**：无论通过 `ExtensionPoint` 还是 `Capability` 返回给 AI 的上下文，都必须剔除密码、API Key、私钥路径和本机敏感文件。
- **单向审批与可追溯**：所有由 AI 发起的写操作应通过 `activity.Hub` 记录活动日志，并保持与用户手工操作一致的同步 Outbox 行为（见 [06. 数据持久化与多端同步](./06-data-and-sync.md)）。
