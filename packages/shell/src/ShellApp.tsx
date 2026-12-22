import React, { type ReactNode, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Activity,
  ArrowDown,
  ArrowUp,
  Bell,
  Bookmark,
  Boxes,
  CalendarDays,
  Command,
  Compass,
  Eye,
  EyeOff,
  GripVertical,
  Home,
  Layers,
  Lock,
  LogOut,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRight,
  Radio,
  Search,
  Settings,
  Sliders,
  Sparkles,
  Sun,
  Timer,
} from 'lucide-react'
import { Card, Dialog, Drawer, EmptyState, Pill, Segmented, StatGrid, Switch } from '@workbench/ui'
import type {
  BlobStoreClient,
  BrandPayload,
  BrokerTopologySnapshot,
  CleanupFn,
  CollectionClient,
  CollectionRecord,
  CommandSpec,
  LiveEventClient,
  RouteTarget,
  Tone,
  WorkbenchLiveEvent,
  WorkbenchModuleContext,
  WorkbenchModuleUI,
  WorkbenchPageProps,
} from '@workbench/sdk'
import { HostUIProvider, useHostUI } from './services/hostUI'
import { FeaturesProvider } from './services/features'
import { LiveProvider, openPanelEvent, useLive, type LiveMessage, type OpenPanelRequest } from './services/live'
import { openPaletteEvent } from './services/chrome'
import { configureShellHost } from './services/host'
import { MediaProvider, useMedia } from './media'
import { WorkbenchBrokerRuntime } from './broker'
import { CapabilityBusPanel } from './CapabilityBusPanel'
import { SyncSettingsPane } from './SyncSettingsPane'
import { AISettingsPane } from './AISettingsPane'
import { APITokensPane } from './APITokensPane'
import { ModuleDataPane } from './ModuleDataPane'
import { applyThemeToDom } from './theme'
import { PluginPages, PluginRuntimeBridge, RightDockHost } from './plugins/PluginHost'
import {
  ExtensionHomeWidget,
  ExtensionsPane,
  isExtensionBlock,
  useExtensionBlockTitle,
  useKernelPluginHost,
  usePluginPageIds,
  usePluginRail,
} from './plugins/kernelBridge'

interface BackendSettingField {
  key: string
  type: 'text' | 'secret' | 'number' | 'boolean' | 'select'
  label: string
  description?: string
  default?: any
  options?: { value: string; label: string }[]
}

interface BackendManifest {
  id: string
  title: string
  description?: string
  kind: string
  icon?: string
  group?: string
  enabled: boolean
  state?: string
  settings_schema?: BackendSettingField[]
  capabilities?: { id: string; title: string; effect?: string }[]
  slots?: { id: string; title: string; kind: string }[]
}

interface WorkspaceBlockMeta {
  id: string
  module_id: string
  title: string
  description?: string
  default_span: number
  default_side?: boolean
}

interface WorkspaceLayout {
  order: string[]
  hidden: string[]
  spans?: Record<string, number>
  side?: string[]
}

interface ModuleSummary {
  module_id: string
  title: string
  kind: string
  state: Tone
  headline?: string
  metrics: { key: string; label: string; value: string; unit?: string; tone?: Tone }[]
  alerts: { id: string; severity: Tone; title: string; detail?: string; link?: RouteTarget }[]
  error?: string
}

// ActivityItem mirrors workbench/activity.Activity (GET /api/activity).
interface ActivityItem {
  seq: number
  at: string
  type: string
  module: string
  severity: string
  title: string
  detail?: string
  link?: RouteTarget
  read?: boolean
}

function parseRouteHash(): RouteTarget {
  const raw = (typeof window !== 'undefined' ? window.location.hash : '').replace(/^#\/?/, '').trim()
  if (!raw) return { module: 'workspace' }
  const [pathPart, queryPart] = raw.split('?')
  const segs = pathPart.split('/').filter(Boolean)
  const module = decodeURIComponent(segs[0] || 'workspace')
  const tab = segs[1] ? decodeURIComponent(segs[1]) : undefined
  let ref = segs[2] ? decodeURIComponent(segs.slice(2).join('/')) : undefined
  if (queryPart) {
    const qs = new URLSearchParams(queryPart)
    if (qs.get('ref')) ref = qs.get('ref') || undefined
  }
  return { module, tab, ref }
}

function formatRouteHash(target: RouteTarget): string {
  if (!target.module || target.module === 'workspace') return '#workspace'
  let h = `#${encodeURIComponent(target.module)}`
  if (target.tab) h += `/${encodeURIComponent(target.tab)}`
  if (target.ref) h += `?ref=${encodeURIComponent(target.ref)}`
  return h
}

function renderIcon(name?: string, size = 18) {
  switch ((name || '').toLowerCase()) {
    case 'calendar':
    case 'schedule':
      return <CalendarDays size={size} />
    case 'bookmark':
    case 'bookmarks':
      return <Bookmark size={size} />
    case 'timer':
    case 'pomodoro':
    case 'clock':
      return <Timer size={size} />
    case 'radio':
      return <Radio size={size} />
    case 'sparkles':
      return <Sparkles size={size} />
    case 'compass':
      return <Compass size={size} />
    case 'layers':
      return <Layers size={size} />
    default:
      return <Boxes size={size} />
  }
}

async function jsonFetch<T = any>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers || {})
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const resp = await fetch(path, { ...init, headers })
  const data = await resp.json().catch(() => ({}))
  if (!resp.ok) {
    throw new Error(data.error || `HTTP ${resp.status}`)
  }
  return data as T
}

