import { useEffect, useRef, type ComponentType, type ReactNode } from 'react'
import type { MountFn } from './store'
import type { PluginInfo } from './types'

/*
 * The plugin runtime's only dependency on the surrounding shell. A host (the kernel ShellApp, or a
 * product shell with its own routing, command palette, media player and dialogs) calls
 * configurePluginHost once before mounting <PluginHost />; every function below delegates to it.
 * Unconfigured parts degrade to no-ops so a minimal host still runs plugins.
 */

export type ApiInit = RequestInit & { timeoutMs?: number }

export interface UiLink {
  module?: string
  tab?: string
  ref?: string
}

export interface NotifyOptions {
  error?: boolean
  link?: UiLink
  actionLabel?: string
}

export interface ConfirmOption {
  id: string
  label: string
  hint?: string
  riskHint?: string
  defaultChecked?: boolean
  danger?: boolean
}

export interface ConfirmState {
  title: string
  description: string
  impactItems?: string[]
  /** Heading of impactItems. */
  impactTitle?: string
  options?: ConfirmOption[]
  confirmLabel?: string
  danger?: boolean
  /** Optional host-defined warning scene ID. */
  scene?: string
  onConfirm: (checked: Record<string, boolean>) => Promise<void> | void
  onCancel?: () => void
}

export interface CommandItem {
  id: string
  category: string
  title: string
  sub?: string
  keywords?: string[]
  badge?: string
  icon: any
  module: string
  run: () => void
}

export interface HostConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  extraCheck?: {
    label: string
    hint?: string
    riskHint?: string
    defaultChecked?: boolean
    danger?: boolean
  }
  confirmLabel?: string
  tone?: 'primary' | 'danger'
  scene?: string
}

export interface HostConfirmResult {
  confirmed: boolean
  extraChecked: boolean
}

export interface HostToastOptions {
  message: string
  tone?: 'ok' | 'info' | 'warn' | 'error'
  link?: UiLink
  actionLabel?: string
  duration?: number
}

export type SfxPreset = 'chime' | 'done'

export interface MediaTrack {
  id: string
  src?: string
  title?: string
  artist?: string
  cover?: string
  source?: string
  [k: string]: unknown
}

export interface PluginDrawerOptions {
  title: string
  subtitle?: string
  width?: number
  onClose?: () => void
  mount: MountFn<{ close: () => void }>
}

/** Flagship-compatible broker port (the kernel default wraps WorkbenchBrokerRuntime). */
export interface PluginBrokerPort {
  provide(
    providerId: string,
    spec: { id: string; title?: string; description?: string; effect?: 'read' | 'write' },
    handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any,
  ): () => void
  isAvailable(capabilityId: string): boolean
  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): () => void
  call<Res = any, Req = unknown>(
    capabilityId: string,
    input?: Req,
    opts?: { callerId?: string; callerGrants?: string[]; pluginEndpointBase?: string; timeoutMs?: number; signal?: AbortSignal },
  ): Promise<Res>
  contributeAction<TPayload = any>(c: {
    id: string
    contributorId: string
    target: string
    label: string
    title?: string
    icon?: string
    when?: (payload: TPayload) => boolean
    run: (payload: TPayload) => void | Promise<void>
  }): () => void
  contributeCard<TPayload = any>(c: {
    id: string
    contributorId: string
    target: string
    title: string
    pluginId: string
    mount: MountFn<any>
    when?: (payload: TPayload) => boolean
  }): () => void
  setLazyWakeHooks(hooks: { onCapability: (capId: string) => Promise<void>; onSlot: (slotId: string) => void }): void
}

export interface ShellApi {
  notify: (msg: string, opts?: boolean | NotifyOptions) => void
  confirm: (state: ConfirmState) => void
  /** The active module ID (commands switch to it before running). */
  module: string
  /** Opens the extension center on a tab ("plugins", "plugin:<id>", "connector:<id>", "connector:new", "bus"). */
  openConnectors: (tab?: string) => void
  openPanelSettings: (tab?: string) => void
}

