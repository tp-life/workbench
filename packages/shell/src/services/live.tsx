import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { hostKey, shellApi as api } from './host'
import { canonicalModule, isKnownModule, linkHref } from './routing'
import { startPolling } from './polling'

/*
 * The workbench's live layer: one EventSource (/api/events/stream) for the whole shell, plus the
 * aggregated workspace summary and the task tray state derived from it, and openLink — the one way
 * any part of the UI navigates (module pages, entity refs, shell dialogs).
 */

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown'

export interface UiLink {
  module: string
  tab?: string
  ref?: string
}

export interface Metric {
  key: string
  label: string
  value: string
  unit?: string
  tone?: Tone
}

export interface Alert {
  id: string
  severity: Tone
  title: string
  detail?: string
  link?: UiLink
}

export interface ModuleSummary {
  module_id: string
  title: string
  kind: 'builtin' | 'connector'
  state: Tone
  headline?: string
  metrics: Metric[]
  alerts: Alert[]
  error?: string
  updated_at: string
}

export type RuntimeState = 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'

export interface ServiceRuntime {
  kind: string
  scope: string
  ref: string
  name: string
  state: RuntimeState
  managed: boolean
  service_id?: string
  message?: string
}

export interface ConnectorState {
  id: string
  title: string
  enabled: boolean
  health: { state: 'ok' | 'error' | 'unknown' | 'disabled'; message?: string; version?: string }
  runtime: { state: RuntimeState; services: ServiceRuntime[] }
}

export interface WorkspaceLayout {
  order: string[]
  hidden: string[]
  spans?: Record<string, number>
  side?: string[]
}

export interface WorkspaceBlockSpec {
  id: string
  title: string
  default_span?: number
  priority?: number
  default_side?: boolean
  lead?: boolean
  feature_id?: string
}

export interface WorkspaceSummary {
  summaries: ModuleSummary[]
  blocks?: WorkspaceBlockSpec[]
  layout: WorkspaceLayout
  connectors: ConnectorState[]
  generated_at: string
}

export interface LiveTask {
  id: string
  kind: 'deploy' | 'init' | 'build' | 'install' | string
  module: string
  title: string
  status: 'running' | 'success' | 'error' | 'cancelled'
  stage?: string
  message?: string
  link?: UiLink
  started_at: string
  finished_at?: string
}

export interface ActivityItem {
  seq: number
  at: string
  type: string
  module: string
  severity: 'info' | 'ok' | 'warn' | 'error'
  title: string
  detail?: string
  link?: UiLink
  read: boolean
}

export interface LiveMessage {
  seq?: number
  type: string
  activity?: ActivityItem
  task?: LiveTask
  connector?: { id: string; state: string; prev?: string; message?: string }
  unread?: number
}

type Listener = (m: LiveMessage) => void

interface LiveApi {
  /** Latest workspace summary (null until the first load). */
  summary: WorkspaceSummary | null
  /** Debounced re-fetch (for bursts of events). */
  refreshSummary: () => void
  /** Immediate re-fetch (after the user changed something, e.g. the layout). */
  reloadSummary: () => Promise<void>
  /** Running and recently finished background tasks, newest first. */
  tasks: LiveTask[]
  unread: number
  connected: boolean
  /** Subscribe to every stream message; returns the unsubscribe function. */
  subscribe: (fn: Listener) => () => void
  /** Notification center drawer (shared so any page can open it). */
  centerOpen: boolean
  setCenterOpen: (open: boolean) => void
}

const LiveContext = createContext<LiveApi | null>(null)

export function useLive(): LiveApi {
  const ctx = useContext(LiveContext)
  if (!ctx) throw new Error('useLive must be used inside <LiveProvider>')
  return ctx
}

/** Calls handler for every live message; the latest handler is used without resubscribing. */
export function useLiveEvent(handler: Listener) {
  const { subscribe } = useLive()
  const ref = useRef(handler)
  ref.current = handler
  useEffect(() => subscribe((m) => ref.current(m)), [subscribe])
}

/** Summary of one module, if loaded. */
export function useModuleSummary(id: string): ModuleSummary | undefined {
  const { summary } = useLive()
  return summary?.summaries.find((s) => s.module_id === id)
}

const FINISHED_TTL = 10 * 60 * 1000
const SUMMARY_DEBOUNCE = 500
const SUMMARY_FALLBACK_POLL = 60_000
const MAX_BACKOFF = 30_000

function pruneTasks(list: LiveTask[]): LiveTask[] {
  const now = Date.now()
  return list
    .filter((t) => !t.finished_at || now - new Date(t.finished_at).getTime() < FINISHED_TTL)
    .sort((a, b) => new Date(b.started_at).getTime() - new Date(a.started_at).getTime())
}

/**
 * Owns the event stream. Mount it only while the panel is unlocked; onAuthLost is called when the
 * stream is refused so the shell can re-check the session (and show the lock screen).
 */