function createCollectionClient<T = Record<string, any>>(moduleId: string, collection: string): CollectionClient<T> {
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
      const res = await jsonFetch<{ items: CollectionRecord<T>[]; total: number }>(`${base}${q ? `?${q}` : ''}`)
      return { items: res.items || [], total: res.total || 0 }
    },
    async get(recordId) {
      const res = await jsonFetch<{ exists: boolean; record: CollectionRecord<T> | null }>(recordURL(recordId))
      return res.exists ? res.record : null
    },
    async put(recordId, data, opts) {
      const res = await jsonFetch<{ record: CollectionRecord<T> }>(recordURL(recordId), {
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
      const res = await jsonFetch<{ record: CollectionRecord<T> }>(recordURL(recordId), {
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
      const res = await jsonFetch<{ deleted: boolean }>(recordURL(recordId), { method: 'DELETE' })
      return Boolean(res.deleted)
    },
  }
}

function createBlobClient(moduleId: string): BlobStoreClient {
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
export interface SettingsTab {
  id: string
  label: string
  /** Dialog width while this tab is open (default 700). */
  maxWidth?: number
  render: (ctx: { close: () => void; notify: (msg: string, isError?: boolean) => void }) => ReactNode
}

function ShellInner({
  brand,
  modules,
  theme,
  themeMode,
  onChangeThemeMode,
  hasPassword,
  onLoggedOut,
  route,
  onNavigate,
  extraSettingsTabs = [],
}: {
  extraSettingsTabs?: SettingsTab[]
  brand: BrandPayload
  modules: WorkbenchModuleUI[]
  theme: 'light' | 'dark'
  themeMode: 'system' | 'light' | 'dark'
  onChangeThemeMode: (mode: 'system' | 'light' | 'dark') => void
  hasPassword: boolean
  onLoggedOut: () => void
  route: RouteTarget
  onNavigate: (target: RouteTarget) => void
}) {
  const ui = useHostUI()
  const media = useMedia()

  const [manifests, setManifests] = useState<BackendManifest[]>([])
  const [summaries, setSummaries] = useState<ModuleSummary[]>([])
  const [blocks, setBlocks] = useState<WorkspaceBlockMeta[]>([])
  const [layout, setLayout] = useState<WorkspaceLayout>({ order: [], hidden: [], spans: {} })
  const [activities, setActivities] = useState<ActivityItem[]>([])
  const [unreadCount, setUnreadCount] = useState(0)
  const [moduleSettings, setModuleSettings] = useState<Record<string, Record<string, any>>>({})

  const [navCollapsed, setNavCollapsed] = useState(false)
  const [editingHome, setEditingHome] = useState(false)
  const [cmdOpen, setCmdOpen] = useState(false)
  const [cmdQuery, setCmdQuery] = useState('')
  const [activityOpen, setActivityOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [settingsTab, setSettingsTab] = useState<string>('general')
  const [syncFocusRef, setSyncFocusRef] = useState<string | undefined>(undefined)
  const [newPassword, setNewPassword] = useState('')
  const [settingsDrafts, setSettingsDrafts] = useState<Record<string, string>>({})
  const [, setBrokerTick] = useState(0)
  const [cmdTick, setCmdTick] = useState(0)
  const [visitedModules, setVisitedModules] = useState<string[]>(() =>
    route.module && route.module !== 'workspace' ? [route.module] : [],
  )
  const [draggingBlockId, setDraggingBlockId] = useState<string | null>(null)
  const [dragOverZone, setDragOverZone] = useState<string | null>(null)
  const [isWide, setIsWide] = useState<boolean>(() =>
    typeof window !== 'undefined' ? window.innerWidth >= 1280 : true,
  )

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia('(min-width: 1280px)')
    const onChange = () => setIsWide(mq.matches)
    onChange()
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  const dynamicCommandsRef = useRef<Map<symbol, { moduleId: string; items: CommandSpec[] }>>(new Map())
  const lazyPagesRef = useRef<Map<string, React.LazyExoticComponent<React.ComponentType<WorkbenchPageProps>>>>(
    new Map(),
  )
  const lastRouteByModRef = useRef<Map<string, { tab: string; ref?: string }>>(new Map())

  const enabledMap = useMemo(() => {
    const m = new Map<string, boolean>()
    for (const item of manifests) {
      m.set(item.id, item.enabled)
    }
    return m
  }, [manifests])

  const isModuleEnabled = useCallback(
    (id: string) => {
      if (!id || id === 'workspace' || id === 'shell') return true
      if (!enabledMap.has(id)) return true
      return Boolean(enabledMap.get(id))
    },
    [enabledMap],
  )

  const brokerRef = useRef<WorkbenchBrokerRuntime | null>(null)
  if (!brokerRef.current) {
    brokerRef.current = new WorkbenchBrokerRuntime(isModuleEnabled)
  }
  useEffect(() => {
    brokerRef.current?.setEnabledCheck(isModuleEnabled)
  }, [isModuleEnabled])

  useEffect(() => {
    return brokerRef.current?.subscribe(() => setBrokerTick((t) => t + 1))
  }, [])

  const liveSubsRef = useRef<Set<(ev: WorkbenchLiveEvent) => void>>(new Set())
  const eventsClient = useMemo<LiveEventClient>(
    () => ({
      subscribe: (cb) => {
        liveSubsRef.current.add(cb)
        return () => {
          liveSubsRef.current.delete(cb)
        }
      },
    }),
    [],
  )

  const makeContext = useCallback(
    (moduleId: string): WorkbenchModuleContext => ({
      moduleId,
      brand,
      theme,
      ui,
      media,
      events: eventsClient,
      capabilities: brokerRef.current!.clientFor(moduleId),
      slots: brokerRef.current!.slotsFor(moduleId),
      commands: {
        register: (items: CommandSpec[]) => {
          const tok = Symbol(moduleId)
          dynamicCommandsRef.current.set(tok, { moduleId, items })
          setCmdTick((t) => t + 1)
          return () => {
            if (dynamicCommandsRef.current.delete(tok)) {
              setCmdTick((t) => t + 1)
            }
          }
        },
      },
      blobs: createBlobClient(moduleId),
      navigate: onNavigate,
      collection: <T = Record<string, any>,>(name: string) => createCollectionClient<T>(moduleId, name),
      apiFetch: <T = any,>(path: string, init?: RequestInit) => jsonFetch<T>(path, init),
    }),
    [brand, eventsClient, media, onNavigate, theme, ui],
  )

  useEffect(() => {
    brokerRef.current?.setContextResolver(makeContext)
  }, [makeContext])

  const refreshModulesAndTopology = useCallback(async () => {
    const [modRes, topoRes] = await Promise.all([
      jsonFetch<{ manifests: BackendManifest[] }>('/api/modules'),
      jsonFetch<BrokerTopologySnapshot>('/api/broker/v1/topology'),
    ])
    setManifests(modRes.manifests || [])
    brokerRef.current?.syncTopology(topoRes)
  }, [])

  const refreshSummary = useCallback(async () => {
    const wsRes = await jsonFetch<{
      summaries: ModuleSummary[]
      blocks: WorkspaceBlockMeta[]
      layout: WorkspaceLayout
    }>('/api/workspace/summary')
    setSummaries(wsRes.summaries || [])
    setBlocks(wsRes.blocks || [])
    setLayout(wsRes.layout || { order: [], hidden: [], spans: {}, side: [] })
  }, [])

  const refreshActivity = useCallback(async () => {
    const actRes = await jsonFetch<{ items: ActivityItem[]; unread: number }>('/api/activity')
    setActivities(actRes.items || [])
    setUnreadCount(actRes.unread || 0)
  }, [])

  const refreshSettings = useCallback(async () => {
    const setRes = await jsonFetch<{ module_settings: Record<string, Record<string, any>> }>('/api/settings')
    setModuleSettings(setRes.module_settings || {})
  }, [])

  const refreshWorkspace = useCallback(async () => {
    await Promise.all([
      refreshModulesAndTopology(),
      refreshSummary(),
      refreshActivity(),
      refreshSettings(),
    ])
  }, [refreshActivity, refreshModulesAndTopology, refreshSettings, refreshSummary])

  useEffect(() => {
    void refreshWorkspace()
  }, [refreshWorkspace])

  const routeModuleRef = useRef(route.module)
  const summaryStaleRef = useRef(false)
  useEffect(() => {
    routeModuleRef.current = route.module
    if (route.module === 'workspace' && summaryStaleRef.current) {
      summaryStaleRef.current = false
      void refreshSummary()
    }
  }, [refreshSummary, route.module])

  // Track visited modules for Keep-Alive mounting & clean up disabled modules
  useEffect(() => {
    if (route.module && route.module !== 'workspace' && isModuleEnabled(route.module)) {
      setVisitedModules((prev) => (prev.includes(route.module) ? prev : [...prev, route.module]))
    }
  }, [isModuleEnabled, route.module])

  useEffect(() => {
    setVisitedModules((prev) => {
      const next = prev.filter((id) => isModuleEnabled(id))
      return next.length === prev.length ? prev : next
    })
  }, [isModuleEnabled])

  // The live bus is the shell service's single stream (LiveProvider): fan out domain events with
  // targeted, debounced shell refreshes.
  const live = useLive()
  const sseConnected = live.connected
  useEffect(() => {
    const pendingTimers: Record<string, ReturnType<typeof setTimeout>> = {}
    const schedule = (key: string, fn: () => Promise<void>, delayMs = 300) => {
      if (pendingTimers[key]) clearTimeout(pendingTimers[key])
      pendingTimers[key] = setTimeout(() => {
        delete pendingTimers[key]
        void fn().catch(() => {})
      }, delayMs)
    }

    const off = live.subscribe((msg) => {
      try {
        if (msg.type === 'hello') return
        // Stream frames carry activity records nested; ctx.events gets the SDK's flat event.
        const raw = msg as LiveMessage & Partial<WorkbenchLiveEvent>
        const ev: WorkbenchLiveEvent = {
          ...raw,
          type: raw.type,
          source: raw.source ?? raw.activity?.module,
          summary: raw.summary ?? raw.activity?.title,
          detail: raw.detail ?? raw.activity?.detail,
          severity: raw.severity ?? raw.activity?.severity,
          link: raw.link ?? raw.activity?.link,
          seq: raw.seq ?? raw.activity?.seq,
        }
        liveSubsRef.current.forEach((cb) => {
          try {
            cb(ev)
          } catch {
            // isolate subscriber errors
          }
        })
        const t = ev.type || ''
        if (t === 'features.changed' || t === 'plugins.changed' || t === 'connectors.changed') {
          schedule('mods', refreshModulesAndTopology, 200)
          if (routeModuleRef.current === 'workspace') {
            schedule('summary', refreshSummary, 300)
          } else {
            summaryStaleRef.current = true
          }
        } else if (t === 'preferences.changed') {
          schedule('settings', refreshSettings, 250)
        } else if (t === 'activity.created' || t === 'schedule.reminder' || t === 'sync.conflict' || t === 'sync.pending') {
          schedule('activity', refreshActivity, 250)
          if (routeModuleRef.current === 'workspace') {
            schedule('summary', refreshSummary, 350)
          } else {
            summaryStaleRef.current = true
          }
        } else if (t.endsWith('.changed')) {
          if (routeModuleRef.current === 'workspace') {
            schedule('summary', refreshSummary, 350)
          } else {
            summaryStaleRef.current = true
          }
        }
      } catch {
        // isolate refresh errors
      }
    })
    return () => {
      Object.values(pendingTimers).forEach((timer) => clearTimeout(timer))
      off()
    }
  }, [live.subscribe, refreshActivity, refreshModulesAndTopology, refreshSettings, refreshSummary])

  // Lazy activation lifecycle for registered frontend modules
  const cleanupsRef = useRef<Map<string, CleanupFn>>(new Map())
  useEffect(() => {
    for (const mod of modules) {
      const enabled = isModuleEnabled(mod.id)
      const alreadyActive = cleanupsRef.current.has(mod.id)
      if (!enabled && alreadyActive) {
        cleanupsRef.current.get(mod.id)?.()
        cleanupsRef.current.delete(mod.id)
        continue
      }
      if (enabled && !alreadyActive && mod.setup) {
        const events = mod.activationEvents || ['onStartup']
        const shouldActivate =
          events.includes('onStartup') ||
          events.includes(`onPage:${route.module}`) ||
          route.module === 'workspace'
        if (shouldActivate) {
          const cleanup = mod.setup(makeContext(mod.id))
          cleanupsRef.current.set(mod.id, typeof cleanup === 'function' ? cleanup : () => {})
        }
      }
    }
  }, [isModuleEnabled, makeContext, modules, route.module])

  useEffect(() => {
    return () => {
      cleanupsRef.current.forEach((fn) => fn())
      cleanupsRef.current.clear()
    }
  }, [])

  // Keyboard shortcut Cmd/Ctrl + K for Command Palette & module-initiated shell drawer/settings triggers
  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'k') {
        ev.preventDefault()
        setCmdOpen((v) => !v)
      }
    }
    const onOpenActivity = () => setActivityOpen(true)
    const onOpenSettings = () => setSettingsOpen(true)
    const onOpenPalette = () => setCmdOpen(true)
    const paletteEv = openPaletteEvent()
    window.addEventListener('keydown', onKey)
    window.addEventListener('workbench:open-activity', onOpenActivity)
    window.addEventListener('workbench:open-settings', onOpenSettings)
    window.addEventListener(paletteEv, onOpenPalette)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('workbench:open-activity', onOpenActivity)
      window.removeEventListener('workbench:open-settings', onOpenSettings)
      window.removeEventListener(paletteEv, onOpenPalette)
    }
  }, [])

  const uiModuleMap = useMemo(() => {
    const m = new Map<string, WorkbenchModuleUI>()
    for (const mod of modules) m.set(mod.id, mod)
    return m
  }, [modules])

  const hasSyncModule = useMemo(() => manifests.some((m) => m.id === 'sync' && m.enabled), [manifests])
  const hasAI = useMemo(() => manifests.some((m) => m.id === 'ai' && m.enabled), [manifests])

  const openSettings = useCallback((tab: string = 'general', ref?: string) => {
    setSettingsTab(tab)
    setSyncFocusRef(ref)
    setSettingsOpen(true)
  }, [])
  // Shell services (contract v2): settings requests from openLink / useShellChrome.
  useEffect(() => {
    const onOpenPanel = (e: Event) => {
      const req = (e as CustomEvent<OpenPanelRequest>).detail
      if (req?.kind === 'settings') openSettings(req.tab || 'general', req.ref)
      else if (req?.kind === 'connectors') openSettings('extensions', req.ref)
    }
    const ev = openPanelEvent()
    window.addEventListener(ev, onOpenPanel)
    return () => window.removeEventListener(ev, onOpenPanel)
  }, [openSettings])
  // useLive().setCenterOpen(true) from a module opens the notification center.
  useEffect(() => {
    if (live.centerOpen) {
      setActivityOpen(true)
      live.setCenterOpen(false)
    }
  }, [live.centerOpen, live.setCenterOpen])

  // Runtime extensions (frontend plugins / external connectors) when the host serves them.
  const [hasExtensions, setHasExtensions] = useState(false)
  useEffect(() => {
    void jsonFetch<{ extensions?: boolean }>('/api/host')
      .then((h) => setHasExtensions(Boolean(h.extensions)))
      .catch(() => {})
  }, [])
  useKernelPluginHost({
    keyPrefix: brand.storage_prefix || brand.app_id || 'workbench',
    broker: brokerRef.current!,
    ui,
    media,
    route,
    navigate: onNavigate,
    subscribeLive: eventsClient.subscribe,
    registerCommands: (group, items) => {
      const tok = Symbol(group)
      dynamicCommandsRef.current.set(tok, {
        moduleId: group,
        items: items.map((c) => ({ id: c.id, title: c.title, sub: c.sub || c.category, run: () => c.run() })),
      })
      setCmdTick((t) => t + 1)
      return () => {
        if (dynamicCommandsRef.current.delete(tok)) setCmdTick((t) => t + 1)
      }
    },
    openSettings,
  })
  const pluginRail = usePluginRail()
  const pluginPageIds = usePluginPageIds()
  const extensionBlockTitle = useExtensionBlockTitle()
  const onPluginPage = hasExtensions && pluginPageIds.has(route.module)

  // Handle route navigation targeting settings (e.g. from activity feed links)
  useEffect(() => {
    if (route.module === 'settings') {
      openSettings(route.tab || 'general', route.ref)
      onNavigate({ module: 'workspace' })
    }
  }, [route.module, route.tab, route.ref, openSettings, onNavigate])

  const visibleRailModules = useMemo(() => {
    const out: { id: string; title: string; icon?: string; ui?: WorkbenchModuleUI }[] = []
    const seen = new Set<string>()
    for (const man of manifests) {
      if (!man.enabled) continue
      const uiMod = uiModuleMap.get(man.id)
      if (man.kind === 'system' && !uiMod) continue
      seen.add(man.id)
      out.push({
        id: man.id,
        title: uiMod?.title || man.title,
        icon: uiMod?.icon || man.icon,
        ui: uiMod,
      })
    }
    for (const uiMod of modules) {
      if (!seen.has(uiMod.id) && isModuleEnabled(uiMod.id)) {
        out.push({ id: uiMod.id, title: uiMod.title, icon: uiMod.icon, ui: uiMod })
      }
    }
    return out
  }, [isModuleEnabled, manifests, modules, uiModuleMap])

  const activeModuleUI = route.module !== 'workspace' ? uiModuleMap.get(route.module) : undefined
  const activeTab = route.tab || activeModuleUI?.navItems?.[0]?.id || 'overview'
  if (route.module !== 'workspace') {
    lastRouteByModRef.current.set(route.module, { tab: activeTab, ref: route.ref })
  }

  const saveLayout = async (next: WorkspaceLayout) => {
    setLayout(next)
    try {
      const saved = await jsonFetch<WorkspaceLayout>('/api/workspace/layout', {
        method: 'PUT',
        body: JSON.stringify(next),
      })
      setLayout(saved)
    } catch (err: any) {
      ui.toast({ tone: 'error', message: err.message || '保存布局失败' })
    }
  }

  const moveBlock = (blockId: string, dir: -1 | 1) => {
    const order = [...layout.order]
    const idx = order.indexOf(blockId)
    if (idx < 0) return
    const target = idx + dir
    if (target < 0 || target >= order.length) return
    ;[order[idx], order[target]] = [order[target], order[idx]]
    void saveLayout({ ...layout, order })
  }

  const reorderBlock = (draggedId: string, targetId: string, targetSide: boolean) => {
    if (!draggedId || draggedId === targetId) return
    const order = layout.order.filter((id) => id !== draggedId)
    const targetIdx = order.indexOf(targetId)
    if (targetIdx < 0) {
      order.push(draggedId)
    } else {
      order.splice(targetIdx, 0, draggedId)
    }
    const sideSet = new Set(layout.side || [])
    if (targetSide) sideSet.add(draggedId)
    else sideSet.delete(draggedId)
    void saveLayout({ ...layout, order, side: Array.from(sideSet) })
  }

  const moveBlockToZone = (blockId: string, toSide: boolean) => {
    const sideSet = new Set(layout.side || [])
    if (toSide) sideSet.add(blockId)
    else sideSet.delete(blockId)
    void saveLayout({ ...layout, side: Array.from(sideSet) })
  }

  const SPAN_OPTIONS: { value: 3 | 4 | 6 | 8 | 12; label: string }[] = [
    { value: 3, label: '1/4' },
    { value: 4, label: '1/3' },
    { value: 6, label: '1/2' },
    { value: 8, label: '2/3' },
    { value: 12, label: '整行' },
  ]

  const setBlockSpan = (blockId: string, nextSpan: 3 | 4 | 6 | 8 | 12) => {
    void saveLayout({ ...layout, spans: { ...(layout.spans || {}), [blockId]: nextSpan } })
  }

  const toggleBlockHidden = (blockId: string) => {
    const set = new Set(layout.hidden || [])
    if (set.has(blockId)) set.delete(blockId)
    else set.add(blockId)
    void saveLayout({ ...layout, hidden: Array.from(set) })
  }

  const toggleModuleEnabled = async (id: string, enabled: boolean) => {
    try {
      await jsonFetch(`/api/modules/${encodeURIComponent(id)}/toggle`, {
        method: 'PUT',
        body: JSON.stringify({ enabled }),
      })
      ui.toast({ tone: 'ok', message: `${enabled ? '已启用' : '已停用'}模块 ${id}` })
      await refreshWorkspace()
      if (!enabled && route.module === id) {
        onNavigate({ module: 'workspace' })
      }
    } catch (err: any) {
      ui.toast({ tone: 'error', message: err.message })
    }
  }

  const allAlerts = useMemo(() => summaries.flatMap((s) => s.alerts || []), [summaries])
  const summaryByModule = useMemo(() => {
    const m = new Map<string, ModuleSummary>()
    for (const s of summaries) m.set(s.module_id, s)
    return m
  }, [summaries])
  const blockMetaMap = useMemo(() => {
    const m = new Map<string, WorkspaceBlockMeta>()
    for (const b of blocks) {
      const extTitle = isExtensionBlock(b.id) ? extensionBlockTitle(b.id) : undefined
      m.set(b.id, extTitle ? { ...b, title: extTitle } : b)
    }
    return m
  }, [blocks, extensionBlockTitle])

  const allCommands = useMemo(() => {
    const cmds: { id: string; title: string; sub?: string; run: () => void }[] = [
      { id: 'go:home', title: '前往：工作台首页', sub: '导航', run: () => onNavigate({ module: 'workspace' }) },
      { id: 'open:settings', title: '打开：统一设置与模块开关', sub: '宿主设置', run: () => openSettings('general') },
      ...(hasSyncModule
        ? [{ id: 'open:sync', title: '打开：多端同步与备份设置', sub: '宿主设置', run: () => openSettings('sync') }]
        : []),
      {
        id: 'theme:toggle',
        title: `切换外观主题（当前：${theme === 'dark' ? '深色' : '浅色'}）`,
        sub: '视觉令牌',
        run: () => onChangeThemeMode(theme === 'dark' ? 'light' : 'dark'),
      },
    ]
    for (const m of visibleRailModules) {
      cmds.push({
        id: `go:${m.id}`,
        title: `前往模块：${m.title}`,
        sub: m.id,
        run: () => onNavigate({ module: m.id }),
      })
      if (m.ui?.commands) {
        for (const c of m.ui.commands) {
          cmds.push({
            id: `${m.id}:${c.id}`,
            title: c.title,
            sub: c.sub || m.title,
            run: () => c.run(makeContext(m.id)),
          })
        }
      }
    }
    // Merge dynamically registered commands from active modules (ctx.commands.register)
    for (const entry of dynamicCommandsRef.current.values()) {
      if (!isModuleEnabled(entry.moduleId)) continue
      const modTitle = uiModuleMap.get(entry.moduleId)?.title || entry.moduleId
      for (const c of entry.items) {
        cmds.push({
          id: `dyn:${entry.moduleId}:${c.id}`,
          title: c.title,
          sub: c.sub || modTitle,
          run: () => c.run(makeContext(entry.moduleId)),
        })
      }
    }
    const q = cmdQuery.trim().toLowerCase()
    if (!q) return cmds
    return cmds.filter((c) => c.title.toLowerCase().includes(q) || (c.sub || '').toLowerCase().includes(q))
  }, [cmdQuery, cmdTick, hasSyncModule, isModuleEnabled, makeContext, onChangeThemeMode, onNavigate, openSettings, theme, uiModuleMap, visibleRailModules])

  const isFullBleed = route.module !== 'workspace' && Boolean(activeModuleUI?.fullBleed)
  const showSecondaryNav =
    !isFullBleed && !navCollapsed && Boolean(activeModuleUI?.navItems && activeModuleUI.navItems.length > 0)

  return (
    <div
      style={{
        display: 'flex',
        height: '100vh',
        overflow: 'hidden',
        background: 'var(--color-canvas)',
        // The plugin right dock is fixed to the viewport edge and publishes its width.
        paddingRight: 'var(--right-dock-w, 0px)',
        boxSizing: 'border-box',
      }}
    >
      {hasExtensions && <PluginRuntimeBridge />}
      {/* 56px Primary Navigation Rail */}
      <aside
        aria-label="主导航栏"
        style={{
          width: 'var(--rail-w)',
          flexShrink: 0,
          background: 'var(--color-surface)',
          borderRight: '1px solid var(--color-hairline)',
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          padding: '12px 0',
          gap: 8,
          zIndex: 20,
        }}
      >
        <button
          type="button"
          onClick={() => onNavigate({ module: 'workspace' })}
          title={`${brand.app_name} (${brand.version})`}
          style={{
            width: 36,
            height: 36,
            borderRadius: 10,
            border: 'none',
            background: 'var(--color-primary)',
            color: '#fff',
            fontWeight: 700,
            fontSize: 15,
            cursor: 'pointer',
            marginBottom: 6,
            display: 'inline-flex',
            alignItems: 'center',
            justifyContent: 'center',
          }}
        >
          {brand.app_name.slice(0, 1).toUpperCase()}
        </button>

        <RailIconButton
          active={route.module === 'workspace'}
          label="工作台"
          onClick={() => onNavigate({ module: 'workspace' })}
        >
          <Home size={18} />
        </RailIconButton>

        <div style={{ width: 24, height: 1, background: 'var(--color-hairline)', margin: '2px 0' }} />

        {visibleRailModules.map((m) => {
          const IconComp = m.ui?.iconComponent
          return (
            <RailIconButton
              key={m.id}
              active={route.module === m.id}
              label={m.title}
              onClick={() => onNavigate({ module: m.id })}
            >
              {IconComp ? <IconComp size={18} /> : renderIcon(m.icon || m.id, 18)}
            </RailIconButton>
          )
        })}

        {hasExtensions &&
          pluginRail.map((p) => (
            <RailIconButton key={`plugin:${p.id}`} active={route.module === p.id} label={p.title} onClick={() => onNavigate({ module: p.id })}>
              <p.Icon size={18} />
            </RailIconButton>
          ))}

        <div style={{ flex: 1 }} />

        <RailIconButton
          active={false}
          label={theme === 'dark' ? '切换浅色模式' : '切换深色模式'}
          onClick={() => onChangeThemeMode(theme === 'dark' ? 'light' : 'dark')}
        >
          {theme === 'dark' ? <Sun size={17} /> : <Moon size={17} />}
        </RailIconButton>

        <RailIconButton active={settingsOpen} label="统一设置" onClick={() => setSettingsOpen(true)}>
          <Settings size={18} />
        </RailIconButton>

        {(hasPassword || brand.require_auth) && (
          <RailIconButton
            active={false}
            label="退出登录"
            onClick={async () => {
              await fetch('/api/auth/logout', { method: 'POST' })
              onLoggedOut()
            }}
          >
            <LogOut size={17} />
          </RailIconButton>
        )}
      </aside>

      {/* Optional 232px Collapsible Secondary Nav Panel */}
      {showSecondaryNav && activeModuleUI && (
        <aside
          aria-label="模块二级导航"
          style={{
            width: 'var(--nav-panel-w)',
            flexShrink: 0,
            background: 'var(--color-surface)',
            borderRight: '1px solid var(--color-hairline)',
            padding: '16px 12px',
            display: 'flex',
            flexDirection: 'column',
            gap: 4,
          }}
        >
          <div style={{ padding: '0 8px 10px', borderBottom: '1px solid var(--color-hairline-soft)', marginBottom: 6 }}>
            <div style={{ fontSize: 14, fontWeight: 600 }}>{activeModuleUI.title}</div>
            {activeModuleUI.subtitle && (
              <div style={{ fontSize: 12, color: 'var(--color-muted)', marginTop: 2 }}>{activeModuleUI.subtitle}</div>
            )}
          </div>
          {activeModuleUI.navItems?.map((item) => {
            const active = activeTab === item.id
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => onNavigate({ module: activeModuleUI.id, tab: item.id })}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  height: 34,
                  padding: '0 10px',
                  borderRadius: 'var(--radius-md)',
                  border: 'none',
                  background: active ? 'var(--color-primary-soft)' : 'transparent',
                  color: active ? 'var(--color-primary)' : 'var(--color-ink)',
                  fontWeight: active ? 600 : 500,
                  fontSize: 13,
                  cursor: 'pointer',
                  textAlign: 'left',
                }}
              >
                <span>{item.label}</span>
                {item.badge !== undefined && (
                  <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                    {item.badge}
                  </span>
                )}
              </button>
            )
          })}
        </aside>
      )}

      {/* Main Content Shell */}
      <div style={{ flex: 1, minWidth: 0, height: '100vh', overflow: 'hidden', display: 'flex', flexDirection: 'column' }}>
        {/* 56px Topbar */}
        <header
          style={{
            height: 'var(--topbar-h)',
            borderBottom: '1px solid var(--color-hairline)',
            background: 'var(--color-elevated)',
            padding: '0 20px',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
            position: 'sticky',
            top: 0,
            zIndex: 15,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
            {!isFullBleed && activeModuleUI?.navItems && activeModuleUI.navItems.length > 0 && (
              <button
                type="button"
                className="ui-btn ui-btn-ghost"
                onClick={() => setNavCollapsed((v) => !v)}
                aria-label="折叠二级导航"
                style={{ width: 30, padding: 0 }}
              >
                {navCollapsed ? <PanelLeftOpen size={16} /> : <PanelLeftClose size={16} />}
              </button>
            )}
            <span style={{ fontWeight: 600, fontSize: 14.5 }}>{brand.app_name}</span>
            <span style={{ color: 'var(--color-subtle)' }}>/</span>
            <span style={{ fontSize: 14, color: 'var(--color-muted)' }}>
              {route.module === 'workspace'
                ? '工作台总览'
                : activeModuleUI?.title ||
                  manifests.find((m) => m.id === route.module)?.title ||
                  pluginRail.find((p) => p.id === route.module)?.title ||
                  route.module}
            </span>
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <Pill tone={sseConnected ? 'ok' : 'muted'} label={sseConnected ? '实时总线在线' : '离线快照'} />

            {route.module === 'workspace' && (
              <button
                type="button"
                className={`ui-btn ${editingHome ? 'ui-btn-primary' : ''}`}
                onClick={() => setEditingHome((v) => !v)}
              >
                <Sliders size={14} />
                <span>{editingHome ? '完成编排' : '编排工作台'}</span>
              </button>
            )}

            <button type="button" className="ui-btn" onClick={() => setCmdOpen(true)} title="命令面板 (⌘K)">
              <Search size={14} />
              <span style={{ color: 'var(--color-muted)' }}>搜索命令…</span>
              <kbd
                className="font-mono"
                style={{
                  fontSize: 11,
                  padding: '1px 5px',
                  borderRadius: 4,
                  background: 'var(--color-surface)',
                  border: '1px solid var(--color-hairline)',
                }}
              >
                ⌘K
              </kbd>
            </button>

            <button
              type="button"
              className="ui-btn"
              onClick={async () => {
                setActivityOpen(true)
                if (unreadCount > 0) {
                  await fetch('/api/activity/read-all', { method: 'POST' })
                  setUnreadCount(0)
                }
              }}
              aria-label="活动与通知中心"
            >
              <Bell size={15} />
              {unreadCount > 0 && (
                <span
                  className="font-mono"
                  style={{
                    fontSize: 11,
                    padding: '0 6px',
                    borderRadius: 999,
                    background: 'var(--color-tone-error)',
                    color: '#fff',
                  }}
                >
                  {unreadCount}
                </span>
              )}
            </button>
          </div>
        </header>

        {/* Page Body */}
        <main
          style={
            isFullBleed
              ? { flex: 1, minHeight: 0, overflow: 'hidden', display: 'flex', flexDirection: 'column' }
              : { flex: 1, minHeight: 0, overflowY: 'auto' }
          }
        >
          <div
            style={
              isFullBleed
                ? { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }
                : { padding: '24px', maxWidth: 1360, width: '100%', margin: '0 auto' }
            }
          >
          {route.module === 'workspace' ? (
            <div>
              <div style={{ marginBottom: 20, display: 'flex', alignItems: 'baseline', justifyContent: 'space-between' }}>
                <div>
                  <h1 style={{ margin: 0, fontSize: 22, fontWeight: 700, letterSpacing: '-0.01em' }}>
                    {brand.app_name}
                  </h1>
                  {brand.tagline && (
                    <div style={{ fontSize: 13.5, color: 'var(--color-muted)', marginTop: 4 }}>{brand.tagline}</div>
                  )}
                </div>
                <div className="font-mono" style={{ fontSize: 12, color: 'var(--color-muted)' }}>
                  app_id: {brand.app_id} · modules: {visibleRailModules.length}
                </div>
              </div>

              {editingHome && (
                <div
                  style={{
                    marginBottom: 16,
                    padding: '12px 16px',
                    borderRadius: 'var(--radius-lg)',
                    background: 'var(--color-primary-soft)',
                    border: '1px solid var(--color-primary)',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    flexWrap: 'wrap',
                    gap: 10,
                  }}
                >
                  <div style={{ fontSize: 13 }}>
                    <strong>声明式首页编排模式：</strong>可拖拽卡片换位、拖入/移出右侧栏、切换宽度（1/4 · 1/3 · 1/2 · 2/3 · 整行）或显隐状态，停用模块重新开启后会自动恢复原位。
                  </div>
                  {(layout.hidden || []).length > 0 && (
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                      {layout.hidden.map((hid) => (
                        <button
                          key={hid}
                          type="button"
                          className="ui-btn"
                          onClick={() => toggleBlockHidden(hid)}
                          style={{ height: 28, fontSize: 12 }}
                        >
                          <Eye size={13} />
                          <span>恢复：{blockMetaMap.get(hid)?.title || hid}</span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}

              {(() => {
                const hiddenSet = new Set(layout.hidden || [])
                const sideSet = new Set(layout.side || [])
                const visibleIds = layout.order.filter((id) => !hiddenSet.has(id))
                const showSideColumn = isWide && (editingHome || visibleIds.some((id) => sideSet.has(id)))
                const mainIds = showSideColumn ? visibleIds.filter((id) => !sideSet.has(id)) : visibleIds
                const sideIds = showSideColumn ? visibleIds.filter((id) => sideSet.has(id)) : []

                const renderBlockItem = (blockId: string, inSide: boolean) => {
                  const meta = blockMetaMap.get(blockId)
                  const span = inSide ? 12 : layout.spans?.[blockId] || meta?.default_span || 6
                  const ownerMod = meta ? uiModuleMap.get(meta.module_id) : undefined
                  const CustomWidget = ownerMod?.HomeWidgets?.[blockId]
                  const isDragging = draggingBlockId === blockId

                  return (
                    <div
                      key={blockId}
                      draggable={editingHome}
                      onDragStart={(e) => {
                        if (!editingHome) return
                        setDraggingBlockId(blockId)
                        e.dataTransfer.effectAllowed = 'move'
                        e.dataTransfer.setData('text/plain', blockId)
                      }}
                      onDragEnd={() => {
                        setDraggingBlockId(null)
                        setDragOverZone(null)
                      }}
                      onDragOver={(e) => {
                        if (!editingHome || !draggingBlockId || draggingBlockId === blockId) return
                        e.preventDefault()
                        e.dataTransfer.dropEffect = 'move'
                      }}
                      onDrop={(e) => {
                        if (!editingHome) return
                        e.preventDefault()
                        e.stopPropagation()
                        const src = draggingBlockId || e.dataTransfer.getData('text/plain')
                        setDraggingBlockId(null)
                        setDragOverZone(null)
                        if (src && src !== blockId) {
                          reorderBlock(src, blockId, inSide)
                        }
                      }}
                      style={{
                        gridColumn: inSide ? undefined : `span ${Math.min(12, Math.max(3, span))} / span ${Math.min(12, Math.max(3, span))}`,
                        minWidth: 0,
                        opacity: isDragging ? 0.45 : 1,
                        transition: 'opacity 120ms ease',
                      }}
                    >
                      {editingHome && (
                        <div
                          draggable={false}
                          onMouseDown={(e) => e.stopPropagation()}
                          onClick={(e) => e.stopPropagation()}
                          style={{
                            display: 'flex',
                            flexWrap: 'wrap',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: 6,
                            padding: '6px 10px',
                            marginBottom: 6,
                            borderRadius: 'var(--radius-md)',
                            background: 'var(--color-surface)',
                            border: '1px dashed var(--color-hairline-strong)',
                            fontSize: 12,
                            cursor: 'grab',
                          }}
                        >
                          <span style={{ fontWeight: 600, display: 'inline-flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
                            <GripVertical size={13} style={{ color: 'var(--color-muted)', flexShrink: 0 }} />
                            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {meta?.title || blockId}
                            </span>
                          </span>
                          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 4 }}>
                            <button
                              type="button"
                              className="ui-btn ui-btn-ghost"
                              style={{ height: 26, padding: '0 6px' }}
                              onClick={() => moveBlock(blockId, -1)}
                              title="上移"
                            >
                              <ArrowUp size={13} />
                            </button>
                            <button
                              type="button"
                              className="ui-btn ui-btn-ghost"
                              style={{ height: 26, padding: '0 6px' }}
                              onClick={() => moveBlock(blockId, 1)}
                              title="下移"
                            >
                              <ArrowDown size={13} />
                            </button>
                            {!inSide && (
                              <div
                                role="group"
                                aria-label={`${meta?.title || blockId} 宽度`}
                                style={{
                                  display: 'inline-flex',
                                  alignItems: 'center',
                                  gap: 2,
                                  padding: 2,
                                  borderRadius: 'var(--radius-sm)',
                                  background: 'var(--color-surface-sunken)',
                                  border: '1px solid var(--color-hairline)',
                                }}
                              >
                                {SPAN_OPTIONS.map((opt) => {
                                  const activeSpan = span === opt.value
                                  return (
                                    <button
                                      key={opt.value}
                                      type="button"
                                      onClick={() => setBlockSpan(blockId, opt.value)}
                                      title={`占主区宽度：${opt.label}（${opt.value}/12 列）`}
                                      style={{
                                        height: 22,
                                        padding: '0 6px',
                                        border: 'none',
                                        borderRadius: 4,
                                        fontSize: 11,
                                        fontFamily: 'var(--font-mono)',
                                        fontWeight: activeSpan ? 600 : 400,
                                        cursor: 'pointer',
                                        background: activeSpan ? 'var(--color-primary)' : 'transparent',
                                        color: activeSpan ? '#fff' : 'var(--color-muted)',
                                      }}
                                    >
                                      {opt.label}
                                    </button>
                                  )
                                })}
                              </div>
                            )}
                            {isWide && (
                              <button
                                type="button"
                                className="ui-btn ui-btn-ghost"
                                style={{ height: 26, padding: '0 6px' }}
                                onClick={() => moveBlockToZone(blockId, !inSide)}
                                title={inSide ? '移回主区域' : '移至右侧栏'}
                              >
                                <PanelRight size={13} />
                                <span>{inSide ? '主区' : '侧栏'}</span>
                              </button>
                            )}
                            <button
                              type="button"
                              className="ui-btn ui-btn-ghost"
                              style={{ height: 26, padding: '0 6px' }}
                              onClick={() => toggleBlockHidden(blockId)}
                              title="隐藏区块"
                            >
                              <EyeOff size={13} />
                            </button>
                          </div>
                        </div>
                      )}

                      {blockId === 'alerts' ? (
                        <Card
                          title="系统状态与统一健康度"
                          subtitle={
                            allAlerts.length === 0
                              ? '所有已激活模块运行正常，能力总线与本地加密存储就绪'
                              : `发现 ${allAlerts.length} 项待关注提醒`
                          }
                          action={
                            <Pill
                              tone={allAlerts.length === 0 ? 'ok' : 'warn'}
                              label={allAlerts.length === 0 ? '全部正常' : `${allAlerts.length} 项提醒`}
                            />
                          }
                        >
                          {allAlerts.length === 0 ? (
                            <div style={{ fontSize: 13, color: 'var(--color-muted)' }}>
                              当前宿主运行于 <span className="font-mono">{brand.profile}</span> 模式，已挂载{' '}
                              <strong>{visibleRailModules.length}</strong> 个功能模块。点击右上角「编排工作台」或左下角「统一设置」可随时定制你的专属面板。
                            </div>
                          ) : (
                            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                              {allAlerts.map((a) => (
                                <div
                                  key={a.id}
                                  style={{
                                    display: 'flex',
                                    alignItems: 'center',
                                    justifyContent: 'space-between',
                                    padding: '8px 12px',
                                    borderRadius: 'var(--radius-md)',
                                    background: 'var(--color-surface)',
                                  }}
                                >
                                  <div>
                                    <Pill tone={a.severity} label={a.title} />
                                    {a.detail && (
                                      <span style={{ marginLeft: 8, fontSize: 12.5, color: 'var(--color-muted)' }}>
                                        {a.detail}
                                      </span>
                                    )}
                                  </div>
                                  {a.link && (
                                    <button
                                      type="button"
                                      className="ui-btn"
                                      style={{ height: 28, fontSize: 12 }}
                                      onClick={() => onNavigate(a.link!)}
                                    >
                                      查看
                                    </button>
                                  )}
                                </div>
                              ))}
                            </div>
                          )}
                        </Card>
                      ) : blockId === 'activity' ? (
                        <Card
                          title="最近系统与模块动态"
                          subtitle="来自宿主事件总线（SSE）的持久化活动流"
                          action={<Activity size={16} style={{ color: 'var(--color-muted)' }} />}
                        >
                          {activities.length === 0 ? (
                            <div style={{ fontSize: 13, color: 'var(--color-muted)' }}>
                              暂无近期活动事件。当模块保存记录、触发能力或变更开关时会自动记录在此。
                            </div>
                          ) : (
                            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                              {activities.slice(0, 5).map((act) => (
                                <div
                                  key={act.seq}
                                  style={{
                                    display: 'flex',
                                    alignItems: 'center',
                                    justifyContent: 'space-between',
                                    fontSize: 13,
                                    padding: '6px 0',
                                    borderBottom: '1px solid var(--color-hairline-soft)',
                                  }}
                                >
                                  <div>
                                    <span style={{ fontWeight: 500 }}>{act.title}</span>
                                    <span style={{ color: 'var(--color-muted)', marginLeft: 8, fontSize: 12 }}>
                                      [{act.module}]
                                    </span>
                                  </div>
                                  <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-subtle)' }}>
                                    {new Date(act.at).toLocaleTimeString()}
                                  </span>
                                </div>
                              ))}
                            </div>
                          )}
                        </Card>
                      ) : hasExtensions && isExtensionBlock(blockId) ? (
                        <ExtensionHomeWidget blockId={blockId} editing={editingHome} span={span} inSide={inSide} />
                      ) : CustomWidget && meta ? (
                        <CustomWidget ctx={makeContext(meta.module_id)} span={span} />
                      ) : (
                        <SummaryBlockCard
                          meta={meta || { id: blockId, module_id: blockId, title: blockId, default_span: span }}
                          summary={summaryByModule.get(meta?.module_id || blockId)}
                          onOpen={() => onNavigate({ module: meta?.module_id || blockId })}
                        />
                      )}
                    </div>
                  )
                }

                return (
                  <div style={{ display: 'flex', alignItems: 'flex-start', gap: 16 }}>
                    {/* 12-Column Primary Workbench Grid */}
                    <div
                      onDragOver={(e) => {
                        if (!editingHome || !draggingBlockId) return
                        e.preventDefault()
                        setDragOverZone('main')
                      }}
                      onDrop={(e) => {
                        if (!editingHome) return
                        e.preventDefault()
                        const src = draggingBlockId || e.dataTransfer.getData('text/plain')
                        setDraggingBlockId(null)
                        setDragOverZone(null)
                        if (src) moveBlockToZone(src, false)
                      }}
                      style={{
                        flex: 1,
                        minWidth: 0,
                        display: 'grid',
                        gridTemplateColumns: 'repeat(12, minmax(0, 1fr))',
                        gap: 16,
                        outline:
                          editingHome && dragOverZone === 'main'
                            ? '2px dashed var(--color-primary)'
                            : undefined,
                        borderRadius: 'var(--radius-lg)',
                      }}
                    >
                      {mainIds.map((id) => renderBlockItem(id, false))}
                    </div>

                    {/* Optional Wide-Screen Right Sidebar (`layout.side`) */}
                    {showSideColumn && (
                      <div
                        onDragOver={(e) => {
                          if (!editingHome || !draggingBlockId) return
                          e.preventDefault()
                          setDragOverZone('side')
                        }}
                        onDragLeave={() => {
                          if (dragOverZone === 'side') setDragOverZone(null)
                        }}
                        onDrop={(e) => {
                          if (!editingHome) return
                          e.preventDefault()
                          const src = draggingBlockId || e.dataTransfer.getData('text/plain')
                          setDraggingBlockId(null)
                          setDragOverZone(null)
                          if (src) moveBlockToZone(src, true)
                        }}
                        style={{
                          width: 340,
                          flexShrink: 0,
                          display: 'flex',
                          flexDirection: 'column',
                          gap: 16,
                          minHeight: editingHome ? 200 : undefined,
                          padding: editingHome ? 10 : 0,
                          borderRadius: 'var(--radius-lg)',
                          border: editingHome
                            ? `1.5px dashed ${dragOverZone === 'side' ? 'var(--color-primary)' : 'var(--color-hairline-strong)'}`
                            : undefined,
                          background:
                            editingHome && dragOverZone === 'side'
                              ? 'var(--color-primary-soft)'
                              : undefined,
                        }}
                      >
                        {sideIds.length === 0 && editingHome ? (
                          <div
                            style={{
                              fontSize: 12.5,
                              color: 'var(--color-muted)',
                              textAlign: 'center',
                              padding: '32px 12px',
                            }}
                          >
                            拖拽卡片到此处放入右侧栏
                          </div>
                        ) : (
                          sideIds.map((id) => renderBlockItem(id, true))
                        )}
                      </div>
                    )}
                  </div>
                )
              })()}
            </div>
          ) : null}

          {/* Keep-Alive + Lazy Mounted Module Pages */}
          {visitedModules.map((modId) => {
            const mod = uiModuleMap.get(modId)
            if (!mod || !isModuleEnabled(modId)) return null
            let PageComp: React.ComponentType<WorkbenchPageProps> | null = mod.Page || null
            if (!PageComp && mod.lazyPage) {
              let cached = lazyPagesRef.current.get(modId)
              if (!cached) {
                cached = React.lazy(mod.lazyPage)
                lazyPagesRef.current.set(modId, cached)
              }
              PageComp = cached
            }
            if (!PageComp) return null
            const isCurrent = route.module === modId
            const remembered = lastRouteByModRef.current.get(modId)
            const modTab = isCurrent ? activeTab : remembered?.tab || mod.navItems?.[0]?.id || 'overview'
            const modRef = isCurrent ? route.ref : remembered?.ref
            return (
              <div
                key={modId}
                style={
                  isCurrent
                    ? mod.fullBleed
                      ? { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }
                      : { display: 'block' }
                    : { display: 'none' }
                }
              >
                <Suspense
                  fallback={
                    <div style={{ padding: 32, textAlign: 'center', color: 'var(--color-muted)', fontSize: 13 }}>
                      正在加载模块 {mod.title}…
                    </div>
                  }
                >
                  <PageComp
                    ctx={makeContext(mod.id)}
                    active={isCurrent}
                    activeTab={modTab}
                    activeRef={modRef}
                    onSelectTab={(tab) => onNavigate({ module: mod.id, tab })}
                    onClearRef={() => onNavigate({ module: mod.id, tab: modTab })}
                  />
                </Suspense>
              </div>
            )
          })}

          {hasExtensions && (
            <div style={onPluginPage ? { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' } : { display: 'contents' }}>
              <PluginPages module={route.module} />
            </div>
          )}

          {route.module !== 'workspace' && !onPluginPage && (!activeModuleUI || (!activeModuleUI.Page && !activeModuleUI.lazyPage)) ? (
            <EmptyState
              title={`模块「${route.module}」尚未注册前端视图或已被停用`}
              hint="该模块可能仅提供后端 API / Broker 能力，或者尚未在前端入口传入 modules 列表。"
              action={
                <button type="button" className="ui-btn ui-btn-primary" onClick={() => onNavigate({ module: 'workspace' })}>
                  返回工作台首页
                </button>
              }
            />
          ) : null}
          </div>
        </main>
        {hasExtensions && <RightDockHost />}
      </div>

      {/* Command Palette (Cmd+K) */}
      <Dialog
        open={cmdOpen}
        title="全局命令与跳转面板"
        subtitle="汇总宿主与所有已激活模块注册的快捷指令"
        onClose={() => setCmdOpen(false)}
        maxWidth={540}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 12 }}>
          <Command size={16} style={{ color: 'var(--color-muted)' }} />
          <input
            className="ui-input"
            autoFocus
            placeholder="输入模块名称或动作关键字…"
            value={cmdQuery}
            onChange={(e) => setCmdQuery(e.target.value)}
          />
        </div>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, maxHeight: 320, overflowY: 'auto' }}>
          {allCommands.map((c) => (
            <button
              key={c.id}
              type="button"
              onClick={() => {
                setCmdOpen(false)
                setCmdQuery('')
                c.run()
              }}
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                padding: '10px 12px',
                borderRadius: 'var(--radius-md)',
                border: '1px solid transparent',
                background: 'var(--color-surface)',
                color: 'var(--color-ink)',
                cursor: 'pointer',
                textAlign: 'left',
              }}
            >
              <span style={{ fontSize: 13.5, fontWeight: 500 }}>{c.title}</span>
              {c.sub && <span style={{ fontSize: 12, color: 'var(--color-muted)' }}>{c.sub}</span>}
            </button>
          ))}
        </div>
      </Dialog>

      {/* Activity Drawer */}
      <Drawer
        open={activityOpen}
        title="系统活动与事件中心"
        subtitle="所有模块通过 Events.Publish 投递的实时通知"
        onClose={() => setActivityOpen(false)}
      >
        {activities.length === 0 ? (
          <EmptyState title="暂无活动记录" hint="模块操作与跨模块能力调用动态将实时汇聚在此。" />
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            {activities.map((a) => (
              <div
                key={a.seq}
                style={{
                  padding: '10px 12px',
                  borderRadius: 'var(--radius-md)',
                  background: 'var(--color-surface)',
                  border: '1px solid var(--color-hairline)',
                }}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <Pill tone={(a.severity as Tone) || 'info'} label={a.module} />
                  <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                    {new Date(a.at).toLocaleString()}
                  </span>
                </div>
                <div style={{ fontSize: 13.5, fontWeight: 600, marginTop: 6 }}>{a.title}</div>
                {a.detail && <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 3 }}>{a.detail}</div>}
                {a.link?.module && (() => {
                  try {
                    const target = a.link as RouteTarget
                    return (
                      <div style={{ marginTop: 8 }}>
                        <button
                          type="button"
                          className="ui-btn"
                          style={{ height: 26, fontSize: 12 }}
                          onClick={() => {
                            setActivityOpen(false)
                            onNavigate(target)
                          }}
                        >
                          查看详情
                        </button>
                      </div>
                    )
                  } catch {
                    return null
                  }
                })()}
              </div>
            ))}
          </div>
        )}
      </Drawer>

      {/* Unified White-Label Settings Modal */}
      <Dialog
        open={settingsOpen}
        title={`${brand.app_name} · 统一设置中心`}
        subtitle="宿主外观、安全访问口令、模块热插拔开关、多端同步与能力总线拓扑"
        onClose={() => setSettingsOpen(false)}
        maxWidth={settingsTab === 'sync' ? 840 : settingsTab === 'extensions' ? 980 : extraSettingsTabs.find((t) => t.id === settingsTab)?.maxWidth || 700}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', overflowX: 'auto' }}>
            <Segmented<string>
              value={settingsTab}
              onChange={setSettingsTab}
              options={[
                { value: 'general', label: '通用与模块' },
                ...(hasAI ? [{ value: 'ai', label: 'AI 模型' }] : []),
                { value: 'tokens', label: '接入令牌' },
                { value: 'data', label: '模块数据' },
                ...(hasSyncModule ? [{ value: 'sync', label: '同步与备份' }] : []),
                ...(hasExtensions ? [{ value: 'extensions', label: '扩展' }] : []),
                ...extraSettingsTabs.map((t) => ({ value: t.id, label: t.label })),
              ]}
            />
          </div>

          {extraSettingsTabs.some((t) => t.id === settingsTab) ? (
            extraSettingsTabs
              .find((t) => t.id === settingsTab)!
              .render({
                close: () => setSettingsOpen(false),
                notify: (message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message }),
              })
          ) : settingsTab === 'extensions' && hasExtensions ? (
            <ExtensionsPane notify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })} />
          ) : settingsTab === 'data' ? (
            <ModuleDataPane moduleTitle={(id) => manifests.find((m) => m.id === id)?.title} />
          ) : settingsTab === 'tokens' ? (
            <APITokensPane
              onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
              confirm={async (o) =>
                (await ui.confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, tone: o.danger ? 'danger' : 'primary' })).confirmed
              }
            />
          ) : settingsTab === 'ai' && hasAI ? (
            <AISettingsPane
              events={eventsClient}
              onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
              confirm={async (o) =>
                (await ui.confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, tone: o.danger ? 'danger' : 'primary' })).confirmed
              }
            />
          ) : settingsTab === 'sync' && hasSyncModule ? (
            <SyncSettingsPane
              open={settingsOpen && settingsTab === 'sync'}
              events={eventsClient}
              focusRef={syncFocusRef}
              onFocusHandled={() => setSyncFocusRef(undefined)}
              onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
            />
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
          {/* Section 1: Theme */}
          <section>
            <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 8 }}>1. 视觉外观与主题令牌</div>
            <div style={{ display: 'flex', gap: 8 }}>
              {(['system', 'light', 'dark'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className={`ui-btn ${themeMode === m ? 'ui-btn-primary' : ''}`}
                  onClick={() => onChangeThemeMode(m)}
                >
                  {m === 'system' ? '跟随系统' : m === 'light' ? '浅色模式' : '深色模式'}
                </button>
              ))}
            </div>
          </section>

          {/* Section 2: Security Password */}
          <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
            <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 6 }}>2. 面板访问口令</div>
            <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginBottom: 10 }}>
              会话 Cookie 独立隔离为 <code className="font-mono">{brand.session_cookie}</code>，不会与同机其他基于 Workbench 构建的应用串号。
            </div>
            <div style={{ display: 'flex', gap: 8 }}>
              <input
                type="password"
                className="ui-input"
                placeholder="输入新访问口令（留空不修改）"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
              />
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={!newPassword.trim()}
                onClick={async () => {
                  try {
                    await jsonFetch('/api/settings', {
                      method: 'PUT',
                      body: JSON.stringify({ new_password: newPassword.trim() }),
                    })
                    setNewPassword('')
                    ui.toast({ tone: 'ok', message: '访问口令已更新' })
                  } catch (err: any) {
                    ui.toast({ tone: 'error', message: err.message })
                  }
                }}
              >
                更新口令
              </button>
            </div>
          </section>

          {/* Section 3: Module Toggles & Schema-Driven / Custom Module Settings */}
          <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
            <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 10 }}>3. 已接入功能模块与能力管理</div>
            {manifests.filter((m) => m.kind !== 'system').length === 0 ? (
              <div style={{ fontSize: 13, color: 'var(--color-muted)' }}>当前为空壳宿主（未挂载外部业务模块）。</div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                {manifests.filter((m) => m.kind !== 'system').map((man) => {
                  const vals = moduleSettings[man.id] || {}
                  const CustomSettings = uiModuleMap.get(man.id)?.SettingsPane
                  return (
                    <div
                      key={man.id}
                      style={{
                        padding: '12px 14px',
                        borderRadius: 'var(--radius-lg)',
                        background: 'var(--color-surface)',
                        border: '1px solid var(--color-hairline)',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
                        <div>
                          <div style={{ fontSize: 14, fontWeight: 600 }}>
                            {man.title}{' '}
                            <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                              ({man.id})
                            </span>
                          </div>
                          {man.description && (
                            <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 2 }}>
                              {man.description}
                            </div>
                          )}
                          {man.capabilities && man.capabilities.length > 0 && (
                            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 6 }}>
                              {man.capabilities.map((cap) => (
                                <Pill key={cap.id} tone="info" label={`开放能力: ${cap.id}`} />
                              ))}
                            </div>
                          )}
                        </div>
                        <Switch
                          checked={man.enabled}
                          label={`启用模块 ${man.title}`}
                          onChange={(next) => void toggleModuleEnabled(man.id, next)}
                        />
                      </div>

                      {man.enabled && CustomSettings && (
                        <div style={{ marginTop: 14, paddingTop: 14, borderTop: '1px dashed var(--color-hairline)' }}>
                          <CustomSettings ctx={makeContext(man.id)} />
                        </div>
                      )}

                      {man.enabled && man.settings_schema && man.settings_schema.length > 0 && (
                        <div
                          style={{
                            marginTop: 12,
                            paddingTop: 12,
                            borderTop: '1px dashed var(--color-hairline)',
                            display: 'flex',
                            flexDirection: 'column',
                            gap: 10,
                          }}
                        >
                          {man.settings_schema.map((field) => {
                            const curVal = vals[field.key] ?? field.default ?? ''
                            const draftKey = `${man.id}:${field.key}`
                            const inputVal = settingsDrafts[draftKey] !== undefined ? settingsDrafts[draftKey] : String(curVal)
                            const persistNextVals = async (nextVals: Record<string, any>) => {
                              setModuleSettings((p) => ({ ...p, [man.id]: nextVals }))
                              try {
                                await jsonFetch('/api/settings', {
                                  method: 'PUT',
                                  body: JSON.stringify({ module_id: man.id, values: nextVals }),
                                })
                                ui.toast({ tone: 'ok', message: `已保存 ${man.title} 配置` })
                              } catch (err: any) {
                                ui.toast({ tone: 'error', message: err?.message || `保存 ${man.title} 配置失败` })
                              }
                            }
                            return (
                              <div
                                key={field.key}
                                style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}
                              >
                                <div>
                                  <div style={{ fontSize: 13, fontWeight: 500 }}>{field.label}</div>
                                  {field.description && (
                                    <div style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>{field.description}</div>
                                  )}
                                </div>
                                {field.type === 'boolean' ? (
                                  <Switch
                                    checked={Boolean(curVal)}
                                    label={field.label}
                                    onChange={(next) => {
                                      void persistNextVals({ ...vals, [field.key]: next })
                                    }}
                                  />
                                ) : field.type === 'select' ? (
                                  <select
                                    className="ui-select"
                                    style={{ width: 160 }}
                                    value={String(curVal)}
                                    onChange={(e) => {
                                      void persistNextVals({ ...vals, [field.key]: e.target.value })
                                    }}
                                  >
                                    {(field.options || []).map((opt) => (
                                      <option key={opt.value} value={opt.value}>
                                        {opt.label}
                                      </option>
                                    ))}
                                  </select>
                                ) : (
                                  <input
                                    className="ui-input"
                                    style={{ width: 140 }}
                                    type={field.type === 'number' ? 'number' : field.type === 'secret' ? 'password' : 'text'}
                                    value={inputVal}
                                    onChange={(e) => {
                                      const raw = e.target.value
                                      setSettingsDrafts((d) => ({ ...d, [draftKey]: raw }))
                                    }}
                                    onBlur={() => {
                                      const raw = settingsDrafts[draftKey]
                                      if (raw === undefined) return
                                      setSettingsDrafts((d) => {
                                        const next = { ...d }
                                        delete next[draftKey]
                                        return next
                                      })
                                      let finalVal: any = raw
                                      if (field.type === 'number') {
                                        if (raw.trim() === '') {
                                          finalVal = field.default ?? 0
                                        } else {
                                          const parsed = Number(raw)
                                          if (!Number.isFinite(parsed)) {
                                            ui.toast({ tone: 'warn', message: `${field.label} 请输入有效数字` })
                                            return
                                          }
                                          finalVal = parsed
                                        }
                                      }
                                      if (finalVal === curVal) return
                                      void persistNextVals({ ...vals, [field.key]: finalVal })
                                    }}
                                  />
                                )}
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            )}
          </section>

          {/* Section 4: Live Capability & Slot Bus Topology */}
          <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
            <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 6 }}>4. 模块能力与插槽总线实时拓扑</div>
            <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginBottom: 12 }}>
              实时映射所有已激活模块注册的版本化能力、四重防越权门控状态、插槽注入数及累计跨模块调用计数。
            </div>
            {brokerRef.current && <CapabilityBusPanel runtime={brokerRef.current} />}
          </section>
            </div>
          )}
        </div>
      </Dialog>
    </div>
  )
}

