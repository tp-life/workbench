import { useEffect, useState } from 'react'
import { AlertTriangle, CheckCircle2, Headphones, Loader2, Sparkles, Square, Trash2 } from 'lucide-react'
import type { LiveEventClient } from '@workbench/sdk'
import { Field, Switch } from '@workbench/ui'


export type AIProvider = 'anthropic' | 'openai'

export interface AISettings {
  provider: AIProvider
  base_url: string
  model: string
  effort: 'low' | 'medium' | 'high'
  via_proxy: boolean
  has_key: boolean
  /** Optional speech-to-text (OpenAI-compatible /audio/transcriptions); '' = not configured. */
  asr_base_url?: string
  asr_model?: string
  has_asr_key?: boolean
  /** Optional text-to-speech (OpenAI-compatible /audio/speech, or the Gemini API); '' = browser voices. */
  tts_base_url?: string
  tts_model?: string
  tts_voice?: string
  tts_instructions?: string
  has_tts_key?: boolean
}

/** Starting points for the read-aloud voice: endpoint, model and the voices that read most naturally. */
export const TTS_PRESETS: { id: string; label: string; base: string; model: string; voices: { id: string; label: string }[]; note: string }[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    base: 'https://api.openai.com/v1',
    model: 'gpt-4o-mini-tts',
    voices: [
      { id: 'coral', label: 'coral · 温暖亲切' },
      { id: 'sage', label: 'sage · 平和知性' },
      { id: 'ballad', label: 'ballad · 柔和抒情' },
      { id: 'ash', label: 'ash · 沉稳男声' },
      { id: 'verse', label: 'verse · 有表现力' },
      { id: 'nova', label: 'nova · 明亮' },
      { id: 'onyx', label: 'onyx · 低沉男声' },
      { id: 'shimmer', label: 'shimmer · 轻柔' },
    ],
    note: 'gpt-4o-mini-tts 会按下面的「朗读风格」调整语气，最像真人；中英文都能读。',
  },
  {
    id: 'gemini',
    label: 'Gemini',
    base: 'https://generativelanguage.googleapis.com/v1beta',
    model: 'gemini-3.8-flash-lite-tts',
    voices: [
      { id: 'Kore', label: 'Kore · 坚定清晰' },
      { id: 'Aoede', label: 'Aoede · 轻快自然' },
      { id: 'Leda', label: 'Leda · 年轻柔和' },
      { id: 'Callirrhoe', label: 'Callirrhoe · 从容' },
      { id: 'Sulafat', label: 'Sulafat · 温暖' },
      { id: 'Achernar', label: 'Achernar · 轻柔' },
      { id: 'Charon', label: 'Charon · 知性男声' },
      { id: 'Puck', label: 'Puck · 活泼男声' },
      { id: 'Orus', label: 'Orus · 沉稳男声' },
      { id: 'Iapetus', label: 'Iapetus · 清晰男声' },
    ],
    note: 'Gemini 原生语音模型（gemini-3.8-flash-lite-tts），按下面的「朗读风格」调整语气；需要 Google AI Studio 的 API Key，国内网络可开启代理。',
  },
  {
    id: 'siliconflow',
    label: '硅基流动 CosyVoice',
    base: 'https://api.siliconflow.cn/v1',
    model: 'FunAudioLLM/CosyVoice2-0.5B',
    voices: [
      { id: 'FunAudioLLM/CosyVoice2-0.5B:anna', label: 'anna · 沉稳女声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:bella', label: 'bella · 激情女声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:claire', label: 'claire · 温柔女声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:diana', label: 'diana · 欢快女声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:alex', label: 'alex · 沉稳男声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:benjamin', label: 'benjamin · 低沉男声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:charles', label: 'charles · 磁性男声' },
      { id: 'FunAudioLLM/CosyVoice2-0.5B:david', label: 'david · 欢快男声' },
    ],
    note: '国内直连，中文语气自然，有情感起伏。',
  },
  {
    id: 'kokoro',
    label: '本地 Kokoro',
    base: 'http://127.0.0.1:8880/v1',
    model: 'kokoro',
    voices: [
      { id: 'zf_xiaoxiao', label: 'zf_xiaoxiao · 中文女声' },
      { id: 'zf_xiaoyi', label: 'zf_xiaoyi · 中文女声' },
      { id: 'zm_yunxi', label: 'zm_yunxi · 中文男声' },
      { id: 'zm_yunjian', label: 'zm_yunjian · 中文男声' },
      { id: 'af_heart', label: 'af_heart · 英文女声' },
      { id: 'am_michael', label: 'am_michael · 英文男声' },
    ],
    note: '在本机运行 Kokoro-FastAPI 等 OpenAI 兼容服务，免费离线，不需要 API Key。',
  },
]

