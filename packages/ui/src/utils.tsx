import { lazy, Suspense, useEffect, useState, type ComponentType, type ReactNode } from 'react'

// Small helpers shared by every shell and module (moved from the flagship web/src/ui, kernel v0.4).

/**
 * Copies text to the clipboard. navigator.clipboard only exists in secure contexts (HTTPS or
 * localhost): on a panel reached over plain HTTP it is undefined, so fall back to execCommand.
 * Never rejects; resolves false when both paths fail.
 */
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // fall through to the legacy path
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

export const COPY_FAILED = '复制失败，请手动选择文本复制'

export interface DiffLine {
  kind: 'same' | 'add' | 'del'
  text: string
}

/** Simple LCS line diff between two multi-line strings (capped for huge inputs). */
export function computeLineDiff(oldText: string, newText: string): DiffLine[] {
  const a = oldText.split('\n')
  const b = newText.split('\n')
  if (a.length * b.length > 400_000) {
    return [...a.map((text): DiffLine => ({ kind: 'del', text })), ...b.map((text): DiffLine => ({ kind: 'add', text }))]
  }
  const m = a.length
  const n = b.length
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array(n + 1).fill(0))
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const out: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      out.push({ kind: 'same', text: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ kind: 'del', text: a[i] })
      i++
    } else {
      out.push({ kind: 'add', text: b[j] })
      j++
    }
  }
  while (i < m) out.push({ kind: 'del', text: a[i++] })
  while (j < n) out.push({ kind: 'add', text: b[j++] })
  return out
}

export interface FieldDiffRow {
  key: string
  localValue: unknown
  remoteValue: unknown
  changed: boolean
}

function stableStringify(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v !== 'object') return JSON.stringify(v)
  if (Array.isArray(v)) return '[' + v.map(stableStringify).join(',') + ']'
  const obj = v as Record<string, unknown>
  const keys = Object.keys(obj).sort()
  return '{' + keys.map((k) => JSON.stringify(k) + ':' + stableStringify(obj[k])).join(',') + '}'
}

/** Computes a per-field comparison between two JSON object snapshots. */
export function computeFieldDiff(localObj: unknown, remoteObj: unknown): FieldDiffRow[] {
  const loc = localObj && typeof localObj === 'object' && !Array.isArray(localObj) ? (localObj as Record<string, unknown>) : {}
  const rem = remoteObj && typeof remoteObj === 'object' && !Array.isArray(remoteObj) ? (remoteObj as Record<string, unknown>) : {}
  const keySet = new Set<string>([...Object.keys(loc), ...Object.keys(rem)])
  const ignored = new Set(['created_at', 'field_ts', 'has_secrets', 'has_secret'])
  const rows: FieldDiffRow[] = []
  for (const key of keySet) {
    if (ignored.has(key)) continue
    const lv = loc[key]
    const rv = rem[key]
    rows.push({
      key,
      localValue: lv,
      remoteValue: rv,
      changed: stableStringify(lv) !== stableStringify(rv),
    })
  }
  rows.sort((a, b) => {
    if (a.changed !== b.changed) return a.changed ? -1 : 1
    return a.key.localeCompare(b.key)
  })
  return rows
}

/** Formats any JSON field value into a compact readable string. */
export function formatDiffValue(v: unknown): string {
  if (v === undefined || v === null || v === '') return '（空）'
  if (typeof v === 'boolean') return v ? '是' : '否'
  if (typeof v === 'string' || typeof v === 'number') return String(v)
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return String(v)
  }
}

/**
 * A component whose code loads on its first render (showing `fallback`, or what it returns for the props, meanwhile). Hosts use it for the
 * components they hand to modules, so that code stays out of the entry chunk until something renders it.
 */
export function lazyComponent<P extends object>(load: () => Promise<ComponentType<P>>, fallback: ReactNode | ((props: P) => ReactNode) = null): ComponentType<P> {
  const Lazy = lazy(() => load().then((C) => ({ default: C }))) as unknown as ComponentType<P>
  return function LazyComponent(props: P) {
    return (
      <Suspense fallback={typeof fallback === 'function' ? fallback(props) : fallback}>
        <Lazy {...props} />
      </Suspense>
    )
  }
}

/**
 * Mounts a code-split dialog on first open and keeps it mounted afterwards, like the always-mounted
 * dialogs it replaces (they render nothing while closed). `when` is the dialog's open condition; the
 * chunk is only downloaded the first time it becomes true.
 */
export function LazyMount({ when, children }: { when: boolean; children: ReactNode }) {
  const [opened, setOpened] = useState(when)
  if (when && !opened) setOpened(true)
  return opened || when ? <Suspense fallback={null}>{children}</Suspense> : null
}

/** Below this width the module panel floats over the content (see ShellApi.compactLayout). */
export const COMPACT_QUERY = '(max-width: 1023.98px)'

/** Below this width the shell switches to mobile navigation (drawer + bottom tab bar, full-width canvas). */
export const MOBILE_QUERY = '(max-width: 767.98px)'

export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(() => (typeof window !== 'undefined' && window.matchMedia ? window.matchMedia(query).matches : false))
  useEffect(() => {
    if (!window.matchMedia) return
    const mql = window.matchMedia(query)
    const on = () => setMatches(mql.matches)
    on()
    mql.addEventListener('change', on)
    return () => mql.removeEventListener('change', on)
  }, [query])
  return matches
}

export const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent)
/** Name of the main modifier key on this platform. */
export const MOD_LABEL = IS_MAC ? '⌘' : 'Ctrl'

// ---------------------------------------------------------------- formatting

/** "刚刚" / "N 分钟前" / "N 小时前", then "MM-DD HH:mm". */
export function fmtAgo(iso?: string): string {
  if (!iso) return ''
  const t = new Date(iso).getTime()
  const s = Math.max(0, Math.round((Date.now() - t) / 1000))
  if (s < 45) return '刚刚'
  if (s < 3600) return `${Math.round(s / 60)} 分钟前`
  if (s < 86400) return `${Math.round(s / 3600)} 小时前`
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** "0 B" / "512 B" / "1.5 KB" … "GB". */
export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

/** Local date and time (24h), "—" when empty. */
export function formatTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}