function RailIconButton({
  active,
  label,
  onClick,
  children,
}: {
  active: boolean
  label: string
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      onClick={onClick}
      style={{
        width: 38,
        height: 38,
        borderRadius: 10,
        border: 'none',
        background: active ? 'var(--color-primary-soft)' : 'transparent',
        color: active ? 'var(--color-primary)' : 'var(--color-muted)',
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        cursor: 'pointer',
        position: 'relative',
      }}
    >
      {active && (
        <span
          style={{
            position: 'absolute',
            left: -9,
            width: 3,
            height: 18,
            borderRadius: 3,
            background: 'var(--color-primary)',
          }}
        />
      )}
      {children}
    </button>
  )
}

function SummaryBlockCard({
  meta,
  summary,
  onOpen,
}: {
  meta: WorkspaceBlockMeta
  summary?: ModuleSummary
  onOpen: () => void
}) {
  return (
    <Card
      title={summary?.title || meta.title}
      subtitle={summary?.headline || meta.description || '点击进入模块详情'}
      onClick={onOpen}
      action={<Pill tone={summary?.state || 'ok'} label={summary?.state === 'warn' ? '需关注' : '运行中'} />}
    >
      {summary?.error ? (
        <div style={{ fontSize: 12.5, color: 'var(--color-tone-error)' }}>{summary.error}</div>
      ) : (
        <StatGrid metrics={summary?.metrics || []} />
      )}
    </Card>
  )
}

