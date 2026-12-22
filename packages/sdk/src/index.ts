/**
 * @workbench/sdk — Unified TypeScript contracts for the Workbench Host Kernel:
 * - Manifest v2 (Capabilities, Typed Action & Shadow DOM Card Slots, Activation Events)
 * - Module Registration & Host Context (ctx.ui, ctx.media, ctx.events, ctx.capabilities, ctx.slots, ctx.collection, ctx.blobs)
 * - Live Capability & Slot Topology Snapshot Types
 * - Sandbox Iframe postMessage Bridge SDK (DashbordEmbed)
 */

import type { ComponentType, ReactNode } from 'react'

export type CleanupFn = () => void
export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown'

export interface BrandPayload {
  app_id: string
  app_name: string
  tagline?: string
  version: string
  session_cookie: string
  storage_prefix: string
  sync_prefix: string
  primary_color?: string
  default_theme: 'system' | 'light' | 'dark'
  logo_svg?: string
  profile: 'desktop' | 'server'
  allow_exec: boolean
  require_auth: boolean
}

export interface RouteTarget {
  module: string
  tab?: string
  ref?: string
}

// ---------------- Live SSE Event Stream Client ----------------

export interface WorkbenchLiveEvent<TPayload = any> {
  seq?: number
  type: string
  source?: string
  summary?: string
  detail?: string
  severity?: string
  link?: RouteTarget
  payload?: TPayload
  at?: string
}

export interface LiveEventClient {
  subscribe(cb: (ev: WorkbenchLiveEvent) => void): CleanupFn
}

// ---------------- Global 3-Track Media Service ----------------

export type MediaChannel = 'main' | 'ambient' | 'sfx'
export type SynthPreset = 'rain' | 'brown' | 'white' | 'waves' | 'chime' | 'focus-tone'

export interface MediaTrack {
  id: string
  src?: string
  /** Optional built-in WebAudio procedural generator ("rain" | "brown" | "white" | "waves" | "focus-tone") so demos & timers work offline. */
  synthPreset?: SynthPreset
  title: string
  subtitle?: string
  artist?: string
  artwork?: string
  sourceRoute?: RouteTarget
  rememberPosition?: boolean
}

export interface MediaServiceApi {
  mainTrack: MediaTrack | null
  mainStatus: 'idle' | 'loading' | 'playing' | 'paused' | 'error'
  ambientTrack: MediaTrack | null
  ambientPlaying: boolean
  ambientVolume: number
  autoDuck: boolean
  ducked: boolean
  volume: number
  playMain(track: MediaTrack, opts?: { startAt?: number }): void
  toggleMain(): void
  pauseMain(): void
  closeMain(): void
  playAmbient(track: MediaTrack): void
  stopAmbient(): void
  setAmbientVolume(v: number): void
  setAutoDuck(enabled: boolean): void
  playSfx(preset?: 'chime' | 'done'): void
  setVolume(v: number): void
}

// ---------------- Host Top-Level UI Delegation (ctx.ui) ----------------

export interface ConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  extraCheck?: { label: string; riskHint?: string; defaultChecked?: boolean }
  confirmLabel?: string
  tone?: 'primary' | 'danger'
}

export interface ToastActionButton {
  label: string
  onClick: () => void
}

export interface ToastOptions {
  tone?: 'ok' | 'info' | 'warn' | 'error'
  message: string
  detail?: string
  durationMs?: number
  link?: RouteTarget
  actionLabel?: string
  onAction?: () => void
  buttons?: ToastActionButton[]
}

export interface HostUIApi {
  confirm(opts: ConfirmOptions): Promise<{ confirmed: boolean; extraChecked: boolean }>
  openDrawer(opts: {
    title: string
    subtitle?: string
    width?: number
    render: (props: { close: () => void }) => ReactNode
  }): CleanupFn
  toast(opts: ToastOptions): void
}

// ---------------- Bidirectional Capability & Slot Broker ----------------

export interface ActionSlotContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  label: string
  icon?: string
  when?: (payload: TPayload) => boolean
  run: (payload: TPayload, ctx: WorkbenchModuleContext) => void | Promise<void>
}

export interface CardSlotContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  title: string
  /** Optional CSS injected into the isolated ShadowRoot alongside inherited --color-* / --radius-* tokens. */
  shadowCss?: string
  when?: (payload: TPayload) => boolean
  mount: (
    shadowRoot: ShadowRoot,
    container: HTMLElement,
    payload: TPayload,
    ctx: WorkbenchModuleContext,
  ) => CleanupFn | void
}

