import { api, wsUrl } from './host'
import { getShellMediaApi, getShellMediaSnapshot, subscribeShellMedia, type MediaTrack } from './host'
import { hostConfirm, hostOpenPluginDrawer, hostToast } from './host'
import { shellBroker } from './host'
import { openLink, hostKey } from './host'
import { clearRuntime, getPluginsState, isConnector, pluginsSettled, SAFE_MODE, setPluginContext, subscribePlugins, updateRuntime, type MountFn } from './store'
import type {
  CleanupFn,
  ConnectorChannel,
  ConnectorRuntimeInfo,
  ConnectorStatusInfo,
  DashbordPluginContext,
  DashbordPluginModule,
  FetchInit,
  FetchResult,
  NetFetchInit,
  PluginActionSlotContribution,
  PluginBlobMeta,
  PluginCapabilityCallOptions,
  PluginCardSlotContribution,
  PluginCollection,
  PluginInfo,
  PluginMediaTrack,
  PluginRecord,
  PluginRecordChangeEvent,
  PluginRecordPatchOptions,
  PluginRecordPutOptions,
  PluginRecordQuery,
  StorageChange,
} from './types'

/*
 * Plugin runtime (docs/plans/Dashbord 插件系统架构设计方案.md §6.1–6.4).
 *
 * Every enabled, installed plugin is imported as a native ES module from /plugins/<id>/<version>/<entry>
 * (with ?v=<reload nonce> for dev reloads) and activated in parallel (Promise.allSettled): one failing
 * or hanging plugin never blocks the others or the shell. A plugin is re-activated when its version,
 * reload nonce, enabled flag or grants change. ?safe_mode=1 loads no plugin at all.
 */

/** Identifies this browser tab: the host echoes it on KV change events so a tab ignores its own writes. */
export const TAB_ID = typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : String(Math.random()).slice(2)

const ACTIVATE_TIMEOUT = 10_000

interface Active {
  sig: string
  cleanup?: CleanupFn | void
  mod?: DashbordPluginModule
  disposers: Set<CleanupFn>
}

const active = new Map<string, Active>()
const storageListeners = new Map<string, Set<(ev: StorageChange) => void>>()
const collectionListeners = new Map<string, Set<{ collection: string; cb: (ev: PluginRecordChangeEvent) => void }>>()
const hostListeners = new Map<string, Set<{ type: string; cb: (p: unknown) => void }>>()
const themeListeners = new Set<(t: 'light' | 'dark') => void>()

// ---------------------------------------------------------------- theme

export function currentTheme(): 'light' | 'dark' {
  return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light'
}

let themeObserver: MutationObserver | null = null
function watchTheme() {
  if (themeObserver) return
  let last = currentTheme()
  themeObserver = new MutationObserver(() => {
    const t = currentTheme()
    if (t === last) return
    last = t
    themeListeners.forEach((cb) => {
      try {
        cb(t)
      } catch (e) {
        console.error('[plugin] onThemeChange', e)
      }
    })
  })
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
}

// ---------------------------------------------------------------- leader tab (Web Locks)

let leader = false
let leaderRequested = false
const locksSupported = typeof navigator !== 'undefined' && 'locks' in navigator

function requestLeadership() {
  if (leaderRequested) return
  leaderRequested = true
  if (!locksSupported) {
    leader = true
    return
  }
  // Held for the tab's lifetime; the next tab in line takes over when this one closes.
  navigator.locks.request(hostKey('-plugins-leader'), () => {
    leader = true
    return new Promise<void>(() => {})
  })
}

function runAsLeader(pid: string, taskKey: string, fn: (signal: AbortSignal) => void | Promise<void>): CleanupFn {
  const ctl = new AbortController()
  if (!locksSupported) {
    Promise.resolve()
      .then(() => fn(ctl.signal))
      .catch((e) => console.error(`[plugin ${pid}] runAsLeader`, e))
    return () => ctl.abort()
  }
  navigator.locks
    .request(hostKey(`-plugin:${pid}:${taskKey}`), { signal: ctl.signal }, async () => {
      try {
        await fn(ctl.signal)
      } catch (e) {
        if (!ctl.signal.aborted) console.error(`[plugin ${pid}] runAsLeader`, e)
      }
      // Keep the lock until cancelled so another tab does not start the same job.
      if (!ctl.signal.aborted) await new Promise<void>((res) => ctl.signal.addEventListener('abort', () => res(), { once: true }))
    })
    .catch(() => {
      // aborted while waiting
    })
  return () => ctl.abort()
}

// ---------------------------------------------------------------- live events (called by <PluginRuntimeBridge>)

export interface PluginLiveMessage {
  type: string
  plugin?: { id?: string; keys?: string[]; source?: string; origin?: string; reload_nonce?: number }
  [k: string]: unknown
}

/** Host event types a plugin may observe, by required permission. */
const HOST_EVENTS: Record<string, string> = {
  'schedule.changed': 'schedule:read',
  'schedule.reminder': 'schedule:read',
  'todos.changed': 'todos:read',
  'notes.changed': 'notes:read',
  'notes.published': 'notes:read',
}