export function LiveProvider({ children, onAuthLost }: { children: ReactNode; onAuthLost?: () => void }) {
  const [summary, setSummary] = useState<WorkspaceSummary | null>(null)
  const [tasks, setTasks] = useState<LiveTask[]>([])
  const [unread, setUnread] = useState(0)
  const [connected, setConnected] = useState(false)
  const [centerOpen, setCenterOpen] = useState(false)
  const listeners = useRef(new Set<Listener>())
  const authLost = useRef(onAuthLost)
  authLost.current = onAuthLost

  // ---- summary (debounced & deduplicated) ----
  const summaryTimer = useRef<number | null>(null)
  const summaryInflight = useRef<Promise<void> | null>(null)
  const lastSummaryAt = useRef(0)
  const fetchSummary = useCallback((force = false): Promise<void> => {
    if (!force) {
      if (summaryInflight.current) return summaryInflight.current
      if (lastSummaryAt.current > 0 && Date.now() - lastSummaryAt.current < 2_000) {
        return Promise.resolve()
      }
    }
    let p: Promise<void> | null = null
    p = (async () => {
      try {
        const s = await api<WorkspaceSummary>('/api/workspace/summary')
        lastSummaryAt.current = Date.now()
        // Hosts without connector modules may omit the list.
        setSummary({ ...s, summaries: s.summaries || [], connectors: s.connectors || [] })
      } catch {
        // keep the previous summary; the stream / fallback poll retries
      } finally {
        if (summaryInflight.current === p) summaryInflight.current = null
      }
    })()
    summaryInflight.current = p
    return p
  }, [])
  const loadSummary = useCallback(() => fetchSummary(false), [fetchSummary])
  const reloadSummary = useCallback(() => fetchSummary(true), [fetchSummary])
  const refreshSummary = useCallback(() => {
    if (summaryTimer.current !== null) window.clearTimeout(summaryTimer.current)
    summaryTimer.current = window.setTimeout(() => {
      summaryTimer.current = null
      void fetchSummary(true)
    }, SUMMARY_DEBOUNCE)
  }, [fetchSummary])
  useEffect(() => {
    const stop = startPolling(loadSummary, SUMMARY_FALLBACK_POLL)
    return () => {
      stop()
      if (summaryTimer.current !== null) window.clearTimeout(summaryTimer.current)
    }
  }, [loadSummary])

  // ---- tasks ----
  const loadTasks = useCallback(async () => {
    try {
      const res = await api<{ tasks: LiveTask[] }>('/api/tasks')
      setTasks(pruneTasks(res.tasks || []))
    } catch {
      // ignore
    }
  }, [])
  useEffect(() => {
    const t = window.setInterval(() => setTasks((prev) => pruneTasks(prev)), 30_000)
    return () => window.clearInterval(t)
  }, [])

  // ---- stream ----
  useEffect(() => {
    let es: EventSource | null = null
    let lastId = ''
    let backoff = 1000
    let retry: number | null = null
    let stopped = false

    const handle = (m: LiveMessage) => {
      if (typeof m.unread === 'number') setUnread(m.unread)
      switch (m.type) {
        case 'hello':
          loadTasks()
          void loadSummary()
          break
        case 'reset':
          loadTasks()
          void reloadSummary()
          break
        case 'summary.invalidate':
          refreshSummary()
          break
        case 'task.started':
        case 'task.progress':
        case 'task.finished':
          if (m.task) {
            const t = m.task
            setTasks((prev) => pruneTasks([t, ...prev.filter((x) => x.id !== t.id)]))
          }
          break
      }
      listeners.current.forEach((fn) => {
        try {
          fn(m)
        } catch (err) {
          console.error('[live] listener failed', err)
        }
      })
    }

    const connect = () => {
      if (stopped) return
      // A new EventSource cannot send Last-Event-ID itself; pass the resume point explicitly.
      const url = '/api/events/stream' + (lastId ? `?last_id=${encodeURIComponent(lastId)}` : '')
      es = new EventSource(url)
      es.onopen = () => {
        backoff = 1000
        setConnected(true)
      }
      es.onmessage = (e) => {
        if (e.lastEventId) lastId = e.lastEventId
        try {
          handle(JSON.parse(e.data))
        } catch {
          // ignore malformed frames
        }
      }
      es.onerror = () => {
        setConnected(false)
        // While OPEN/CONNECTING the browser retries by itself; CLOSED means it gave up (e.g. 401).
        if (es && es.readyState === EventSource.CLOSED) {
          es.close()
          es = null
          authLost.current?.()
          retry = window.setTimeout(connect, backoff)
          backoff = Math.min(backoff * 2, MAX_BACKOFF)
        }
      }
    }
    connect()
    return () => {
      stopped = true
      if (retry !== null) window.clearTimeout(retry)
      es?.close()
    }
  }, [loadSummary, reloadSummary, loadTasks, refreshSummary])

  const subscribe = useCallback((fn: Listener) => {
    listeners.current.add(fn)
    return () => {
      listeners.current.delete(fn)
    }
  }, [])

  const value = useMemo<LiveApi>(
    () => ({ summary, refreshSummary, reloadSummary, tasks, unread, connected, subscribe, centerOpen, setCenterOpen }),
    [summary, refreshSummary, reloadSummary, tasks, unread, connected, subscribe, centerOpen],
  )
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>
}

