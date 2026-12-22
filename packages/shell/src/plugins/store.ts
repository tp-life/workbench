import { useSyncExternalStore } from 'react'
import { api } from './host'
import type { CleanupFn, DashbordPluginContext, DockBadge, DynamicConnectorInfo, MountProps, NoteRefHandler, PageNavItem, PluginCommand, PluginInfo, PluginManifest } from './types'

/*
 * Frontend plugin registry (docs/plans/Dashbord 插件系统架构设计方案.md §6.1).
 *
 * Holds the installed plugin list (GET /api/plugins) and, per plugin, what its activate() registered:
 * page / widgets / right dock / settings panel / note references / ⌘K commands. React reads it with
 * usePlugins(); the runtime (runtime.ts) writes it. Every registration is replaced wholesale when the
 * plugin is deactivated, so a crashing or disabled plugin leaves nothing behind.
 */

export type MountFn<T = any> = (props: MountProps<T>) => CleanupFn | void

export interface PluginRuntime {
  status: 'idle' | 'registered' | 'loading' | 'active' | 'error'
  activatedBy?: string
  error?: string
  page?: MountFn
  pageNav?: { items: PageNavItem[]; active: string; onSelect: (id: string) => void }
  widgets: Record<string, MountFn>
  dock?: MountFn
  dockBadge?: DockBadge | null
  settings?: MountFn
  noteRefs: Record<string, NoteRefHandler>
  commands: PluginCommand[]
}

export interface PluginsState {
  /** Installed plugins followed by dynamic external connectors (kind "connector"), which share the runtime. */
  plugins: PluginInfo[]
  /** Installed frontend plugins only. */
  installed: PluginInfo[]
  /** Dynamic external connectors (GET /api/connectors/dynamic). */
  connectors: DynamicConnectorInfo[]
  connectorsLoaded: boolean
  connectorPermLabels: Record<string, string>
  /** False in server mode without the private network capability (loopback / LAN targets refused). */
  privateNet: boolean
  loaded: boolean
  permLabels: Record<string, string>
  hostVersion: string
  runtime: Record<string, PluginRuntime>
}

let state: PluginsState = {
  plugins: [],
  installed: [],
  connectors: [],
  connectorsLoaded: false,
  connectorPermLabels: {},
  privateNet: true,
  loaded: false,
  permLabels: {},
  hostVersion: '',
  runtime: {},
}
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((l) => l())
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

export function getPluginsState(): PluginsState {
  return state
}

export function usePlugins(): PluginsState {
  return useSyncExternalStore(subscribe, getPluginsState)
}

export function subscribePlugins(l: () => void): () => void {
  return subscribe(l)
}

export const emptyRuntime = (): PluginRuntime => ({ status: 'idle', widgets: {}, noteRefs: {}, commands: [] })

export function updateRuntime(id: string, fn: (r: PluginRuntime) => PluginRuntime) {
  const cur = state.runtime[id] || emptyRuntime()
  state = { ...state, runtime: { ...state.runtime, [id]: fn(cur) } }
  emit()
}

export function clearRuntime(id: string, patch: Partial<PluginRuntime> = {}) {
  state = { ...state, runtime: { ...state.runtime, [id]: { ...emptyRuntime(), ...patch } } }
  emit()
}

/** Placeholder manifest of a connector whose manifest was never fetched on this device (pending). */
function placeholderManifest(c: DynamicConnectorInfo): PluginManifest {
  return { manifest_version: 1, id: c.id, name: c.name || c.id, version: '', entry: '', permissions: [], host_permissions: [], contributes: { page: { title: c.name || c.id, icon: 'plug' } } }
}