export function dispatchLive(m: PluginLiveMessage) {
  if (m.type === 'plugins.kv_changed') {
    const pc = m.plugin || {}
    if (pc.origin && pc.origin === TAB_ID) return
    const ev: StorageChange = { keys: pc.keys || [], source: pc.source === 'sync' ? 'sync' : 'local' }
    void pluginsSettled().then(() => {
      const { plugins, runtime } = getPluginsState()
      const targets = pc.id ? [pc.id] : [...storageListeners.keys()]
      for (const id of targets) {
        const p = plugins.find((x) => x.id === id)
        if (!p?.enabled || runtime[id]?.status !== 'active' || !p.granted_perms.includes('storage')) continue
        storageListeners.get(id)?.forEach((cb) => {
          try {
            cb(ev)
          } catch (e) {
            console.error(`[plugin ${id}] storage.onChange`, e)
          }
        })
      }
    })
    return
  }
  if (m.type === 'module_data.changed') {
    const pc = m.plugin || {}
    if (pc.origin && pc.origin === TAB_ID) return
    const keys = pc.keys || []
    const src: 'local' | 'sync' = pc.source === 'sync' ? 'sync' : 'local'
    void pluginsSettled().then(() => {
      const { plugins, runtime } = getPluginsState()
      const targets = pc.id ? [pc.id] : [...collectionListeners.keys()]
      for (const id of targets) {
        const p = plugins.find((x) => x.id === id)
        if (!p?.enabled || runtime[id]?.status !== 'active' || !p.granted_perms.includes('collections')) continue
        collectionListeners.get(id)?.forEach((sub) => {
          if (keys.length > 0 && !keys.some((k) => k === sub.collection || k.startsWith(`${sub.collection}/`))) return
          try {
            sub.cb({ collection: sub.collection, keys, source: src })
          } catch (e) {
            console.error(`[plugin ${id}] db.collection(${sub.collection}).onChange`, e)
          }
        })
      }
    })
    return
  }
  const perm = HOST_EVENTS[m.type]
  if (!perm) return
  for (const [id, set] of hostListeners) {
    const { plugins, runtime } = getPluginsState()
    const p = plugins.find((x) => x.id === id)
    if (!p?.enabled || runtime[id]?.status !== 'active' || !p.granted_perms.includes(perm)) continue
    set.forEach((l) => {
      if (l.type !== m.type && l.type !== '*') return
      try {
        l.cb(m)
      } catch (e) {
        console.error(`[plugin ${id}] onHostEvent`, e)
      }
    })
  }
}

// ---------------------------------------------------------------- host API

/** Host API base of an entry: plugins and dynamic connectors have separate, permission-checked endpoints. */
function hostBase(p: Pick<PluginInfo, 'kind' | 'id'>): string {
  return `/api/${isConnector(p) ? 'connector-host' : 'plugin-host'}/v1/${encodeURIComponent(p.id)}`
}

async function host<T>(base: string, path: string, init?: RequestInit): Promise<T> {
  return api<T>(`${base}${path}`, {
    ...init,
    headers: { 'X-Dashbord-Tab': TAB_ID, ...(init?.headers || {}) },
  })
}

/** Statuses whose Response must not carry a body. */
const NULL_BODY_STATUS = new Set([101, 103, 204, 205, 304])

/**
 * ctx.net.fetch: sends the request through /fetch/stream and rebuilds the upstream response from
 * the X-Plugin-Fetch-* headers, streaming the body through unchanged.
 */
async function netFetch(base: string, input: string | URL | Request, init?: NetFetchInit): Promise<Response> {
  const { timeoutMs, ...rest } = init || {}
  const req = new Request(input, rest)
  const headers: Record<string, string> = {}
  req.headers.forEach((v, k) => {
    headers[k] = v
  })
  const body = req.method === 'GET' || req.method === 'HEAD' ? undefined : await req.arrayBuffer()
  const meta = JSON.stringify({ url: req.url, method: req.method, headers, timeout_ms: timeoutMs })
  const res = await fetch(`${base}/fetch/stream`, {
    method: 'POST',
    headers: { 'X-Dashbord-Tab': TAB_ID, 'X-Plugin-Fetch': encodeURIComponent(meta), 'Content-Type': 'application/octet-stream' },
    body: body && body.byteLength ? body : undefined,
    signal: req.signal,
  })
  const status = Number(res.headers.get('X-Plugin-Fetch-Status'))
  if (!status) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json())?.error || msg
    } catch {
      // not JSON
    }
    throw new TypeError(`插件网络请求失败：${msg}`)
  }
  const upstream = new Headers()
  try {
    const pairs = JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(res.headers.get('X-Plugin-Fetch-Headers') || ''), (c) => c.charCodeAt(0)))) as [string, string][]
    for (const [k, v] of pairs) {
      try {
        upstream.append(k, v)
      } catch {
        // header name/value the Headers API refuses
      }
    }
  } catch {
    // malformed header block: keep an empty set
  }
  const out = new Response(NULL_BODY_STATUS.has(status) || req.method === 'HEAD' ? null : res.body, {
    status: status >= 200 && status <= 599 ? status : 502,
    headers: upstream,
  })
  const finalURL = res.headers.get('X-Plugin-Fetch-Url') || req.url
  Object.defineProperty(out, 'url', { value: finalURL })
  Object.defineProperty(out, 'redirected', { value: finalURL !== req.url })
  return out
}

