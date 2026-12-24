import type { ComponentType } from 'react'
import { Bookmark, Boxes, CalendarDays, Compass, Layers, Radio, Sparkles, Timer } from 'lucide-react'
import type {
  BlobStoreClient,
  BrandPayload,
  CollectionClient,
  CollectionRecord,
  CommandSpec,
  MediaServiceApi,
  SearchHit,
  SearchProvider,
  WorkbenchLiveEvent,
  WorkbenchModuleContext,
} from '@workbench/sdk'
import type { WorkbenchBrokerRuntime } from '../broker'
import { setCommands, setCommandSearch, type ShellCommand } from '../services/commands'
import { featureClient } from '../services/features'
import { routeClient } from '../services/routing'
import { settingsBusClient } from '../services/settingsBus'
import { shellApi } from '../services/host'
import { hostUI } from '../services/hostUI'
import { openLink, openPanelEvent, type LiveMessage, type OpenPanelRequest } from '../services/live'
import { getShellMediaApi, getShellMediaSnapshot } from '../services/media/audio'
import { openPaletteEvent } from '../services/chrome'

/*
 * The WorkbenchModuleContext each declared module gets from the shell (setup, pages, commands, home
 * blocks, settings panes), built on the shell services: host UI, live stream, broker, command registry,
 * media, API client, collections and blobs.
 */

// ---------------------------------------------------------------- live events (flat SDK shape)

const liveSubs = new Set<(ev: WorkbenchLiveEvent) => void>()

/** Fans a live stream frame out to ctx.events subscribers (activity records are flattened). */
export function publishModuleEvent(msg: LiveMessage) {
  if (msg.type === 'hello') return
  const raw = msg as LiveMessage & Partial<WorkbenchLiveEvent>
  const ev: WorkbenchLiveEvent = {
    ...raw,
    type: raw.type,
    source: raw.source ?? raw.activity?.module ?? raw.activity?.link?.module,
    summary: raw.summary ?? raw.activity?.title,
    detail: raw.detail ?? raw.activity?.detail,
    severity: raw.severity ?? raw.activity?.severity,
    link: raw.link ?? raw.activity?.link,
    seq: raw.seq ?? raw.activity?.seq,
    payload: (raw as any).payload ?? msg,
  }
  liveSubs.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate subscriber errors
    }
  })
}

export const moduleEventsClient = {
  subscribe: (cb: (ev: WorkbenchLiveEvent) => void) => {
    liveSubs.add(cb)
    return () => {
      liveSubs.delete(cb)
    }
  },
}

// ---------------------------------------------------------------- media (the shell's audio provider)

const media: MediaServiceApi = {
  get mainTrack() {
    return getShellMediaSnapshot().mainTrack
  },
  get mainStatus() {
    return getShellMediaSnapshot().mainStatus as MediaServiceApi['mainStatus']
  },
  get ambientTrack() {
    return getShellMediaSnapshot().ambientTrack
  },
  get ambientPlaying() {
    return getShellMediaSnapshot().ambientPlaying
  },
  get ambientVolume() {
    return getShellMediaSnapshot().ambientVolume
  },
  get autoDuck() {
    return getShellMediaSnapshot().autoDuck
  },
  get ducked() {
    return getShellMediaSnapshot().ducked
  },
  get volume() {
    return getShellMediaSnapshot().volume
  },
  playMain: (track, opts) => getShellMediaApi()?.playMain(track as any, opts),
  toggleMain: () => getShellMediaApi()?.toggle(),
  pauseMain: () => getShellMediaApi()?.pause(),
  closeMain: () => getShellMediaApi()?.close(),
  playAmbient: (track) => getShellMediaApi()?.playAmbient(track as any),
  stopAmbient: () => getShellMediaApi()?.stopAmbient(),
  setAmbientVolume: (v) => getShellMediaApi()?.setAmbientVolume(v),
  setAutoDuck: (on) => getShellMediaApi()?.setAutoDuck(on),
  playSfx: (preset) => getShellMediaApi()?.playSfx(preset),
  setVolume: (v) => getShellMediaApi()?.setVolume(v),
}

// ---------------------------------------------------------------- collections & blobs