export interface BrokerCapabilityStatus {
  id: string
  title: string
  description?: string
  effect?: string
  visibility?: string
  required_host_cap?: string
  permission_label?: string
  provider_id: string
  available: boolean
  call_count: number
  last_called_at?: string
  last_caller?: string
  consumers: string[]
}

export interface BrokerSlotTopology {
  id: string
  title: string
  kind: string
  description?: string
  owner_id: string
  owner_available: boolean
  contributions: {
    contributor_id: string
    contribution: {
      target: string
      id: string
      label: string
      icon?: string
      kind?: string
    }
  }[]
}

export interface BrokerTopologySnapshot {
  capabilities: BrokerCapabilityStatus[]
  slots: BrokerSlotTopology[]
  stats: {
    total_capabilities: number
    available_capabilities: number
    total_slots: number
    total_calls: number
  }
}

/**
 * Bidirectional Capability Broker client.
 *
 * Cross-module UI Delegation (Level-3) Convention:
 * Modules that expose rich native interactive dialogs/pickers (such as `projects.open_task_editor.v1`)
 * register a frontend capability via `ctx.capabilities.provide('<module>.open_<entity>.v1', handler)`
 * inside `setup(ctx)` and return a Promise resolving to `{ saved: boolean; data?: T }` (or `null` if cancelled).
 * Consumers check `ctx.capabilities.isAvailable(...)` and fall back gracefully when the provider is absent.
 */
export interface CapabilityBrokerClient {
  provide<Req = any, Res = any>(
    capabilityId: string,
    handler: (input: Req, meta: { callerId: string }) => Promise<Res> | Res,
  ): CleanupFn
  isAvailable(capabilityId: string): boolean
  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn
  call<Req = any, Res = any>(capabilityId: string, input?: Req, opts?: { timeoutMs?: number }): Promise<Res>
  getTopology(): BrokerTopologySnapshot | null
  refreshTopology(): Promise<BrokerTopologySnapshot | null>
}

export interface CommandRegistryClient {
  /** Dynamically registers commands into the host Command Palette (⌘K) until the returned cleanup is invoked. */
  register(items: CommandSpec[]): CleanupFn
}

export interface SlotRegistryClient {
  contributeAction<TPayload = any>(contribution: ActionSlotContribution<TPayload>): CleanupFn
  getActions<TPayload = any>(targetSlot: string, payload?: TPayload): ActionSlotContribution<TPayload>[]
  contributeCard<TPayload = any>(contribution: CardSlotContribution<TPayload>): CleanupFn
  getCards<TPayload = any>(targetSlot: string, payload?: TPayload): CardSlotContribution<TPayload>[]
  subscribe(cb: () => void): CleanupFn
}

// ---------------- Tier 2 Structured Sync Collection & Content-Addressed Blobs ----------------

/**
 * One structured record of a module's collection (module_records). The same shape is returned by
 * ctx.collection(), the plugin ctx.db.collection() and the Settings Center data explorer.
 */
export interface CollectionRecord<T = Record<string, any>> {
  id: string
  module_id: string
  collection: string
  data: T
  /** Names of the record's sealed secrets (module UIs can write secrets but never read them back). */
  secrets_set?: string[]
  idx_str_1?: string
  idx_str_2?: string
  idx_num_1?: number
  search_text?: string
  local_only?: boolean
  field_hlcs?: Record<string, string>
  created_at: string
  updated_at: string
}

export interface CollectionWriteOptions {
  idxStr1?: string
  idxStr2?: string
  idxNum1?: number
  searchText?: string
  /** Sealed, write-only values; synced only with the sync_credentials switch on. */
  secrets?: Record<string, string>
}

export interface CollectionClient<T = Record<string, any>> {
  list(filter?: {
    idxStr1?: string
    idxStr2?: string
    num1Min?: number
    num1Max?: number
    q?: string
    orderBy?: 'updated_desc' | 'updated_asc' | 'created_desc' | 'num1_desc' | 'num1_asc' | 'id_asc'
    limit?: number
    offset?: number
  }): Promise<{ items: CollectionRecord<T>[]; total: number }>
  get(recordId: string): Promise<CollectionRecord<T> | null>
  /** Creates or replaces the record. localOnly keeps it on this device (never synced). */
  put(recordId: string, data: T, opts?: CollectionWriteOptions & { localOnly?: boolean }): Promise<CollectionRecord<T>>
  /** Merges top-level fields (null deletes a field); only changed fields advance their sync clocks. */
  patch(
    recordId: string,
    partial: Partial<T>,
    opts?: CollectionWriteOptions & { clearSecrets?: string[] },
  ): Promise<CollectionRecord<T>>
  remove(recordId: string): Promise<boolean>
}