const json = (method: string, body?: unknown): RequestInit => ({ method, body: body === undefined ? undefined : JSON.stringify(body) })

function addTo<T>(map: Map<string, Set<T>>, id: string, v: T): CleanupFn {
  let set = map.get(id)
  if (!set) map.set(id, (set = new Set()))
  set.add(v)
  return () => set!.delete(v)
}

export function assetURL(p: PluginInfo, path: string): string {
  const clean = path.replace(/^\.?\/+/, '')
  // Connector assets are proxied from the external program; the UI nonce is part of the path.
  if (isConnector(p)) return `${p.asset_base}${clean}`
  const base = p.asset_base || `/plugins/${p.id}/${p.version}/`
  return p.source === 'dev' ? `${base}${clean}?v=${p.reload_nonce || 0}` : `${base}${clean}`
}

// ---------------------------------------------------------------- ctx.connector

function connectorInfo(id: string) {
  return getPluginsState().connectors.find((c) => c.id === id)
}

function connectorStatus(id: string): ConnectorStatusInfo {
  const c = connectorInfo(id)
  return c ? c.status : { state: 'unknown' }
}

function runtimeOf(r: any, mode: 'external' | 'service'): ConnectorRuntimeInfo {
  return { mode, state: r?.state || 'unknown', services: r?.services || [] }
}

function makeConnectorChannel(id: string, track: (fn: CleanupFn) => CleanupFn): ConnectorChannel {
  const enc = encodeURIComponent(id)
  const mode = () => (connectorInfo(id)?.local?.runtime_mode === 'service' ? 'service' : 'external')
  return {
    fetch: (path, init) => {
      const clean = String(path).replace(/^\/+/, '')
      const headers = new Headers(init?.headers)
      return fetch(`/api/x/${enc}/${clean}`, { ...init, headers, credentials: 'same-origin' })
    },
    wsUrl: (path) => wsUrl(`/api/x/${enc}/${String(path).replace(/^\/+/, '')}`),
    getStatus: () => connectorStatus(id),
    onStatusChange: (cb) => {
      let last = JSON.stringify(connectorStatus(id))
      return track(
        subscribePlugins(() => {
          const now = connectorStatus(id)
          const key = JSON.stringify(now)
          if (key === last) return
          last = key
          try {
            cb(now)
          } catch (e) {
            console.error(`[connector ${id}] onStatusChange`, e)
          }
        }),
      )
    },
    getRuntime: async () => runtimeOf((await api<{ runtime: any }>(`/api/connectors/dynamic/${enc}/runtime`)).runtime, mode()),
    controlService: async (action) =>
      runtimeOf((await api<{ runtime: any }>(`/api/connectors/dynamic/${enc}/service`, { method: 'POST', body: JSON.stringify({ action }) })).runtime, mode()),
    openSettings: () => window.dispatchEvent(new CustomEvent(openConnectorsEvent(), { detail: `connector:${id}` })),
  }
}

/** Fired on window with detail = extension-center focus ("connector:<id>"); the shell opens the dialog. */
/** Window event (detail: extension center tab) asking the shell to open the extension center. */
export const openConnectorsEvent = () => hostKey(':open-connectors')