/** Window event requesting a shell-level modal (settings center or extension center) to open. */
export function openPanelEvent(): string {
  return hostKey(':open-panel')
}

export type OpenPanelRequest = { kind: 'settings'; tab?: string; ref?: string } | { kind: 'connectors'; ref?: string }

/** Resolves a clickable destination for any activity item, including legacy records missing `link`. */
export function resolveActivityLink(a: Pick<ActivityItem, 'type' | 'module' | 'link'>): UiLink | undefined {
  if (a.link) {
    // Legacy notes conflict links placed the copy ID in `ref` instead of `tab` (#notes/{id}).
    if (a.link.module === 'notes' && !a.link.tab && a.link.ref) {
      return { module: 'notes', tab: a.link.ref }
    }
    return a.link
  }
  if (a.type === 'sync.proxyd_pending') {
    return { module: 'settings', tab: 'sync', ref: 'proxyd-preview' }
  }
  if (a.type === 'sync.conflict') {
    return { module: 'settings', tab: 'sync', ref: 'conflicts' }
  }
  if (a.module === 'sync' || a.type.startsWith('sync.')) {
    return { module: 'settings', tab: 'sync' }
  }
  if (a.module && isKnownModule(canonicalModule(a.module))) {
    return { module: a.module }
  }
  return undefined
}

export { linkHref }

/**
 * Cross-module events (open-ref, open-task, deploy-host, deploy-project) may target a builtin
 * module that has not been visited yet and is still downloading its lazy chunk. Queue those
 * events until `notifyModuleMounted` reports the target module mounted so nothing is dropped.
 */
const mountedModules = new Set<string>()
const pendingModuleEvents = new Map<string, { event: string; detail: unknown; at: number }[]>()
const PENDING_EVENT_TTL_MS = 5000

export function notifyModuleMounted(moduleId: string) {
  const target = canonicalModule(moduleId)
  mountedModules.add(target)
  const queued = pendingModuleEvents.get(target)
  if (!queued?.length) return
  pendingModuleEvents.delete(target)
  const now = Date.now()
  for (const item of queued) {
    if (now - item.at <= PENDING_EVENT_TTL_MS) {
      window.dispatchEvent(new CustomEvent(item.event, { detail: item.detail }))
    }
  }
}

/** Dispatches a window event once the target module is mounted (queued up to 5 s while its chunk loads). */
export function dispatchToModule(moduleId: string, event: string, detail: unknown) {
  const target = canonicalModule(moduleId)
  if (mountedModules.has(target)) {
    window.setTimeout(() => window.dispatchEvent(new CustomEvent(event, { detail })), 80)
    return
  }
  const list = pendingModuleEvents.get(target) || []
  list.push({ event, detail, at: Date.now() })
  pendingModuleEvents.set(target, list.slice(-5))
}

/** Navigates to a UI link (the shell and modules follow hash changes, or open shell modals). */
export function openLink(l?: UiLink) {
  if (!l) return
  if (l.module === 'settings') {
    // The shell validates the tab (unknown tabs open its first page).
    const detail: OpenPanelRequest = { kind: 'settings', tab: l.tab || 'general', ref: l.ref }
    window.dispatchEvent(new CustomEvent<OpenPanelRequest>(openPanelEvent(), { detail }))
    return
  }
  if (l.module === 'connectors') {
    const detail: OpenPanelRequest = { kind: 'connectors', ref: l.ref }
    window.dispatchEvent(new CustomEvent<OpenPanelRequest>(openPanelEvent(), { detail }))
    return
  }
  const normalized = l.module === 'notes' && !l.tab && l.ref ? { module: 'notes', tab: l.ref } : l
  const href = linkHref(normalized)
  if (window.location.hash !== href) window.location.hash = href
  // Entity references (e.g. a project task, schedule event, market symbol) go to the target module once it is active.
  if (normalized.ref) {
    const detail = { module: normalized.module, tab: normalized.tab, ref: normalized.ref }
    // Modules with a shell-level host (always mounted) are marked with notifyModuleMounted at startup.
    dispatchToModule(normalized.module, openRefEvent(), detail)
  }
}

/** Window event carrying the entity reference of an opened link: detail {module, tab, ref}. */
export function openRefEvent(): string {
  return hostKey(':open-ref')
}

/** Window event a module listens to in order to reopen the view of one of its tasks (e.g. a log modal). */
export function openTaskEvent(): string {
  return hostKey(':open-task')
}

/** Navigates to a task's module and asks it to reopen the task's own view. */
export function openTask(t: LiveTask) {
  openLink(t.link || { module: t.module })
  // Let the target module become active (and mount its lazy chunk if first visit) before handling.
  dispatchToModule(t.link?.module || t.module, openTaskEvent(), t)
}