export function createCollectionClient<T = Record<string, any>>(moduleId: string, collection: string): CollectionClient<T> {
  const base = `/api/collections/v1/${encodeURIComponent(moduleId)}/${encodeURIComponent(collection)}`
  const recordURL = (id: string) => `${base}/${encodeURIComponent(id)}`
  return {
    async list(filter) {
      const qs = new URLSearchParams()
      if (filter?.idxStr1) qs.set('idx_str_1', filter.idxStr1)
      if (filter?.idxStr2) qs.set('idx_str_2', filter.idxStr2)
      if (filter?.num1Min !== undefined) qs.set('num_1_min', String(filter.num1Min))
      if (filter?.num1Max !== undefined) qs.set('num_1_max', String(filter.num1Max))
      if (filter?.q) qs.set('q', filter.q)
      if (filter?.orderBy) qs.set('order_by', filter.orderBy)
      if (filter?.limit !== undefined) qs.set('limit', String(filter.limit))
      if (filter?.offset !== undefined) qs.set('offset', String(filter.offset))
      const q = qs.toString()
      const res = await shellApi<{ items: CollectionRecord<T>[]; total: number }>(`${base}${q ? `?${q}` : ''}`)
      return { items: res.items || [], total: res.total || 0 }
    },
    async get(recordId) {
      const res = await shellApi<{ exists: boolean; record: CollectionRecord<T> | null }>(recordURL(recordId))
      return res.exists ? res.record : null
    },
    async put(recordId, data, opts) {
      const res = await shellApi<{ record: CollectionRecord<T> }>(recordURL(recordId), {
        method: 'PUT',
        body: JSON.stringify({
          data,
          secrets: opts?.secrets,
          idx_str_1: opts?.idxStr1 || '',
          idx_str_2: opts?.idxStr2 || '',
          idx_num_1: opts?.idxNum1 || 0,
          search_text: opts?.searchText || '',
          local_only: Boolean(opts?.localOnly),
        }),
      })
      return res.record
    },
    async patch(recordId, partial, opts) {
      const res = await shellApi<{ record: CollectionRecord<T> }>(recordURL(recordId), {
        method: 'PATCH',
        body: JSON.stringify({
          patch: partial,
          secrets: opts?.secrets,
          clear_secrets: opts?.clearSecrets,
          idx_str_1: opts?.idxStr1,
          idx_str_2: opts?.idxStr2,
          idx_num_1: opts?.idxNum1,
          search_text: opts?.searchText,
        }),
      })
      return res.record
    },
    async remove(recordId) {
      const res = await shellApi<{ deleted: boolean }>(recordURL(recordId), { method: 'DELETE' })
      return Boolean(res.deleted)
    },
  }
}

export function createBlobClient(moduleId: string): BlobStoreClient {
  const base = `/api/blobs/v1/${encodeURIComponent(moduleId)}`
  const url = (sha256: string) => `${base}/${encodeURIComponent(sha256)}`
  return {
    async put(data, mimeType) {
      const bodyPayload: BodyInit =
        data instanceof Uint8Array
          ? new Blob([data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer], {
              type: mimeType || 'application/octet-stream',
            })
          : data instanceof ArrayBuffer
            ? new Blob([data], { type: mimeType || 'application/octet-stream' })
            : data
      const resp = await fetch(base, {
        method: 'POST',
        credentials: 'same-origin',
        headers: {
          'Content-Type': mimeType || (data instanceof Blob && data.type ? data.type : 'application/octet-stream'),
        },
        body: bodyPayload,
      })
      const out = await resp.json().catch(() => ({}))
      if (!resp.ok) {
        throw new Error(out.error || `Blob upload HTTP ${resp.status}`)
      }
      const blob = out.blob || {}
      return {
        sha256: blob.sha256,
        module_id: blob.module_id,
        size: blob.size,
        mime: blob.mime,
        synced: Boolean(blob.synced),
        url: url(blob.sha256),
      }
    },
    url,
  }
}

/** An extra page in the settings center, contributed by the host distribution. */

// ---------------------------------------------------------------- the context

export interface ModuleContextDeps {
  broker: WorkbenchBrokerRuntime
  brand: BrandPayload
  theme: 'light' | 'dark'
  /** Palette category and icon of the module's ctx.commands. */
  title: string
  icon?: ComponentType<any>
}

const ctxCommands = new Map<string, Map<symbol, CommandSpec[]>>()