function makeContext(p: PluginInfo, a: Active): DashbordPluginContext {
  const pid = p.id
  const base = hostBase(p)
  const conn = isConnector(p)
  const memStore = new Map<string, unknown>()
  const unsupported = (what: string) => () => Promise.reject(new Error(`外部连接器不支持 ${what}：数据请保存在外部程序中（ctx.connector.fetch）`))
  const track = (fn: CleanupFn): CleanupFn => {
    a.disposers.add(fn)
    return () => {
      a.disposers.delete(fn)
      fn()
    }
  }
  const declaredWidgets = new Set((p.manifest.contributes?.widgets || []).map((w) => w.id))
  const declaredRefs = new Set((p.manifest.contributes?.note_references || []).map((r) => r.kind))
  const ctx: DashbordPluginContext = {
    pluginId: pid,
    version: p.version,
    assetBaseUrl: p.asset_base,
    asset: (path) => assetURL(p, path),

    registerPage: (mount) => {
      if (!p.manifest.contributes?.page) return console.warn(`[plugin ${pid}] registerPage: manifest 未声明 contributes.page`)
      updateRuntime(pid, (r) => ({ ...r, page: mount as MountFn }))
    },
    setPageNav: (items, activeId, onSelect) => updateRuntime(pid, (r) => ({ ...r, pageNav: { items: items.slice(0, 40), active: activeId, onSelect } })),
    registerWidget: (widgetId, mount) => {
      if (!declaredWidgets.has(widgetId)) return console.warn(`[plugin ${pid}] registerWidget: 未声明的组件 ${widgetId}`)
      updateRuntime(pid, (r) => ({ ...r, widgets: { ...r.widgets, [widgetId]: mount as MountFn } }))
    },
    registerRightDock: (mount) => {
      if (!p.manifest.contributes?.right_dock) return console.warn(`[plugin ${pid}] registerRightDock: manifest 未声明 contributes.right_dock`)
      updateRuntime(pid, (r) => ({ ...r, dock: mount as MountFn }))
    },
    registerSettings: (mount) => updateRuntime(pid, (r) => ({ ...r, settings: mount as MountFn })),
    registerNoteReference: (kind, handler) => {
      if (!declaredRefs.has(kind)) return console.warn(`[plugin ${pid}] registerNoteReference: 未声明的引用类型 ${kind}`)
      updateRuntime(pid, (r) => ({ ...r, noteRefs: { ...r.noteRefs, [kind]: handler } }))
    },
    registerCommands: (items) => updateRuntime(pid, (r) => ({ ...r, commands: items.slice(0, 50) })),
    setRightDockBadge: (badge) => updateRuntime(pid, (r) => ({ ...r, dockBadge: badge })),

    ui: {
      confirm: (opts) => hostConfirm(opts),
      openDrawer: (opts) =>
        track(
          hostOpenPluginDrawer(p, {
            title: opts.title,
            subtitle: opts.subtitle,
            width: opts.width,
            onClose: opts.onClose,
            mount: opts.mount as MountFn<{ close: () => void }>,
          }),
        ),
      toast: (opts) => {
        if (typeof opts === 'string') {
          hostToast(opts)
          return
        }
        hostToast({
          message: opts.message,
          tone: opts.tone,
          link: opts.tab || opts.ref ? { module: pid, tab: opts.tab, ref: opts.ref } : undefined,
          actionLabel: opts.actionLabel,
          duration: opts.duration,
        })
      },
    },

    media: (() => {
      const toMediaTrack = (item: PluginMediaTrack): MediaTrack => ({
        id: `${pid}:${item.id}`,
        src: item.src,
        synthPreset: item.synthPreset,
        title: item.title,
        subtitle: item.subtitle || p.name,
        author: item.author || p.author,
        image: item.image,
        articleUrl: item.articleUrl,
        sourceLink: item.tab || item.ref ? { module: pid, tab: item.tab, ref: item.ref } : p.manifest.contributes?.page ? { module: pid } : undefined,
        rememberPosition: item.rememberPosition,
      })
      let cleanPluginAmbient: CleanupFn | null = null
      return {
        playMain: (item, opts) => getShellMediaApi()?.playMain(toMediaTrack(item), opts),
        toggleMain: () => getShellMediaApi()?.toggle(),
        pauseMain: () => getShellMediaApi()?.pause(),
        closeMain: () => getShellMediaApi()?.close(),
        playAmbient: (item) => {
          const adapted = toMediaTrack(item)
          getShellMediaApi()?.playAmbient(adapted)
          cleanPluginAmbient?.()
          cleanPluginAmbient = track(() => {
            if (getShellMediaSnapshot().ambientTrack?.id === adapted.id) {
              getShellMediaApi()?.stopAmbient()
            }
          })
        },
        toggleAmbient: () => getShellMediaApi()?.toggleAmbient(),
        stopAmbient: () => getShellMediaApi()?.stopAmbient(),
        setAmbientVolume: (v) => getShellMediaApi()?.setAmbientVolume(v),
        setAutoDuck: (enabled) => getShellMediaApi()?.setAutoDuck(enabled),
        playSfx: (input) => getShellMediaApi()?.playSfx(input),
        getState: () => getShellMediaSnapshot(),
        onChange: (cb) => track(subscribeShellMedia(() => cb(getShellMediaSnapshot()))),
      }
    })(),

    capabilities: {
      provide: <Req = unknown, Res = unknown>(
        capabilityId: string,
        handler: (input: Req, meta: { callerId: string; signal: AbortSignal }) => Promise<Res> | Res,
      ): CleanupFn => {
        if (!capabilityId.startsWith(`${pid}.`)) {
          throw new Error(`[plugin ${pid}] capabilities.provide 越界：能力 ID "${capabilityId}" 必须以 "${pid}." 开头`)
        }
        const declared = (p.manifest.provides?.capabilities || []).find((c) => c.id === capabilityId)
        if (!declared) {
          throw new Error(`[plugin ${pid}] capabilities.provide 未声明：请在清单 provides.capabilities 中声明 "${capabilityId}"`)
        }
        return track(
          shellBroker.provide(
            pid,
            {
              id: capabilityId,
              title: declared.title || capabilityId,
              description: declared.description,
              effect: declared.effect === 'write' ? 'write' : 'read',
            },
            (input, meta) => handler(input as Req, meta),
          ),
        )
      },
      isAvailable: (capabilityId: string) => shellBroker.isAvailable(capabilityId),
      onAvailabilityChange: (capabilityId: string, cb: (available: boolean) => void) =>
        track(shellBroker.onAvailabilityChange(capabilityId, cb)),
      call: <Res = unknown, Req = unknown>(
        capabilityId: string,
        input?: Req,
        opts?: PluginCapabilityCallOptions,
      ): Promise<Res> =>
        shellBroker.call<Res, Req>(capabilityId, input, {
          callerId: pid,
          callerGrants: p.granted_perms,
          pluginEndpointBase: base,
          timeoutMs: opts?.timeoutMs,
          signal: opts?.signal,
        }),
    },

    slots: {
      contributeAction: <TPayload = Record<string, unknown>>(item: PluginActionSlotContribution<TPayload>): CleanupFn => {
        if ((p.manifest.manifest_version ?? 1) >= 2) {
          const declared = (p.manifest.contributes?.slots || []).some((s) => s.id === item.id && s.target === item.target)
          if (!declared) {
            throw new Error(`[plugin ${pid}] 插槽动作 "${item.id}" -> "${item.target}" 未在清单 contributes.slots 中声明`)
          }
        }
        return track(
          shellBroker.contributeAction<TPayload>({
            id: item.id,
            contributorId: pid,
            target: item.target,
            label: item.label,
            title: item.title,
            icon: item.icon,
            when: item.when,
            run: item.run,
          }),
        )
      },
      contributeCard: <TPayload = Record<string, unknown>>(item: PluginCardSlotContribution<TPayload>): CleanupFn => {
        if ((p.manifest.manifest_version ?? 1) >= 2) {
          const declared = (p.manifest.contributes?.slots || []).some((s) => s.id === item.id && s.target === item.target)
          if (!declared) {
            throw new Error(`[plugin ${pid}] 插槽卡片 "${item.id}" -> "${item.target}" 未在清单 contributes.slots 中声明`)
          }
        }
        return track(
          shellBroker.contributeCard<TPayload>({
            id: item.id,
            contributorId: pid,
            target: item.target,
            title: item.title,
            pluginId: pid,
            when: item.when,
            mount: item.mount as unknown as MountFn,
          }),
        )
      },
    },

    getTheme: currentTheme,
    onThemeChange: (cb) => {
      watchTheme()
      themeListeners.add(cb)
      return track(() => themeListeners.delete(cb))
    },
    navigate: (t) => openLink({ module: t.module || pid, tab: t.tab, ref: t.ref }),
    isLeaderTab: () => leader,
    runAsLeader: (key, fn) => track(runAsLeader(pid, key, fn)),
    onHostEvent: (type, cb) => track(addTo(hostListeners, pid, { type, cb })),

    getSettings: async <T,>() => (await host<{ values: T }>(base, '/settings')).values,

    storage: {
      get: async <T,>(key: string) => {
        const r = await host<{ value: T | null; exists: boolean }>(base, `/kv/${encodeURIComponent(key)}`)
        return r.exists ? r.value : null
      },
      set: async (key, value, opts) => {
        await host(base, `/kv/${encodeURIComponent(key)}`, json('PUT', { value, secret: !!opts?.secret, local_only: !!opts?.localOnly }))
      },
      remove: async (key) => {
        await host(base, `/kv/${encodeURIComponent(key)}`, json('DELETE'))
      },
      keys: async () => (await host<{ items: { key: string }[] }>(base, '/kv')).items.map((i) => i.key),
      onChange: (cb) => track(addTo(storageListeners, pid, cb)),
    },

    db: {
      collection: <T = Record<string, unknown>>(name: string): PluginCollection<T> => {
        const col = encodeURIComponent(name)
        return {
          get: async (id: string) => {
            const r = await host<{ exists: boolean; record: PluginRecord<T> | null }>(base, `/db/${col}/${encodeURIComponent(id)}`)
            return r.exists ? r.record : null
          },
          put: async (id: string, data: T, opts?: PluginRecordPutOptions) =>
            (
              await host<{ record: PluginRecord<T> }>(
                base,
                `/db/${col}/${encodeURIComponent(id)}`,
                json('PUT', {
                  data,
                  secrets: opts?.secrets,
                  idx_str_1: opts?.idxStr1,
                  idx_str_2: opts?.idxStr2,
                  idx_num_1: opts?.idxNum1,
                  search_text: opts?.searchText,
                  local_only: !!opts?.localOnly,
                }),
              )
            ).record,
          patch: async (id: string, partial: Partial<T>, opts?: PluginRecordPatchOptions) =>
            (
              await host<{ record: PluginRecord<T> }>(
                base,
                `/db/${col}/${encodeURIComponent(id)}`,
                json('PATCH', {
                  patch: partial,
                  secrets: opts?.secrets,
                  clear_secrets: opts?.clearSecrets,
                  idx_str_1: opts?.idxStr1,
                  idx_str_2: opts?.idxStr2,
                  idx_num_1: opts?.idxNum1,
                  search_text: opts?.searchText,
                }),
              )
            ).record,
          delete: async (id: string) =>
            (await host<{ deleted: boolean }>(base, `/db/${col}/${encodeURIComponent(id)}`, json('DELETE'))).deleted,
          query: async (filter?: PluginRecordQuery) => {
            const qs = new URLSearchParams()
            if (filter?.idxStr1) qs.set('idx_str_1', filter.idxStr1)
            if (filter?.idxStr2) qs.set('idx_str_2', filter.idxStr2)
            if (filter?.num1Min !== undefined) qs.set('num_1_min', String(filter.num1Min))
            if (filter?.num1Max !== undefined) qs.set('num_1_max', String(filter.num1Max))
            if (filter?.q) qs.set('q', filter.q)
            if (filter?.orderBy) qs.set('order_by', filter.orderBy)
            if (filter?.limit !== undefined) qs.set('limit', String(filter.limit))
            if (filter?.offset !== undefined) qs.set('offset', String(filter.offset))
            const qStr = qs.toString()
            return host<{ items: PluginRecord<T>[]; total: number }>(base, `/db/${col}${qStr ? `?${qStr}` : ''}`)
          },
          onChange: (cb: (ev: PluginRecordChangeEvent) => void) =>
            track(addTo(collectionListeners, pid, { collection: name, cb })),
        }
      },
    },

    blobs: {
      put: async (data: Blob | ArrayBuffer | Uint8Array | string, opts?: { mime?: string; sync?: boolean }): Promise<PluginBlobMeta> => {
        const mime = opts?.mime || (data instanceof Blob && data.type ? data.type : 'application/octet-stream')
        const syncParam = opts?.sync === false ? '0' : '1'
        const body: BodyInit = typeof data === 'string' || data instanceof Blob ? data : (data as unknown as BodyInit)
        const res = await fetch(`${base}/blobs?sync=${syncParam}`, {
          method: 'POST',
          headers: { 'X-Dashbord-Tab': TAB_ID, 'Content-Type': mime },
          body,
          credentials: 'same-origin',
        })
        const parsed = await res.json().catch(() => ({}))
        if (!res.ok) throw new Error(parsed?.error || `HTTP ${res.status}`)
        return parsed.blob as PluginBlobMeta
      },
      get: async (sha256: string): Promise<Response> => {
        const res = await fetch(`${base}/blobs/${encodeURIComponent(sha256)}`, {
          headers: { 'X-Dashbord-Tab': TAB_ID },
          credentials: 'same-origin',
        })
        if (!res.ok) throw new Error(`Blob HTTP ${res.status}`)
        return res
      },
      url: (sha256: string): string => `${base}/blobs/${encodeURIComponent(sha256)}`,
      has: async (sha256: string, opts?: { checkRemote?: boolean }): Promise<boolean> => {
        const res = await fetch(`${base}/blobs/${encodeURIComponent(sha256)}${opts?.checkRemote ? '?remote=1' : ''}`, {
          method: 'HEAD',
          headers: { 'X-Dashbord-Tab': TAB_ID },
          credentials: 'same-origin',
        })
        return res.ok
      },
      delete: async (sha256: string): Promise<void> => {
        await host(base, `/blobs/${encodeURIComponent(sha256)}`, json('DELETE'))
      },
    },

    net: {
      fetch: (input, init) => netFetch(base, input, init),
    },
    fetch: (url: string, init?: FetchInit) =>
      host<FetchResult>(base,
        '/fetch',
        json('POST', {
          url,
          method: init?.method,
          headers: init?.headers,
          body: init?.bodyBase64 ? undefined : init?.body,
          body_base64: init?.bodyBase64 ? init.body : undefined,
          response_type: init?.responseType,
          timeout_ms: init?.timeoutMs,
        }),
      ),
    notify: async (input) => {
      await host(base, '/notify', json('POST', input))
    },
    tasks: {
      start: async (input) => (await host<{ id: string }>(base, '/tasks', json('POST', input))).id,
      update: async (taskId, patch) => {
        await host(base, `/tasks/${encodeURIComponent(taskId)}`, json('PATCH', patch))
      },
    },
    activity: {
      log: async (input) => {
        await host(base, '/activity', json('POST', { ...input, title: input.summary }))
      },
    },
    schedule: {
      listEvents: async (from, to) => (await host<{ occurrences: any[] }>(base, `/schedule/events?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`)).occurrences || [],
      createEvent: (ev) => host(base, '/schedule/events', json('POST', ev)),
      upsertExternalItem: async (externalId, it) => {
        await host(base,
          `/schedule/external/${encodeURIComponent(externalId)}`,
          json('PUT', { title: it.title, start_at: it.startAt, end_at: it.endAt, all_day: it.allDay, remind_min: it.remindMin, done: it.done, tab: it.tab, ref: it.ref }),
        )
      },
      deleteExternalItem: async (externalId) => {
        await host(base, `/schedule/external/${encodeURIComponent(externalId)}`, json('DELETE'))
      },
    },
    todos: {
      list: async (params) => (await host<{ todos: any[] }>(base, `/todos${params ? '?' + new URLSearchParams(params).toString() : ''}`)).todos || [],
      create: (todo) => host(base, '/todos', json('POST', todo)),
      update: (id, patch) => host(base, `/todos/${encodeURIComponent(id)}`, json('PUT', patch)),
      remove: async (id) => {
        await host(base, `/todos/${encodeURIComponent(id)}`, json('DELETE'))
      },
    },
    notes: {
      search: async (q) => (await host<{ notes: any[] }>(base, `/notes?q=${encodeURIComponent(q)}`)).notes,
      create: (input) => host(base, '/notes', json('POST', { parent_id: input.parentId, title: input.title, markdown: input.markdown })),
      append: (noteId, markdown) => host(base, `/notes/${encodeURIComponent(noteId)}/append`, json('POST', { markdown })),
    },
  }
  if (p.granted_perms.includes('ai:invoke')) {
    ctx.ai = {
      complete: (input) => host(base, '/ai/complete', json('POST', { system: input.system, prompt: input.prompt, max_tokens: input.maxTokens })),
    }
  }
  if (conn) {
    // External connectors keep their KV in the external program: storage is an in-memory stand-in
    // so code shared with a plugin build does not crash; declarative settings proxy via settings_path.
    let warned = false
    const warn = () => {
      if (!warned) console.warn(`[connector ${pid}] ctx.storage 仅在内存中保存（外部连接器的数据应保存在外部程序里）`)
      warned = true
    }
    ctx.storage = {
      get: async <T,>(key: string) => (warn(), (memStore.has(key) ? (memStore.get(key) as T) : null)),
      set: async (key, value) => void (warn(), memStore.set(key, value)),
      remove: async (key) => void memStore.delete(key),
      keys: async () => [...memStore.keys()],
      onChange: () => () => {},
    }
    ctx.getSettings = async <T,>() => {
      if (p.connector?.settings_path && (p.manifest?.settings_schema?.length || 0) > 0) {
        return (await api<{ values: T }>(`/api/connectors/dynamic/${encodeURIComponent(pid)}/settings`)).values
      }
      return ({}) as T
    }
    ctx.schedule = { ...ctx.schedule, upsertExternalItem: unsupported('日程外部项'), deleteExternalItem: unsupported('日程外部项') }
    ctx.connector = makeConnectorChannel(pid, track)
  }
  return Object.freeze(ctx)
}