export interface AIMessage {
  role: 'user' | 'assistant'
  content: string
}

async function aiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, ...init })
  const text = await res.text()
  let data: any = null
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    // non-JSON body
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || text || `HTTP ${res.status}`) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return data as T
}

/** Client for the kernel /api/ai/* routes (settings, connection test). */
export const aiApi = {
  settings: () => aiFetch<AISettings>('/api/ai/settings'),
  save: (
    s: Omit<AISettings, 'has_key' | 'has_asr_key' | 'has_tts_key'> & { api_key?: string; clear_key?: boolean; asr_api_key?: string; clear_asr_key?: boolean; tts_api_key?: string; clear_tts_key?: boolean },
  ) => aiFetch<AISettings>('/api/ai/settings', { method: 'PUT', body: JSON.stringify(s) }),
  test: () => aiFetch<{ reply: string; model: string; ms: number }>('/api/ai/test', { method: 'POST' }),
}

/**
 * POSTs body to a server-sent-events endpoint of the workbench and feeds each text delta to onDelta.
 * Resolves with the model name when the stream finishes; rejects with the server's message.
 */
export async function streamSSE(url: string, body: unknown, onDelta: (text: string) => void, signal?: AbortSignal): Promise<{ model: string }> {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  })
  if (!res.ok || !res.body) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // ignore
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  const reader = res.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  let model = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    let i: number
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, i)
      buf = buf.slice(i + 2)
      for (const line of chunk.split('\n')) {
        if (!line.startsWith('data:')) continue
        const ev = JSON.parse(line.slice(5).trim())
        if (ev.error) throw new Error(ev.error)
        if (ev.delta) onDelta(ev.delta)
        if (ev.done) model = ev.model || ''
      }
    }
  }
  return { model }
}

/** POSTs to an SSE endpoint and hands every JSON event to onEvent (an {error} event rejects). */
export async function streamEvents(url: string, onEvent: (ev: any) => void, signal?: AbortSignal): Promise<void> {
  const res = await fetch(url, { method: 'POST', signal })
  if (!res.ok || !res.body) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // ignore
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  const reader = res.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    let i: number
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, i)
      buf = buf.slice(i + 2)
      for (const line of chunk.split('\n')) {
        if (!line.startsWith('data:')) continue
        const ev = JSON.parse(line.slice(5).trim())
        if (ev.error) throw new Error(ev.error)
        onEvent(ev)
      }
    }
  }
}

export const MODEL_PRESETS: Record<AIProvider, { base: string; models: string[]; hint: string }> = {
  anthropic: {
    base: '',
    models: ['claude-opus-5-5', 'claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-fable-5-2'],
    hint: '在 platform.claude.com 创建 API Key。接口地址留空即官方地址，用中转服务时再填写。',
  },
  openai: {
    base: 'https://api.deepseek.com/v1',
    models: ['deepseek-chat', 'deepseek-reasoner', 'qwen-plus', 'gpt-5'],
    hint: '任何兼容 OpenAI Chat Completions 的服务：DeepSeek、通义千问（dashscope 兼容模式）、Kimi、本地 Ollama（http://localhost:11434/v1）等。',
  },
}

export interface AIVoicePreviewer {
  /** Speaks text with the current TTS settings; onStart fires when audio begins. */
  play(text: string, onStart: () => void): Promise<void>
  stop(): void
}