export interface PluginNavItem {
  id: string
  label: string
  icon?: any
  badge?: number
  section?: string
}

/** Frame of a plugin / connector page: optional sub-view nav, a "manage" button, the page body. */
export interface PluginPageLayoutProps {
  nav?: { items: PluginNavItem[]; active: string; onSelect: (id: string) => void }
  meta: ReactNode
  children: ReactNode
}

export interface PluginHostServices {
  /** Prefix of local storage keys, Web Lock names and window events (the brand's storage prefix). */
  keyPrefix?: string
  PageLayout?: ComponentType<PluginPageLayoutProps>
  api?: <T>(path: string, init?: ApiInit) => Promise<T>
  formatTime?: (iso?: string) => string
  broker?: PluginBrokerPort
  media?: { api: () => any | null; snapshot: () => any; subscribe: (cb: () => void) => () => void }
  confirm?: (opts: HostConfirmOptions) => Promise<HostConfirmResult>
  toast?: (input: string | HostToastOptions) => void
  openPluginDrawer?: (plugin: PluginInfo, opts: PluginDrawerOptions) => () => void
  openLink?: (l?: UiLink) => void
  route?: {
    read: () => { module: string | null; tab: string }
    write: (module: string, tab: string) => void
    /** window event dispatched after route changes made without a hashchange */
    event?: string
    setKnownPluginPages?: (ids: string[]) => void
  }
  /** Subscribes to the host's live event stream (SSE) for the lifetime of a component. */
  useLiveEvent?: (handler: (ev: any) => void) => void
  useRegisterCommands?: (group: string, items: CommandItem[]) => void
  useShell?: () => ShellApi
}

let services: PluginHostServices = {}

/** Host-scoped name for local storage keys, locks and window events ("<prefix><rest>"). */
export function hostKey(rest: string): string {
  return (services.keyPrefix || 'workbench') + rest
}

export function pageLayout(): ComponentType<PluginPageLayoutProps> | undefined {
  return services.PageLayout
}

export function configurePluginHost(s: PluginHostServices) {
  services = { ...services, ...s }
}

// ---------------------------------------------------------------- HTTP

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
    if (!res.ok) throw new Error((data && typeof data === 'object' && data.error) || `HTTP ${res.status}`)
    return data as T
  } finally {
    if (timer) window.clearTimeout(timer)
  }
}

export function api<T>(path: string, init?: ApiInit): Promise<T> {
  return (services.api || defaultApi)<T>(path, init)
}

export function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${path}`
}

export function formatTime(iso?: string): string {
  if (services.formatTime) return services.formatTime(iso)
  if (!iso) return '—'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
}

// ---------------------------------------------------------------- broker

const noBroker: PluginBrokerPort = {
  provide: () => () => {},
  isAvailable: () => false,
  onAvailabilityChange: () => () => {},
  call: () => Promise.reject(new Error('ERR_CAPABILITY_UNAVAILABLE: 宿主未提供能力总线')),
  contributeAction: () => () => {},
  contributeCard: () => () => {},
  setLazyWakeHooks: () => {},
}

export const shellBroker: PluginBrokerPort = {
  provide: (...a) => (services.broker || noBroker).provide(...a),
  isAvailable: (id) => (services.broker || noBroker).isAvailable(id),
  onAvailabilityChange: (id, cb) => (services.broker || noBroker).onAvailabilityChange(id, cb),
  call: (id, input, opts) => (services.broker || noBroker).call(id, input, opts),
  contributeAction: (c) => (services.broker || noBroker).contributeAction(c),
  contributeCard: (c) => (services.broker || noBroker).contributeCard(c),
  setLazyWakeHooks: (h) => (services.broker || noBroker).setLazyWakeHooks(h),
}

// ---------------------------------------------------------------- media

export function getShellMediaApi(): any | null {
  return services.media?.api() ?? null
}

export function getShellMediaSnapshot(): any {
  return services.media?.snapshot() ?? { available: false, playing: false, track: null, queue: [], ambient: null }
}

export function subscribeShellMedia(cb: () => void): () => void {
  return services.media?.subscribe(cb) ?? (() => {})
}

// ---------------------------------------------------------------- dialogs

export function hostConfirm(opts: HostConfirmOptions): Promise<HostConfirmResult> {
  if (services.confirm) return services.confirm(opts)
  const ok = typeof window !== 'undefined' && window.confirm(`${opts.title}\n\n${opts.description}`)
  return Promise.resolve({ confirmed: ok, extraChecked: false })
}

export function hostToast(input: string | HostToastOptions) {
  services.toast?.(input)
}

export function hostOpenPluginDrawer(plugin: PluginInfo, opts: PluginDrawerOptions): () => void {
  return services.openPluginDrawer ? services.openPluginDrawer(plugin, opts) : () => {}
}

// ---------------------------------------------------------------- routing

export function openLink(l?: UiLink) {
  if (!l) return
  if (services.openLink) return services.openLink(l)
  const parts = [l.module, l.tab, l.ref].filter(Boolean).map((p) => encodeURIComponent(String(p)))
  if (parts.length) window.location.hash = `#${parts.join('/')}`
}