// ---------------------------------------------------------------- lifecycle

/** What, when changed, requires re-activating the plugin. */
function signature(p: PluginInfo): string {
  return [p.version, p.reload_nonce || 0, p.install_state, [...p.granted_perms].sort().join(','), [...p.granted_hosts].sort().join(',')].join('|')
}

function shouldRun(p: PluginInfo): boolean {
  // A connector's ESM is loaded only when it is enabled and trusted on this device and its program
  // answers; offline / pending connectors get host-rendered placeholders instead.
  if (isConnector(p) && (p.connector?.local_state !== 'enabled' || p.connector?.status.state !== 'ok')) return false
  // iframe-mode connectors show the program's own pages (PluginHost); there is no ESM to load.
  if (isConnector(p) && p.connector?.ui_mode === 'iframe') return false
  return p.enabled && p.install_state === 'ready' && !!p.manifest?.entry
}

async function deactivate(id: string) {
  const a = active.get(id)
  if (!a) return
  active.delete(id)
  a.disposers.forEach((d) => {
    try {
      d()
    } catch {
      // ignore
    }
  })
  a.disposers.clear()
  storageListeners.delete(id)
  collectionListeners.delete(id)
  hostListeners.delete(id)
  setPluginContext(id, null)
  document.head.querySelectorAll<HTMLLinkElement>('link[data-plugin-id]').forEach((l) => l.dataset.pluginId === id && l.remove())
  try {
    if (typeof a.cleanup === 'function') a.cleanup()
    await a.mod?.deactivate?.()
  } catch (e) {
    console.error(`[plugin ${id}] deactivate`, e)
  }
  clearRuntime(id)
}