export interface BlobUploadResult {
  sha256: string
  module_id: string
  size: number
  mime: string
  /** Whether a sealed copy reached the sync bucket. */
  synced: boolean
  url: string
}

export interface BlobStoreClient {
  put(data: Blob | ArrayBuffer | Uint8Array, mimeType?: string): Promise<BlobUploadResult>
  url(sha256: string): string
}

export interface WorkbenchModuleContext {
  readonly moduleId: string
  readonly brand: BrandPayload
  readonly theme: 'light' | 'dark'
  readonly ui: HostUIApi
  readonly media: MediaServiceApi
  readonly events: LiveEventClient
  readonly capabilities: CapabilityBrokerClient
  readonly slots: SlotRegistryClient
  readonly commands: CommandRegistryClient
  readonly blobs: BlobStoreClient
  navigate(target: RouteTarget): void
  collection<T = Record<string, any>>(name: string): CollectionClient<T>
  apiFetch<T = any>(path: string, init?: RequestInit): Promise<T>
}

// ---------------- Declarative Module UI Registration ----------------

export interface NavItemSpec {
  id: string
  label: string
  badge?: string | number
}

export interface CommandSpec {
  id: string
  title: string
  sub?: string
  run: (ctx: WorkbenchModuleContext) => void
}

export interface WorkbenchPageProps {
  ctx: WorkbenchModuleContext
  activeTab: string
  activeRef?: string
  /** True while this module page is currently visible; false while kept alive in the background. */
  active?: boolean
  onSelectTab: (tab: string) => void
  onClearRef?: () => void
}

export interface WorkbenchModuleUI {
  id: string
  title: string
  subtitle?: string
  icon?: string
  /** Optional custom React icon component for the primary rail (takes precedence over icon string lookup). */
  iconComponent?: ComponentType<{ size?: number }>
  group?: string
  /** When true, Page renders full-bleed inside the shell stage (e.g. using ModuleSidebarLayout with its own stateful secondary sidebar). */
  fullBleed?: boolean
  /** Optional lazy activation triggers (defaults to onPage:<id>). */
  activationEvents?: string[]
  navItems?: NavItemSpec[]
  commands?: CommandSpec[]
  /** Called once when the module is activated to register capabilities, background reminder listeners, or cross-module slot actions. */
  setup?: (ctx: WorkbenchModuleContext) => CleanupFn | void
  Page?: ComponentType<WorkbenchPageProps>
  /** Optional code-split page loader; mounted lazily on first visit and kept alive across route switches. */
  lazyPage?: () => Promise<{ default: ComponentType<WorkbenchPageProps> }>
  SettingsPane?: ComponentType<{ ctx: WorkbenchModuleContext }>
  HomeWidgets?: Record<string, ComponentType<{ ctx: WorkbenchModuleContext; span: number }>>
}

// ---------------- Sandbox Iframe postMessage Bridge SDK ----------------

export interface EmbedBridgeConnection {
  getTheme(): 'light' | 'dark'
  onThemeChange(cb: (theme: 'light' | 'dark') => void): CleanupFn
  notify(title: string, detail?: string): void
  callCapability<Req = any, Res = any>(capabilityId: string, input: Req, opts?: { timeoutMs?: number }): Promise<Res>
  destroy(): void
}

function isSafeCssVarName(name: string): boolean {
  return /^--[a-zA-Z0-9_-]{1,64}$/.test(name)
}

function isSafeCssVarValue(val: unknown): val is string {
  if (typeof val !== 'string') return false
  const trimmed = val.trim()
  return Boolean(trimmed && trimmed.length <= 256 && !/[;{}<>\\]/.test(trimmed))
}