export function WorkbenchRoot({
  modules,
  brandOverride,
  extraSettingsTabs,
}: {
  modules: WorkbenchModuleUI[]
  brandOverride?: Partial<BrandPayload>
  /** Host-specific settings pages appended to the settings center. */
  extraSettingsTabs?: SettingsTab[]
}) {
  const [brand, setBrand] = useState<BrandPayload | null>(null)
  const [authState, setAuthState] = useState<{
    loaded: boolean
    authenticated: boolean
    hasPassword: boolean
    setupNeeded: boolean
  }>({ loaded: false, authenticated: false, hasPassword: false, setupNeeded: false })
  const [loginInput, setLoginInput] = useState('')
  const [loginError, setLoginError] = useState('')
  const [route, setRouteState] = useState<RouteTarget>(() => parseRouteHash())
  const handleNavigate = useCallback((next: RouteTarget) => {
    setRouteState(next)
    if (typeof window !== 'undefined') {
      const nextHash = formatRouteHash(next)
      if (window.location.hash !== nextHash) {
        window.history.pushState(null, '', nextHash)
      }
    }
  }, [])
  useEffect(() => {
    const onHash = () => setRouteState(parseRouteHash())
    window.addEventListener('hashchange', onHash)
    window.addEventListener('popstate', onHash)
    return () => {
      window.removeEventListener('hashchange', onHash)
      window.removeEventListener('popstate', onHash)
    }
  }, [])
  const [themeMode, setThemeMode] = useState<'system' | 'light' | 'dark'>('system')
  const [resolvedTheme, setResolvedTheme] = useState<'light' | 'dark'>('light')

  // Bootstrap BrandConfig + Auth status
  useEffect(() => {
    Promise.all([
      jsonFetch<BrandPayload>('/api/brand'),
      jsonFetch<{ authenticated: boolean; has_password: boolean; setup_needed: boolean }>('/api/auth/status'),
    ])
      .then(([b, auth]) => {
        const merged = { ...b, ...brandOverride }
        // Shell services key their local storage, locks and events by the brand's storage prefix.
        configureShellHost({ keyPrefix: merged.storage_prefix || merged.app_id || 'workbench' })
        setBrand(merged)
        document.title = merged.tagline ? `${merged.app_name} — ${merged.tagline}` : merged.app_name
        if (merged.primary_color) {
          document.documentElement.style.setProperty('--color-primary', merged.primary_color)
          document.documentElement.style.setProperty(
            '--color-primary-soft',
            `color-mix(in srgb, ${merged.primary_color} 14%, transparent)`,
          )
        }
        const savedTheme = localStorage.getItem(`${merged.storage_prefix}theme`) as
          | 'system'
          | 'light'
          | 'dark'
          | null
        setThemeMode(savedTheme || merged.default_theme || 'system')
        setAuthState({
          loaded: true,
          authenticated: auth.authenticated,
          hasPassword: auth.has_password,
          setupNeeded: auth.setup_needed,
        })
      })
      .catch(() => {
        setAuthState((s) => ({ ...s, loaded: true }))
      })
  }, [brandOverride])

  // Apply light/dark theme token switcher
  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-color-scheme: dark)')
    const apply = () => {
      const next = themeMode === 'system' ? (mq?.matches ? 'dark' : 'light') : themeMode
      setResolvedTheme(next)
      applyThemeToDom(next)
    }
    apply()
    mq?.addEventListener?.('change', apply)
    return () => mq?.removeEventListener?.('change', apply)
  }, [themeMode])

  const handleChangeThemeMode = useCallback(
    (mode: 'system' | 'light' | 'dark') => {
      setThemeMode(mode)
      if (brand) {
        localStorage.setItem(`${brand.storage_prefix}theme`, mode)
      }
    },
    [brand],
  )

  if (!authState.loaded || !brand) {
    return (
      <div style={{ minHeight: '100vh', display: 'grid', placeItems: 'center', color: 'var(--color-muted)' }}>
        正在加载工作台内核…
      </div>
    )
  }

  if (!authState.authenticated) {
    return (
      <div style={{ minHeight: '100vh', display: 'grid', placeItems: 'center', padding: 20 }}>
        <div className="ui-card" style={{ width: '100%', maxWidth: 400, padding: 28 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 16 }}>
            <div
              style={{
                width: 36,
                height: 36,
                borderRadius: 10,
                background: 'var(--color-primary)',
                color: '#fff',
                display: 'grid',
                placeItems: 'center',
              }}
            >
              <Lock size={18} />
            </div>
            <div>
              <div style={{ fontSize: 17, fontWeight: 700 }}>{brand.app_name}</div>
              <div style={{ fontSize: 12.5, color: 'var(--color-muted)' }}>
                {authState.setupNeeded ? '首次启动：请输入终端日志输出的一次性初始化令牌' : '请输入访问口令解锁工作台'}
              </div>
            </div>
          </div>
          <form
            onSubmit={async (e) => {
              e.preventDefault()
              setLoginError('')
              try {
                await jsonFetch('/api/auth/login', {
                  method: 'POST',
                  body: JSON.stringify({ password: loginInput }),
                })
                setLoginInput('')
                setAuthState((s) => ({ ...s, authenticated: true }))
              } catch (err: any) {
                setLoginError(err.message || '登录失败')
              }
            }}
          >
            <input
              type="password"
              className="ui-input"
              autoFocus
              placeholder={authState.setupNeeded ? '一次性初始化令牌' : '访问口令'}
              value={loginInput}
              onChange={(e) => setLoginInput(e.target.value)}
            />
            {loginError && (
              <div style={{ color: 'var(--color-tone-error)', fontSize: 12.5, marginTop: 8 }}>{loginError}</div>
            )}
            <button type="submit" className="ui-btn ui-btn-primary" style={{ width: '100%', marginTop: 14 }}>
              进入 {brand.app_name}
            </button>
          </form>
        </div>
      </div>
    )
  }

  return (
    <HostUIProvider onNavigate={handleNavigate}>
      <LiveProvider>
      <FeaturesProvider>
      <MediaProvider storagePrefix={brand.storage_prefix} onNavigate={handleNavigate}>
        <ShellInner
          brand={brand}
          modules={modules}
          theme={resolvedTheme}
          themeMode={themeMode}
          onChangeThemeMode={handleChangeThemeMode}
          hasPassword={authState.hasPassword}
          onLoggedOut={() => setAuthState((s) => ({ ...s, authenticated: false }))}
          route={route}
          onNavigate={handleNavigate}
          extraSettingsTabs={extraSettingsTabs}
        />
      </MediaProvider>
      </FeaturesProvider>
      </LiveProvider>
    </HostUIProvider>
  )
}