function withTimeout<T>(p: Promise<T>, ms: number, msg: string): Promise<T> {
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error(msg)), ms)
    p.then(
      (v) => (clearTimeout(t), resolve(v)),
      (e) => (clearTimeout(t), reject(e)),
    )
  })
}

const activating = new Map<string, Promise<void>>()

function isLazyManifest(p: PluginInfo): boolean {
  const mf = p.manifest
  if (!mf || mf.manifest_version < 2) return false
  const evs = mf.activation_events || []
  if (evs.length === 0) return false
  return !evs.includes('onStartupFinished') && !evs.includes('*')
}

function matchesActivationEvent(p: PluginInfo, event: string): boolean {
  const evs = p.manifest?.activation_events || []
  if (evs.includes(event) || evs.includes('*')) return true
  if (event.startsWith('onCapability:') && (p.manifest?.provides?.capabilities || []).some((c) => `onCapability:${c.id}` === event)) {
    return true
  }
  if (event.startsWith('onSlot:') && (p.manifest?.contributes?.slots || []).some((s) => `onSlot:${s.target}` === event)) {
    return true
  }
  return false
}

async function activate(p: PluginInfo, reason = 'onStartupFinished') {
  if (active.has(p.id)) return
  const existing = activating.get(p.id)
  if (existing) return existing

  const job = (async () => {
    const a: Active = { sig: signature(p), disposers: new Set() }
    active.set(p.id, a)
    clearRuntime(p.id, { status: 'loading', activatedBy: reason })
    try {
      const url = assetURL(p, p.manifest.entry) + (p.source === 'dev' || isConnector(p) ? '' : `?v=${p.reload_nonce || 0}`)
      const mod = (await withTimeout(import(/* @vite-ignore */ url), ACTIVATE_TIMEOUT, '加载超时（10 秒）')) as DashbordPluginModule
      if (active.get(p.id) !== a) return // superseded while loading
      if (typeof mod?.activate !== 'function') throw new Error('入口模块没有导出 activate(ctx)')
      a.mod = mod
      const ctx = makeContext(p, a)
      setPluginContext(p.id, ctx)
      a.cleanup = await withTimeout(Promise.resolve(mod.activate(ctx)), ACTIVATE_TIMEOUT, 'activate() 超时（10 秒）')
      if (active.get(p.id) !== a) {
        if (typeof a.cleanup === 'function') a.cleanup()
        return
      }
      updateRuntime(p.id, (r) => ({ ...r, status: 'active', activatedBy: reason, error: undefined }))
    } catch (e: any) {
      console.error(`[plugin ${p.id}] activate`, e)
      if (active.get(p.id) === a) updateRuntime(p.id, (r) => ({ ...r, status: 'error', activatedBy: reason, error: e?.message || String(e) }))
    }
  })().finally(() => {
    activating.delete(p.id)
  })

  activating.set(p.id, job)
  return job
}