export interface AISettingsPaneProps {
  onNotify: (msg: string, isError?: boolean) => void
  /** Confirmation dialog (HostUI confirm); defaults to window.confirm. */
  confirm?: (opts: { title: string; description?: string; confirmLabel?: string; danger?: boolean }) => Promise<boolean>
  /** Reloads when another device's settings sync in ("preferences.changed"). */
  events?: LiveEventClient
  /** Called after every successful save (hosts refresh AI-dependent UI). */
  onSaved?: () => void
  /** Shows the "via proxy" switch; omit when the host offers no local proxy (Service.ProxyResolver). */
  proxy?: { title: string; description: string }
  /** Enables the "save and listen" button for text-to-speech. */
  voicePreview?: AIVoicePreviewer
  /** Who shares these settings, e.g. "阅读、笔记与插件共用". */
  usedBy?: string
  /** Host wording for the optional speech sections (what transcription and voices are used for). */
  labels?: { asrHint?: string; ttsTitle?: string; ttsHint?: string }
}

/** Shared AI model settings pane for the kernel /api/ai/* service. */
export function AISettingsPane({ onNotify: notify, confirm: confirmFn, events, onSaved, proxy, voicePreview: previewVoice, usedBy, labels }: AISettingsPaneProps) {
  const emitSettingsChanged = (_id: string) => onSaved?.()
  const confirm = (o: { title: string; description?: string; confirmLabel?: string; danger?: boolean; onConfirm: () => void | Promise<void> }) => {
    const ask = confirmFn ? confirmFn(o) : Promise.resolve(window.confirm(o.description ? `${o.title}\n\n${o.description}` : o.title))
    void ask.then((ok) => {
      if (ok) void o.onConfirm()
    })
  }
  const [s, setS] = useState<AISettings | null>(null)
  const [key, setKey] = useState('')
  const [asrKey, setAsrKey] = useState('')
  const [ttsKey, setTtsKey] = useState('')
  const [preview, setPreview] = useState<'' | 'busy' | 'playing'>('')
  const [busy, setBusy] = useState<'' | 'save' | 'test' | 'clear'>('')
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)

  const load = () => {
    aiApi.settings().then(setS, (e) => notify('读取 AI 设置失败：' + e.message, true))
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    if (!events) return
    return events.subscribe((ev) => {
      if (ev.type === 'preferences.changed') load()
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [events])

  if (!s) return <div className="ui-skeleton h-32 rounded-lg" />

  const preset = MODEL_PRESETS[s.provider]
  const set = <K extends keyof AISettings>(k: K, v: AISettings[K]) => setS({ ...s, [k]: v })
  const switchProvider = (p: AIProvider) =>
    setS({ ...s, provider: p, base_url: MODEL_PRESETS[p].base, model: MODEL_PRESETS[p].models[0] })

  const fields = () => ({
    provider: s.provider,
    base_url: s.base_url,
    model: s.model,
    effort: s.effort,
    via_proxy: Boolean(s.via_proxy),
    asr_base_url: s.asr_base_url || '',
    asr_model: s.asr_model || '',
    tts_base_url: s.tts_base_url || '',
    tts_model: s.tts_model || '',
    tts_voice: s.tts_voice || '',
    tts_instructions: s.tts_instructions || '',
  })

  const save = async (andTest: boolean) => {
    setBusy(andTest ? 'test' : 'save')
    setResult(null)
    try {
      const saved = await aiApi.save({ ...fields(), api_key: key, asr_api_key: asrKey, tts_api_key: ttsKey })
      setS(saved)
      setKey('')
      setAsrKey('')
      setTtsKey('')
      emitSettingsChanged('ai')
      if (andTest) {
        const r = await aiApi.test()
        setResult({ ok: true, text: `连接正常（${r.model}，${(r.ms / 1000).toFixed(1)} 秒）：${r.reply}` })
      } else {
        notify('AI 模型设置已保存')
      }
    } catch (e: any) {
      setResult({ ok: false, text: e.message })
    } finally {
      setBusy('')
    }
  }

  const clearKey = () => {
    confirm({
      title: '清除已保存的 AI API Key？',
      description: '清除后所有依赖 AI 的功能将暂停，直到重新填写 API Key。',
      confirmLabel: '确认清除',
      danger: true,
      onConfirm: async () => {
        setBusy('clear')
        setResult(null)
        try {
          const saved = await aiApi.save({ ...fields(), clear_key: true })
          setS(saved)
          setKey('')
          emitSettingsChanged('ai')
          notify('已清除 AI API Key')
        } catch (e: any) {
          setResult({ ok: false, text: e.message })
        } finally {
          setBusy('')
        }
      },
    })
  }

  return (
    <div className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
          <Sparkles className="h-4 w-4 text-primary" />
          <span>语言模型连接</span>
        </div>
        {usedBy && <span className="text-[12px] text-muted">{usedBy}</span>}
      </div>

      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="模型服务">
          <select className="ui-select" value={s.provider} onChange={(e) => switchProvider(e.target.value as AIProvider)}>
            <option value="anthropic">Claude（Anthropic API）</option>
            <option value="openai">OpenAI 兼容接口</option>
          </select>
        </Field>
        <Field label="模型">
          <input className="ui-input font-mono" value={s.model} onChange={(e) => set('model', e.target.value)} list="ai-models" />
          <datalist id="ai-models">
            {preset.models.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </Field>
      </div>

      <Field label="接口地址" hint={preset.hint}>
        <input
          className="ui-input font-mono"
          value={s.base_url}
          onChange={(e) => set('base_url', e.target.value)}
          placeholder={s.provider === 'anthropic' ? '留空使用 https://api.anthropic.com' : 'https://api.deepseek.com/v1'}
        />
      </Field>

      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="API Key" hint={s.has_key ? '已加密保存（不会回传到浏览器）。留空保持不变。' : '使用本机主密钥 AES-256-GCM 加密保存。'}>
          <input
            className="ui-input font-mono"
            type="password"
            autoComplete="off"
            value={key}
            onChange={(e) => setKey(e.target.value)}
            placeholder={s.has_key ? '••••••••（已保存）' : 'sk-…'}
          />
        </Field>
        {s.provider === 'anthropic' && (
          <Field label="思考力度" hint="越高回答越周到，但更慢、更贵。">
            <select className="ui-select" value={s.effort} onChange={(e) => set('effort', e.target.value as AISettings['effort'])}>
              <option value="low">低（快）</option>
              <option value="medium">中（推荐）</option>
              <option value="high">高</option>
            </select>
          </Field>
        )}
      </div>

      {proxy && (
        <div className="flex items-center justify-between gap-3 rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
          <div>
            <div className="text-[13px] font-medium text-ink">{proxy.title}</div>
            <div className="text-[12px] text-muted">{proxy.description}</div>
          </div>
          <Switch checked={Boolean(s.via_proxy)} onChange={(v) => set('via_proxy', v)} label={proxy.title} />
        </div>
      )}

      <details className="group rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5" open={Boolean(s.asr_base_url)}>
        <summary className="cursor-pointer list-none text-[13px] font-medium text-ink">
          语音转写（可选）
          <span className="ml-2 text-[12px] font-normal text-muted">
            {s.asr_base_url ? `已配置 · ${s.asr_model || 'whisper-1'}` : labels?.asrHint || '音视频没有字幕时，用 Whisper 等模型生成带时间轴的文字稿'}
          </span>
        </summary>
        <div className="mt-3 space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="转写接口地址" hint="OpenAI 兼容的 /audio/transcriptions，例如 https://api.openai.com/v1 、https://api.groq.com/openai/v1 或本地 faster-whisper 服务。">
              <input
                className="ui-input font-mono"
                value={s.asr_base_url || ''}
                onChange={(e) => set('asr_base_url', e.target.value)}
                placeholder="留空不启用"
              />
            </Field>
            <Field label="转写模型">
              <input
                className="ui-input font-mono"
                value={s.asr_model || ''}
                onChange={(e) => set('asr_model', e.target.value)}
                placeholder="whisper-1"
                list="asr-models"
              />
              <datalist id="asr-models">
                {['whisper-1', 'whisper-large-v3', 'whisper-large-v3-turbo', 'FunAudioLLM/SenseVoiceSmall'].map((m) => (
                  <option key={m} value={m} />
                ))}
              </datalist>
            </Field>
          </div>
          <Field label="转写 API Key" hint={s.has_asr_key ? '已加密保存，留空保持不变。' : '留空则沿用上面的 API Key。'}>
            <div className="flex gap-2">
              <input
                className="ui-input font-mono"
                type="password"
                autoComplete="off"
                value={asrKey}
                onChange={(e) => setAsrKey(e.target.value)}
                placeholder={s.has_asr_key ? '••••••••（已保存）' : '与模型共用'}
              />
              {s.has_asr_key && (
                <button
                  type="button"
                  className="ui-btn ui-btn-ghost shrink-0 text-tone-error"
                  disabled={!!busy}
                  onClick={async () => {
                    try {
                      setS(await aiApi.save({ ...fields(), clear_asr_key: true }))
                      notify('已清除语音转写 API Key')
                    } catch (e: any) {
                      setResult({ ok: false, text: e.message })
                    }
                  }}
                >
                  清除
                </button>
              )}
            </div>
          </Field>
          <p className="text-[12px] leading-relaxed text-muted">
            只在请求转写时调用：音频交给上面的接口识别，单个文件最多 25 MB。
          </p>
        </div>
      </details>

      <details className="group rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5" open={Boolean(s.tts_base_url)}>
        <summary className="cursor-pointer list-none text-[13px] font-medium text-ink">
          {labels?.ttsTitle || '朗读声音（可选）'}
          <span className="ml-2 text-[12px] font-normal text-muted">
            {s.tts_base_url ? `已配置 · ${s.tts_model || ''} · ${(s.tts_voice || '').split(':').pop()}` : labels?.ttsHint || '朗读用的真人感声音；不配置时使用浏览器自带的声音'}
          </span>
        </summary>
        <div className="mt-3 space-y-3">
          <div className="flex flex-wrap gap-1.5">
            {TTS_PRESETS.map((p) => (
              <button
                key={p.id}
                type="button"
                className={`ui-btn ui-btn-sm ${s.tts_base_url === p.base ? 'ui-btn-primary' : ''}`}
                title={p.note}
                onClick={() => setS({ ...s, tts_base_url: p.base, tts_model: p.model, tts_voice: p.voices[0].id })}
              >
                {p.label}
              </button>
            ))}
          </div>
          {(() => {
            const p = TTS_PRESETS.find((x) => x.base === s.tts_base_url)
            return p ? <p className="text-[12px] leading-relaxed text-muted">{p.note}</p> : null
          })()}
          <div className="grid gap-3 sm:grid-cols-3">
            <Field label="朗读接口地址" hint="OpenAI 兼容的 /audio/speech；Gemini 填 …/v1beta。">
              <input className="ui-input font-mono" value={s.tts_base_url || ''} onChange={(e) => set('tts_base_url', e.target.value)} placeholder="留空用浏览器声音" />
            </Field>
            <Field label="朗读模型">
              <input className="ui-input font-mono" value={s.tts_model || ''} onChange={(e) => set('tts_model', e.target.value)} placeholder="gpt-4o-mini-tts" list="tts-models" />
              <datalist id="tts-models">
                {TTS_PRESETS.map((p) => (
                  <option key={p.id} value={p.model} />
                ))}
              </datalist>
            </Field>
            <Field label="声音">
              <input className="ui-input font-mono" value={s.tts_voice || ''} onChange={(e) => set('tts_voice', e.target.value)} placeholder="coral" list="tts-voices" />
              <datalist id="tts-voices">
                {(TTS_PRESETS.find((x) => x.model === s.tts_model)?.voices || TTS_PRESETS.flatMap((x) => x.voices)).map((v) => (
                  <option key={v.id} value={v.id} label={v.label} />
                ))}
              </datalist>
            </Field>
          </div>
          <Field
            label="朗读风格"
            hint="给支持语气指令的模型（如 gpt-4o-mini-tts、Gemini TTS）的说明，留空用内置的「像真人给朋友读书」风格；其他模型会忽略。"
          >
            <textarea
              className="ui-input min-h-[60px]"
              rows={2}
              maxLength={1000}
              value={s.tts_instructions || ''}
              onChange={(e) => set('tts_instructions', e.target.value)}
              placeholder="例如：像深夜电台主播一样，语速稍慢，温柔低沉，句子之间留出呼吸感。"
            />
          </Field>
          <Field label="朗读 API Key" hint={s.has_tts_key ? '已加密保存，留空保持不变。' : '留空则沿用上面的 API Key；本地服务一般不需要。'}>
            <div className="flex gap-2">
              <input
                className="ui-input font-mono"
                type="password"
                autoComplete="off"
                value={ttsKey}
                onChange={(e) => setTtsKey(e.target.value)}
                placeholder={s.has_tts_key ? '••••••••（已保存）' : '与模型共用'}
              />
              {s.has_tts_key && (
                <button
                  type="button"
                  className="ui-btn ui-btn-ghost shrink-0 text-tone-error"
                  disabled={!!busy}
                  onClick={async () => {
                    try {
                      setS(await aiApi.save({ ...fields(), clear_tts_key: true }))
                      notify('已清除朗读 API Key')
                    } catch (e: any) {
                      setResult({ ok: false, text: e.message })
                    }
                  }}
                >
                  清除
                </button>
              )}
            </div>
          </Field>
          <div className="flex flex-wrap items-center gap-2">
            {previewVoice && (
            <button
              type="button"
              className="ui-btn"
              disabled={!!busy || preview === 'busy' || !s.tts_base_url}
              onClick={async () => {
                if (preview === 'playing') {
                  previewVoice.stop()
                  setPreview('')
                  return
                }
                setPreview('busy')
                setResult(null)
                try {
                  const saved = await aiApi.save({ ...fields(), api_key: key, asr_api_key: asrKey, tts_api_key: ttsKey })
                  setS(saved)
                  setKey('')
                  setAsrKey('')
                  setTtsKey('')
                  emitSettingsChanged('ai')
                  await previewVoice.play('你好呀。今天想听点什么？我们可以慢慢读，读到哪里，就聊到哪里。', () => setPreview('playing'))
                  setPreview('')
                } catch (e: any) {
                  setPreview('')
                  setResult({ ok: false, text: '试听失败：' + e.message })
                }
              }}
            >
              {preview === 'busy' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : preview === 'playing' ? <Square className="h-3.5 w-3.5" /> : <Headphones className="h-3.5 w-3.5" />}
              {preview === 'playing' ? '停止' : '保存并试听'}
            </button>
            )}
            <span className="text-[12px] text-muted">只在朗读时调用，按句发送正在朗读的文字。</span>
          </div>
        </div>
      </details>

      {result && (
        <div className={`flex items-start gap-2 rounded-md px-3 py-2 text-[12px] ${result.ok ? 'bg-tone-ok-soft text-tone-ok' : 'bg-tone-error-soft text-tone-error'}`}>
          {result.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0" /> : <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />}
          <span className="break-all">{result.text}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <div>
          {s.has_key && (
            <button type="button" className="ui-btn ui-btn-ghost text-tone-error" disabled={!!busy} onClick={clearKey}>
              {busy === 'clear' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              清除 API Key
            </button>
          )}
        </div>
        <div className="flex gap-2">
          <button type="button" className="ui-btn" disabled={!!busy} onClick={() => save(false)}>
            {busy === 'save' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || (!s.has_key && !key)} onClick={() => save(true)}>
            {busy === 'test' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存并测试
          </button>
        </div>
      </div>
    </div>
  )
}
