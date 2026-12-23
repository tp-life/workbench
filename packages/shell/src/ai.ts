import { shellApi } from './services/host'

/* AI model settings and calls shared by modules and the settings center (GET/PUT /api/ai/*). */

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

// The distribution's HTTP client (flagship: its api() with session handling).
function aiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  return shellApi<T>(path, init)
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