/** Wakes a Manifest v2 lazy plugin on demand (`onPage:*`, `onWidget:*`, `onRightDock`, `onSlot:*`, `onCapability:*`). */
export async function ensurePluginActivated(id: string, reason = 'onDemand'): Promise<void> {
  if (SAFE_MODE || active.has(id)) return
  const pending = activating.get(id)
  if (pending) return pending
  const p = getPluginsState().plugins.find((x) => x.id === id)
  if (!p || !shouldRun(p)) return
  await activate(p, reason)
}

let syncing = false
let again = false

/** Brings the running set in line with the plugin list (parallel, isolated; lazy v2 plugins stay Registered until triggered). */
async function reconcile() {
  if (syncing) {
    again = true
    return
  }
  syncing = true
  try {
    do {
      again = false
      const { plugins, loaded, runtime } = getPluginsState()
      if (!loaded || SAFE_MODE) break
      const want = new Map(plugins.filter(shouldRun).map((p) => [p.id, p]))
      const stops = [...active.keys()].filter((id) => !want.has(id) || active.get(id)!.sig !== signature(want.get(id)!))
      await Promise.allSettled(stops.map(deactivate))
      // Clear stale 'registered' state for disabled/removed plugins
      for (const id of Object.keys(runtime)) {
        if (!want.has(id) && runtime[id]?.status === 'registered') {
          clearRuntime(id)
        }
      }
      const eager: PluginInfo[] = []
      for (const p of want.values()) {
        if (active.has(p.id)) continue
        if (isLazyManifest(p)) {
          if (runtime[p.id]?.status !== 'registered') {
            clearRuntime(p.id, { status: 'registered' })
          }
        } else {
          eager.push(p)
        }
      }
      await Promise.allSettled(eager.map((p) => activate(p, 'onStartupFinished')))
    } while (again)
  } finally {
    syncing = false
  }
}