export function connectEmbedBridge(targetOrigin = '*'): Promise<EmbedBridgeConnection> {
  return new Promise((resolve) => {
    let currentTheme: 'light' | 'dark' = 'light'
    const listeners = new Set<(t: 'light' | 'dark') => void>()
    const pending = new Map<string, { resolve: (v: any) => void; reject: (e: Error) => void; timer: ReturnType<typeof setTimeout> }>()
    let nonce = ''
    let activeNs: 'dashbord-embed-v1' | 'workbench-embed-v1' = 'workbench-embed-v1'

    const applyTokens = (tokens: unknown) => {
      if (!tokens || typeof tokens !== 'object' || typeof document === 'undefined') return
      for (const [k, v] of Object.entries(tokens as Record<string, unknown>)) {
        if (isSafeCssVarName(k) && isSafeCssVarValue(v)) {
          document.documentElement.style.setProperty(k, v.trim())
        }
      }
    }

    const onMessage = (ev: MessageEvent) => {
      if (!ev || typeof window === 'undefined' || ev.source !== window.parent) return
      const msg = ev.data
      if (!msg || typeof msg !== 'object') return
      if (msg.ns !== 'workbench-embed-v1' && msg.ns !== 'dashbord-embed-v1') return

      if (msg.type === 'init') {
        const incomingNonce = String(msg.channelNonce || msg.nonce || '')
        if (!incomingNonce) return
        if (nonce && incomingNonce !== nonce) return
        nonce = incomingNonce
        activeNs = msg.ns
        currentTheme = msg.theme === 'dark' ? 'dark' : 'light'
        if (typeof document !== 'undefined') {
          document.documentElement.dataset.theme = currentTheme
        }
        applyTokens(msg.cssVars || msg.tokens)
        resolve(conn)
        return
      }

      const msgNonce = String(msg.channelNonce || msg.nonce || '')
      if (!nonce || msgNonce !== nonce) return

      if (msg.type === 'theme') {
        currentTheme = msg.theme === 'dark' ? 'dark' : 'light'
        if (typeof document !== 'undefined') {
          document.documentElement.dataset.theme = currentTheme
        }
        applyTokens(msg.cssVars || msg.tokens)
        listeners.forEach((fn) => {
          try {
            fn(currentTheme)
          } catch {
            // isolate listener errors
          }
        })
      } else if ((msg.type === 'rpc-result' || msg.type === 'rpc-reply') && msg.reqId) {
        const req = pending.get(msg.reqId)
        if (req) {
          pending.delete(msg.reqId)
          clearTimeout(req.timer)
          if (msg.ok === false || msg.error) req.reject(new Error(String(msg.error || 'Host RPC error')))
          else req.resolve(msg.result)
        }
      }
    }

    window.addEventListener('message', onMessage)

    const conn: EmbedBridgeConnection = {
      getTheme: () => currentTheme,
      onThemeChange: (cb) => {
        listeners.add(cb)
        return () => listeners.delete(cb)
      },
      notify: (title, detail) => {
        if (!nonce || !window.parent || window.parent === window) return
        if (activeNs === 'dashbord-embed-v1') {
          window.parent.postMessage(
            { ns: activeNs, channelNonce: nonce, type: 'rpc', reqId: Math.random().toString(36).slice(2), method: 'notify', params: { title, detail } },
            targetOrigin,
          )
        } else {
          window.parent.postMessage({ ns: activeNs, nonce, type: 'notify', title, detail }, targetOrigin)
        }
      },
      callCapability: (capabilityId, input, opts) => {
        if (!nonce || !window.parent || window.parent === window) {
          return Promise.reject(new Error('Embed bridge not initialized'))
        }
        const reqId = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : Math.random().toString(36).slice(2)
        const waitMs = opts?.timeoutMs && opts.timeoutMs > 0 ? opts.timeoutMs : 15000
        return new Promise((res, rej) => {
          const timer = setTimeout(() => {
            if (!pending.has(reqId)) return
            pending.delete(reqId)
            rej(new Error(`Embed capability call timeout: ${capabilityId}`))
          }, waitMs)
          pending.set(reqId, { resolve: res, reject: rej, timer })
          if (activeNs === 'dashbord-embed-v1') {
            window.parent.postMessage(
              { ns: activeNs, channelNonce: nonce, type: 'rpc', reqId, method: 'capabilities.call', params: { capability: capabilityId, input, timeoutMs: opts?.timeoutMs } },
              targetOrigin,
            )
          } else {
            window.parent.postMessage(
              { ns: activeNs, nonce, type: 'call-cap', reqId, capabilityId, input },
              targetOrigin,
            )
          }
        })
      },
      destroy: () => {
        window.removeEventListener('message', onMessage)
        pending.forEach((p) => {
          clearTimeout(p.timer)
          p.reject(new Error('Embed bridge destroyed'))
        })
        pending.clear()
        listeners.clear()
      },
    }

    if (window.parent && window.parent !== window) {
      window.parent.postMessage({ ns: 'workbench-embed-v1', type: 'ready' }, targetOrigin)
      window.parent.postMessage({ ns: 'dashbord-embed-v1', type: 'hello', sdkVersion: '1.0.0' }, targetOrigin)
    }
  })
}