/** A dynamic connector in the shape the plugin runtime and shell understand. */
export function connectorAsPlugin(c: DynamicConnectorInfo): PluginInfo {
  const manifest = c.manifest || placeholderManifest(c)
  return {
    kind: 'connector',
    connector: c,
    id: c.id,
    name: c.name || manifest.name || c.id,
    version: c.version || manifest.version || '',
    description: manifest.description || '外部连接器',
    author: manifest.author || '',
    source: 'local',
    // Pending connectors stay in the rail (placeholder page with "在本机启用"); disabled ones leave it.
    enabled: c.local_state !== 'disabled',
    manifest,
    granted_perms: c.granted_perms,
    granted_hosts: c.granted_hosts,
    allow_local_network: false,
    install_state: c.local_state === 'enabled' && c.manifest ? 'ready' : 'local_only',
    reload_nonce: c.ui_nonce,
    asset_base: c.asset_base,
    installed_at: c.created_at,
    updated_at: c.updated_at,
  }
}

/** Whether a plugin entry is a dynamic external connector. */
export const isConnector = (p: Pick<PluginInfo, 'kind'> | undefined): boolean => p?.kind === 'connector'

/** The extension-center focus / layout prefix of an entry: "plugin:<id>" or "connector:<id>". */
export const extKey = (p: Pick<PluginInfo, 'kind' | 'id'>): string => `${isConnector(p) ? 'connector' : 'plugin'}:${p.id}`

function merge(next: Partial<PluginsState>) {
  const s = { ...state, ...next }
  s.plugins = [...s.installed, ...s.connectors.filter((c) => !s.installed.some((p) => p.id === c.id)).map(connectorAsPlugin)]
  state = s
  emit()
}

let inflight: Promise<void> | null = null

/** Re-fetches the installed plugin list (coalesced). */
export function refreshPlugins(): Promise<void> {
  if (inflight) return inflight
  inflight = api<{ plugins: PluginInfo[]; perm_labels: Record<string, string>; host_version: string }>('/api/plugins')
    .then((r) => {
      merge({ installed: r.plugins || [], permLabels: r.perm_labels || {}, hostVersion: r.host_version || '', loaded: true })
    })
    .catch(() => {
      // Locked or offline: keep what we have; mark loaded so the shell does not wait forever.
      if (!state.loaded) merge({ loaded: true })
    })
    .finally(() => {
      inflight = null
    })
  return inflight
}

let connInflight: Promise<void> | null = null
let connAgain = false

/** Re-fetches the dynamic connector list (coalesced; a request during a fetch schedules one more). */
export function refreshConnectors(): Promise<void> {
  if (connInflight) {
    connAgain = true
    return connInflight
  }
  connInflight = api<{ connectors: DynamicConnectorInfo[]; perm_labels: Record<string, string>; private_net: boolean }>('/api/connectors/dynamic')
    .then((r) => {
      merge({ connectors: r.connectors || [], connectorPermLabels: r.perm_labels || {}, privateNet: r.private_net !== false, connectorsLoaded: true })
    })
    .catch(() => {
      if (!state.connectorsLoaded) merge({ connectorsLoaded: true })
    })
    .finally(() => {
      connInflight = null
      if (connAgain) {
        connAgain = false
        void refreshConnectors()
      }
    })
  return connInflight
}

/** Replaces one connector in the list (after a write that returned its new view). */
export function putConnector(c: DynamicConnectorInfo) {
  const exists = state.connectors.some((x) => x.id === c.id)
  merge({ connectors: exists ? state.connectors.map((x) => (x.id === c.id ? c : x)) : [...state.connectors, c] })
}

/** Resolves once any in-flight plugin-list refresh has been applied (immediately when none is). */
export function pluginsSettled(): Promise<void> {
  return Promise.all([inflight, connInflight]).then(() => undefined)
}

/** Plugins whose page should appear in the rail (enabled, installed here, contributes a page). */
export function pagePlugins(s: PluginsState = state): PluginInfo[] {
  return s.plugins.filter((p) => p.enabled && p.manifest?.contributes?.page)
}

// The context a plugin received in activate() is handed to each of its mounts.
const contexts = new Map<string, DashbordPluginContext>()
export function setPluginContext(id: string, ctx: DashbordPluginContext | null) {
  if (ctx) contexts.set(id, ctx)
  else contexts.delete(id)
}
export function getPluginContext(id: string): DashbordPluginContext | undefined {
  return contexts.get(id)
}

export const SAFE_MODE = typeof window !== 'undefined' && new URLSearchParams(window.location.search).get('safe_mode') === '1'