let started = false

/** Starts the runtime once (App calls it after unlocking). */
export function startPluginRuntime() {
  if (started) return
  started = true
  requestLeadership()
  watchTheme()
  shellBroker.setLazyWakeHooks({
    onCapability: async (capId) => {
      const ev = `onCapability:${capId}`
      const candidates = getPluginsState().plugins.filter((p) => shouldRun(p) && !active.has(p.id) && matchesActivationEvent(p, ev))
      if (candidates.length > 0) {
        await Promise.allSettled(candidates.map((p) => ensurePluginActivated(p.id, ev)))
      }
    },
    onSlot: (slotId) => {
      const ev = `onSlot:${slotId}`
      const candidates = getPluginsState().plugins.filter((p) => shouldRun(p) && !active.has(p.id) && matchesActivationEvent(p, ev))
      for (const p of candidates) {
        void ensurePluginActivated(p.id, ev)
      }
    },
  })
  let last = getPluginsState().plugins
  subscribePlugins(() => {
    const now = getPluginsState().plugins
    if (now === last) return // runtime registrations changed, not the plugin list
    last = now
    void reconcile()
  })
  void reconcile()
}

/** Restarts one plugin (after an error) without changing its install. */
export async function restartPlugin(id: string) {
  await deactivate(id)
  void reconcile()
}
