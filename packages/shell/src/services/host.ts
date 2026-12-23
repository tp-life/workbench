import { ApiError } from '@workbench/sdk'

/*
 * Shell-wide host configuration (kernel v0.4): the storage prefix every local key, Web Lock and
 * window event of the shell is derived from, and the HTTP client the services use.
 *
 * Configure it from a module imported before anything else (ES modules evaluate in import order),
 * so that no service reads the prefix before the distribution set it. Services call hostKey() at
 * use time, never at module load.
 */

export type ApiInit = RequestInit & { timeoutMs?: number }
export type ApiFetch = <T>(path: string, init?: ApiInit) => Promise<T>

export interface ShellHostConfig {
  /** Prefix of local storage keys, Web Lock names and window events (the brand's storage prefix). */
  keyPrefix?: string
  /** HTTP client for /api calls (default: fetch with JSON handling). */
  api?: ApiFetch
  /** Whether the page runs in the distribution's desktop shell (default: a Tauri webview). */
  isDesktop?: () => boolean
}

let cfg: ShellHostConfig = {}

export function configureShellHost(c: ShellHostConfig) {
  cfg = { ...cfg, ...c }
}

/** Host-scoped name: "<prefix><rest>" (flagship: hostKey('_audio_positions') → "dashbord_audio_positions"). */
export function hostKey(rest: string): string {
  return (cfg.keyPrefix || 'workbench') + rest
}

async function defaultApi<T>(path: string, init?: ApiInit): Promise<T> {
  const { timeoutMs, ...req } = init || {}
  const ctl = new AbortController()
  const timer = timeoutMs ? window.setTimeout(() => ctl.abort(), timeoutMs) : 0
  if (req.signal) req.signal.addEventListener('abort', () => ctl.abort(), { once: true })
  const headers = new Headers(req.headers)
  if (req.body && typeof req.body === 'string' && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  try {
    const res = await fetch(path, { credentials: 'same-origin', ...req, headers, signal: ctl.signal })
    const text = await res.text()
    let data: any = null
    try {
      data = text ? JSON.parse(text) : null
    } catch {
      data = text
    }
    if (res.status === 401) window.dispatchEvent(new Event(authLostEvent()))
    if (!res.ok) throw new ApiError((data && typeof data === 'object' && data.error) || `HTTP ${res.status}`, res.status, data)
    return data as T
  } finally {
    if (timer) window.clearTimeout(timer)
  }
}

/** The configured HTTP client. */
export function shellApi<T>(path: string, init?: ApiInit): Promise<T> {
  return (cfg.api || defaultApi)<T>(path, init)
}

/** Whether a distribution configured its own HTTP client. */
export function hasShellApi(): boolean {
  return !!cfg.api
}

/** WebSocket URL of a same-origin path. */
export function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${path}`
}

/** Window event the HTTP client fires when the session is gone (401). */
export function authLostEvent(): string {
  return hostKey(':auth-lost')
}

/** True inside the distribution's desktop shell (native dialogs, system notifications). */
export function isDesktop(): boolean {
  if (cfg.isDesktop) return cfg.isDesktop()
  if (typeof window === 'undefined') return false
  const t = (window as unknown as { __TAURI_INTERNALS__?: { invoke?: unknown } }).__TAURI_INTERNALS__
  return !!t && typeof t.invoke === 'function'
}

/** Whether the page shows its own browser notifications (the desktop shell sends system ones). */
export function pageNotificationsEnabled(): boolean {
  return !isDesktop()
}