export const LOCATION_EVENT = 'workbench:location'

function routeEvent(): string {
  return services.route?.event || LOCATION_EVENT
}

export function readHash(): { module: string | null; tab: string } {
  if (services.route) return services.route.read()
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [first, second = ''] = raw.split('/')
  return { module: first ? decodeURIComponent(first) : null, tab: decodeURIComponent(second) }
}

export function writeHash(module: string, tab: string) {
  if (services.route) return services.route.write(module, tab)
  const next = `#${module}/${tab}`
  if (window.location.hash === next) return
  window.history.replaceState(null, '', next)
  window.dispatchEvent(new Event(routeEvent()))
}

export function setKnownPluginPages(ids: string[]) {
  services.route?.setKnownPluginPages?.(ids)
}

/** Subscribes to route changes (hashchange plus the host's in-app location event). */
export function onRouteChange(cb: () => void): () => void {
  const ev = routeEvent()
  window.addEventListener('hashchange', cb)
  window.addEventListener(ev, cb)
  return () => {
    window.removeEventListener('hashchange', cb)
    window.removeEventListener(ev, cb)
  }
}

// ---------------------------------------------------------------- React hooks

function useDefaultLiveEvent(handler: (ev: any) => void) {
  const ref = useRef(handler)
  ref.current = handler
  useEffect(() => {
    if (typeof EventSource === 'undefined') return
    const es = new EventSource('/api/events/stream')
    es.onmessage = (e) => {
      try {
        ref.current(JSON.parse(e.data))
      } catch {
        /* ignore malformed frames */
      }
    }
    return () => es.close()
  }, [])
}

export function useLiveEvent(handler: (ev: any) => void) {
  // The hook implementation is fixed for the app's lifetime (configured before first render).
  return (services.useLiveEvent || useDefaultLiveEvent)(handler)
}

export function useRegisterCommands(group: string, items: CommandItem[]) {
  return (services.useRegisterCommands || (() => {}))(group, items)
}

const fallbackShell: ShellApi = {
  notify: (msg, opts) => {
    const error = opts === true || (typeof opts === 'object' && opts?.error)
    services.toast ? services.toast({ message: msg, tone: error ? 'error' : 'info' }) : console[error ? 'error' : 'info'](msg)
  },
  confirm: (state) => {
    if (window.confirm(`${state.title}\n\n${state.description}`)) void state.onConfirm({})
    else state.onCancel?.()
  },
  module: 'plugins',
  openConnectors: (tab) => openLink({ module: 'settings', tab: 'extensions', ref: tab }),
  openPanelSettings: (tab) => openLink({ module: 'settings', tab }),
}

export function useShell(): ShellApi {
  return services.useShell ? services.useShell() : fallbackShell
}