function flushCommands(moduleId: string, deps: ModuleContextDeps, ctx: () => WorkbenchModuleContext) {
  const all: CommandSpec[] = []
  ctxCommands.get(moduleId)?.forEach((items) => all.push(...items))
  setCommands(
    `${moduleId}:ctx`,
    all.map((c) => ({
      id: c.id,
      category: deps.title,
      title: c.title,
      sub: c.sub,
      icon: deps.icon,
      module: moduleId,
      run: () => c.run(ctx()),
    })),
  )
}

function openSettings(tab?: string, focus?: string) {
  const detail: OpenPanelRequest = { kind: 'settings', tab: tab || 'general', ref: focus }
  window.dispatchEvent(new CustomEvent<OpenPanelRequest>(openPanelEvent(), { detail }))
}

let searchSeq = 0

/** ctx.search.register: a ⌘K search source of the module (hits default to the module's palette icon). */
function registerSearch(moduleId: string, deps: ModuleContextDeps, provider: SearchProvider) {
  const group = `${moduleId}:ctx-search:${++searchSeq}`
  const toCommand = (h: SearchHit): ShellCommand => ({
    id: h.id,
    category: h.category,
    title: h.title,
    sub: h.sub,
    keywords: h.keywords,
    badge: h.badge,
    icon: h.icon || deps.icon,
    module: h.link?.module || moduleId,
    run: h.run || (() => openLink(h.link || { module: moduleId })),
  })
  setCommandSearch(group, async (query, signal) => (await provider(query, signal)).map(toCommand))
  return () => setCommandSearch(group, null)
}

export function createModuleContext(moduleId: string, deps: ModuleContextDeps): WorkbenchModuleContext {
  const ctx: WorkbenchModuleContext = {
    moduleId,
    brand: deps.brand,
    theme: deps.theme,
    ui: {
      confirm: (opts) => hostUI.confirm(opts),
      openDrawer: (opts) => hostUI.openDrawer(opts),
      openModal: (opts) => hostUI.openModal(opts),
      toast: (opts) => hostUI.toast(opts),
      openSettings,
      openPalette: () => window.dispatchEvent(new Event(openPaletteEvent())),
    },
    media,
    events: moduleEventsClient,
    capabilities: deps.broker.clientFor(moduleId),
    slots: deps.broker.slotsFor(moduleId),
    commands: {
      register: (items: CommandSpec[]) => {
        const tok = Symbol(moduleId)
        if (!ctxCommands.has(moduleId)) ctxCommands.set(moduleId, new Map())
        ctxCommands.get(moduleId)!.set(tok, items)
        flushCommands(moduleId, deps, () => ctx)
        return () => {
          if (ctxCommands.get(moduleId)?.delete(tok)) flushCommands(moduleId, deps, () => ctx)
        }
      },
    },
    blobs: createBlobClient(moduleId),
    features: featureClient,
    search: { register: (provider) => registerSearch(moduleId, deps, provider) },
    settings: settingsBusClient,
    route: routeClient,
    navigate: (target) => openLink(target),
    collection: <T = Record<string, any>,>(name: string) => createCollectionClient<T>(moduleId, name),
    apiFetch: <T = any,>(path: string, init?: RequestInit) => shellApi<T>(path, init),
  }
  return ctx
}

// ---------------------------------------------------------------- shell-wide resolver

let resolver: ((moduleId: string) => WorkbenchModuleContext) | null = null

/** Set by the shell: the context of a module ID (cached per theme / brand). */
export function setModuleContextResolver(fn: (moduleId: string) => WorkbenchModuleContext) {
  resolver = fn
}

/** The shell's context for a module (home blocks, settings panes, distribution code). */
export function moduleContextFor(moduleId: string): WorkbenchModuleContext {
  if (!resolver) throw new Error('moduleContextFor: the workbench shell is not mounted yet')
  return resolver(moduleId)
}

export const contextResolver = moduleContextFor

// ---------------------------------------------------------------- icon names of declarations

const ICONS: Record<string, ComponentType<any>> = {
  calendar: CalendarDays,
  schedule: CalendarDays,
  bookmark: Bookmark,
  bookmarks: Bookmark,
  timer: Timer,
  pomodoro: Timer,
  clock: Timer,
  radio: Radio,
  sparkles: Sparkles,
  compass: Compass,
  layers: Layers,
}

/** A rail icon for a declaration's icon name (`icon: 'timer'`); unknown names get a generic one. */
export function iconByName(name?: string): ComponentType<any> {
  return ICONS[(name || '').toLowerCase()] || Boxes
}
