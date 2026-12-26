import { lazy, memo, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Circle, Loader2, Monitor, Moon, Puzzle, Sun } from 'lucide-react'
import type { BrandPayload, WorkbenchModuleUI, WorkbenchPageProps } from '@workbench/sdk'
import { COMPACT_QUERY, MOBILE_QUERY, useMediaQuery, usePresence } from '@workbench/ui'
import { WorkbenchBrokerRuntime } from '../broker'
import { AppShell, FrameLayout, FrameSidebarNav, homeSwitcherMeta, useSwitcherModules } from '../layout/AppShell'
import { CommandPalette } from '../layout/CommandPalette'
import { modulePageEnabled, moduleKeywords, shellModuleById } from '../layout/modules'
import { HomeModule } from '../home/HomeModule'
import { ErrorToasts, NotificationCenter, SyncAlerts } from '../home/NotificationCenter'
import { ShellChromeProvider, openPaletteEvent, useShellChrome as useChrome, type ShellChromeApi } from '../services/chrome'
import { setCommandSearch, setCommands, useCommandRegistry, type ShellCommand, type ShellCommandSearch } from '../services/commands'
import { ModuleDisabled } from '../services/components'
import { FeaturesProvider, useFeatures } from '../services/features'
import { authLostEvent, hostKey, shellApi } from '../services/host'
import { HostModalOutlet, HostUIProvider, hostUI, useHostNotify } from '../services/hostUI'
import { LiveProvider, notifyModuleMounted, openLink, openPanelEvent, useLive, useLiveEvent, type OpenPanelRequest } from '../services/live'
import { AudioPlayerProvider } from '../services/media/audio'
import { VideoPlayerProvider } from '../services/media/video'
import { AudioFloatingDock, VideoFloatingDock } from '../services/media/docks'
import { startPolling } from '../services/polling'
import { canonicalModule, isKnownModule, locationEvent, readHash, readSettingsRoute, settingsHref, writeHash, type RouteAlias } from '../services/routing'
import { useThemeController } from '../theme'
import { PluginPages, PluginRuntimeBridge, RightDockHost } from '../plugins/PluginHost'
import { pagePlugins, usePlugins } from '../plugins/store'
import type { PluginBrokerPort } from '../plugins/host'
import type { KernelSettingsEnv, SettingsCenterConfig, SettingsCenterProps, SettingsTab } from '../settings/types'
import { createModuleContext, moduleEventsClient, publishModuleEvent, setModuleContextResolver } from './moduleContext'
import { configureShellPluginHost } from './pluginHost'
import { setSlotHostBroker } from '../SlotHost'
import { getSlotHostBroker } from '../slotBroker'
import { LockScreen } from './LockScreen'
import { CornerDock } from './CornerDock'

/*
 * The workbench shell (docs/plans/shell-convergence.md C5): authentication and the lock screen, the
 * frame (rail, module panel, top bar, phone layout), module pages mounted on first visit and kept
 * alive, the ⌘K palette, the home page, the notification center, the settings and extensions
 * centers, plugins, and the distribution's providers, overlays and corner docks.
 */

export interface ConnectorsCenterProps {
  focus?: string
  onClose: () => void
  onChanged: () => void
  onNotify: (msg: string, opts?: any) => void
}

export interface WorkbenchShellOptions {
  /** Module declarations, in default sidebar order. */
  modules: WorkbenchModuleUI[]
  /**
   * Merged or renamed module IDs: "#deploy/hosts" opens projects (createWorkbenchApp; a distribution
   * that configures routing itself may keep its own resolver).
   */
  routeAliases?: Record<string, RouteAlias>
  /** Brand of the app (fetched from /api/brand when not given in full). */
  brand?: Partial<BrandPayload>
  /** The capability & slot broker (default: one owned by the shell). */
  broker?: WorkbenchBrokerRuntime
  /**
   * How the plugin runtime reaches the broker. createWorkbenchApp: plugin slot cards as SDK cards
   * (mounted in a ShadowRoot with the plugin's style.css); createWorkbenchHost: the broker itself
   * (plugin cards keep their plugin ID and mount through PluginMount). The kernel slot hosts render both.
   */
  pluginBrokerPort?: (b: WorkbenchBrokerRuntime) => PluginBrokerPort
  /** Feature ID of a module ID for the broker's enabled check (e.g. books → rss). */
  moduleFeature?: Record<string, string>
  /** The host serves frontend plugins / external connectors (default: GET /api/host `extensions`). */
  extensions?: boolean
  /** Wrap the shell content, outermost first (inside the live stream, features and media). */
  providers?: ComponentType<{ children: ReactNode }>[]
  /** Rendered once inside the shell: bridges, background hosts, drawers, floating docks. */
  overlays?: ComponentType[]
  /**
   * Stacked in the bottom-right corner dock, top to bottom (minimized terminals, audio players).
   * Default: the kernel's AudioFloatingDock; a distribution that lists its own includes it where it wants it.
   */
  cornerDock?: ComponentType[]
  /** Rendered last, above the corner dock (floating players). Default: the kernel's VideoFloatingDock. */
  floating?: ComponentType[]
  /** Labels of modules the palette may name that are not on the rail (e.g. merged pages). */
  moduleLabels?: Record<string, string>
  /** The settings tab an open-panel link (openLink settings/<tab>) opens; unknown tabs may map to 'general'. */
  normalizeSettingsTab?: (tab?: string) => string
  /** Called with every auth status the shell reads (also while locked). */
  onAuthStatus?: (status: any) => void
  /** The settings center (default: the kernel's, which reads `env`). */
  SettingsCenter?: ComponentType<SettingsCenterProps & { env: KernelSettingsEnv }>
  /** The distribution's tabs, general-tab cards, module panes and password endpoint of the settings center. */
  settings?: SettingsCenterConfig
  /** Extra tabs of the settings center (same as settings.tabs). */
  settingsTabs?: SettingsTab[]
  /** The extensions / connectors center (default: the settings center's extensions tab). */
  ConnectorsCenter?: ComponentType<ConnectorsCenterProps>
  /** Pages of backend connector modules (GET /api/modules kind "connector"), by connector ID. */
  connectorPages?: Record<string, ComponentType<{ active: boolean }>>
  /** Distribution ⌘K commands, listed after the modules' commands (a hook). */
  useCommands?: () => ShellCommand[]
  /** ⌘K searches by module ID, used while that module has not registered its own. */
  searches?: Partial<Record<string, ShellCommandSearch>>
  /** Media: the module of article audio tracks, and of video commands. */
  media?: { articleModule?: string; commandModule?: string }
  /** Lock screen: how to find the first-login setup token. */
  setupHint?: ReactNode
}

/** A terminal request (useShellChrome().openTerminal): the distribution's terminal dock opens it. */
export interface OpenTerminalRequest {
  host: any
  opts?: { cwd?: string; label?: string; command?: string }
}

/** Window event of terminal requests ("<prefix>:open-terminal"). */
export const openTerminalEvent = () => hostKey(':open-terminal')

type ManifestItem = { id: string; kind: string; enabled: boolean; title: string; state?: string }

const HOME = 'home'
const DEFAULT_CORNER_DOCK: ComponentType[] = [AudioFloatingDock]
const DEFAULT_FLOATING: ComponentType[] = [VideoFloatingDock]

function initialModule(): string {
  const h = readHash()
  if (h.module) return h.module
  try {
    const saved = localStorage.getItem(hostKey('_module'))
    if (saved && isKnownModule(canonicalModule(saved))) return canonicalModule(saved)
  } catch {
    // ignore
  }
  return HOME
}

function normalizeAuth(st: any): any {
  if (!st) return st
  return {
    ...st,
    setup_required: st.setup_required ?? st.setup_needed ?? false,
    password_enabled: st.password_enabled ?? st.has_password ?? false,
  }
}

/** Placeholder while the active module's chunk downloads (only shown for the module on screen). */
function ModuleLoading() {
  return (
    <div className="flex h-full min-h-[50vh] w-full items-center justify-center gap-2 text-[13px] text-muted">
      <Loader2 className="h-4 w-4 animate-spin" />
      加载中…
    </div>
  )
}

/** Runs after a lazy module mounts inside Suspense so queued cross-module link events can flush. */
function ModuleMountedSignal({ id }: { id: string }) {
  useEffect(() => {
    notifyModuleMounted(id)
  }, [id])
  return null
}

/**
 * Module pages mount on first visit and stay mounted afterwards, so state survives switching
 * without loading and holding every module's bundle, tree and initial payload on startup.
 */
function useLazyVisitMount(module: string): (id: string) => boolean {
  const [seen, setSeen] = useState<Record<string, boolean>>(() => ({ [module]: true }))
  useEffect(() => {
    setSeen((s) => (s[module] ? s : { ...s, [module]: true }))
  }, [module])
  return useCallback((id: string) => !!seen[id], [seen])
}

/** The current tab / ref of the address, following hash and in-app route changes. */
function useRoute(): { module: string; tab: string; ref?: string } {
  const read = () => {
    const h = readHash() as any
    return { module: h.module || '', tab: h.tab || '', ref: h.ref }
  }
  const [r, setR] = useState(read)
  useEffect(() => {
    const on = () => setR(read())
    window.addEventListener('hashchange', on)
    window.addEventListener(locationEvent(), on)
    return () => {
      window.removeEventListener('hashchange', on)
      window.removeEventListener(locationEvent(), on)
    }
  }, [])
  return r
}

/** Keeps a plain page's DOM in one host element that moves into the frame's main slot while active. */
function KeptAlivePage({ mod, active, children }: { mod: WorkbenchModuleUI; active: boolean; children: ReactNode }) {
  const host = useMemo(() => document.createElement('div'), [])
  const route = useRoute()
  const nav = mod.navItems?.length ? (
    <FrameSidebarNav
      items={mod.navItems.map((n) => ({ id: n.id, label: n.label, icon: Circle, badge: typeof n.badge === 'number' ? n.badge : undefined }))}
      active={route.module === mod.id && route.tab ? route.tab : mod.navItems[0].id}
      onSelect={(id) => writeHash(mod.id, id)}
    />
  ) : undefined
  return (
    <>
      {active && (
        <FrameLayout nav={nav} hideSidebar={!nav}>
          <HostMount host={host} />
        </FrameLayout>
      )}
      {createPortal(children, host)}
    </>
  )
}

function HostMount({ host }: { host: HTMLElement }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.appendChild(host)
    return () => {
      if (host.parentNode === el) el.removeChild(host)
    }
  }, [host])
  return <div ref={ref} />
}

// Lazy page components per declaration: a component that suspends on first mount loses its hooks,
// so the lazy wrapper must outlive it or every retry would start a new download that suspends again.
const lazyPages = new WeakMap<WorkbenchModuleUI, ComponentType<WorkbenchPageProps>>()
function pageOf(mod: WorkbenchModuleUI): ComponentType<WorkbenchPageProps> | undefined {
  if (!mod.lazyPage) return mod.Page as ComponentType<WorkbenchPageProps> | undefined
  let p = lazyPages.get(mod)
  if (!p) {
    p = lazy(mod.lazyPage as any) as unknown as ComponentType<WorkbenchPageProps>
    lazyPages.set(mod, p)
  }
  return p
}

/** A declared module's page: lazy chunk or component, with its context and route props. */
// Memoized with stable callbacks: pages derive palette commands from them, and a fresh callback on
// every shell render would re-register the commands, re-render the shell, and loop.
const ModulePage = memo(function ModulePage({ mod, active, ctx }: { mod: WorkbenchModuleUI; active: boolean; ctx: any }) {
  const route = useRoute()
  const Page = pageOf(mod)
  const inRoute = route.module === mod.id
  const tab = inRoute ? route.tab : ''
  const tabRef = useRef(tab)
  tabRef.current = tab
  const onSelectTab = useCallback((t: string) => writeHash(mod.id, t), [mod.id])
  const onClearRef = useCallback(() => writeHash(mod.id, tabRef.current), [mod.id])
  if (!Page) return null
  const page = (
    <Page ctx={ctx} active={active} activeTab={tab} activeRef={inRoute ? route.ref : undefined} onSelectTab={onSelectTab} onClearRef={onClearRef} />
  )
  // fullBleed pages lay themselves out (ShellLayout); plain pages get the frame's layout.
  return mod.fullBleed ? page : <KeptAlivePage mod={mod} active={active}>{page}</KeptAlivePage>
})

/** Keeps the broker in step with feature switches and topology changes pushed over the live stream. */
function BrokerBridge({ broker, moduleFeature }: { broker: WorkbenchBrokerRuntime; moduleFeature?: Record<string, string> }) {
  const { enabled } = useFeatures()
  useEffect(() => {
    broker.setModuleEnabledCheck((id) => enabled(moduleFeature?.[id] || id))
  }, [broker, enabled, moduleFeature])
  useEffect(() => {
    void broker.refreshTopology()
  }, [broker, enabled])
  useLiveEvent((m) => {
    if (m.type === 'summary.invalidate' || m.type === 'plugins.changed' || m.type === 'connectors.changed' || m.type === 'reset') {
      void broker.refreshTopology()
    }
  })
  return null
}

/** Re-fetches module manifests when a connector's state changes (pushed over the live stream). */
function ManifestSync({ onChange }: { onChange: () => void }) {
  useLiveEvent((m) => {
    if (m.type === 'connector.status' || m.type === 'connector.service' || m.type === 'reset') onChange()
  })
  return null
}

/** Forwards the live stream to the modules' ctx.events (flat SDK events). */
function ModuleEventsBridge() {
  useLiveEvent((m) => publishModuleEvent(m))
  return null
}

/** Runs the declared modules' setup(ctx) while they are enabled (activation events honored). */
function ModuleActivation({ modules, ctxFor, module }: { modules: WorkbenchModuleUI[]; ctxFor: (id: string) => any; module: string }) {
  const { enabled, loaded } = useFeatures()
  const cleanups = useRef(new Map<string, () => void>())
  useEffect(() => {
    const broker = getSlotHostBroker()
    if (!broker) return
    for (const mod of modules) {
      if (mod.manifest) broker.registerManifest(mod.manifest)
    }
  }, [modules])
  useEffect(() => {
    if (!loaded) return
    for (const mod of modules) {
      const on = enabled(mod.id)
      const active = cleanups.current.has(mod.id)
      if (!on && active) {
        cleanups.current.get(mod.id)?.()
        cleanups.current.delete(mod.id)
        continue
      }
      if (on && !active && mod.setup) {
        const events = mod.activationEvents || ['onStartup']
        if (events.includes('onStartup') || events.includes(`onPage:${module}`) || module === HOME) {
          const cleanup = mod.setup(ctxFor(mod.id))
          cleanups.current.set(mod.id, typeof cleanup === 'function' ? cleanup : () => {})
        }
      }
    }
  }, [modules, ctxFor, enabled, loaded, module])
  useEffect(() => {
    const map = cleanups.current
    return () => {
      map.forEach((fn) => fn())
      map.clear()
    }
  }, [])
  // Static palette commands of the declared modules.
  useEffect(() => {
    const groups: string[] = []
    for (const mod of modules) {
      if (!mod.commands?.length) continue
      const meta = shellModuleById(mod.id)
      const group = `${mod.id}:static`
      groups.push(group)
      setCommands(
        group,
        mod.commands.map((c) => ({
          id: `${mod.id}.${c.id}`,
          category: meta?.label || mod.title,
          title: c.title,
          sub: c.sub,
          icon: meta?.icon,
          module: mod.id,
          run: () => c.run(ctxFor(mod.id)),
        })),
      )
    }
    return () => groups.forEach((g) => setCommands(g, []))
  }, [modules, ctxFor])
  return null
}

function ShellBody({
  module,
  setModule,
  options,
  connectors,
  visited,
  cmdPresenceMounted,
  cmdOpen,
  setCmdOpen,
  ctxFor,
}: {
  module: string
  setModule: (m: string) => void
  options: WorkbenchShellOptions
  connectors: ManifestItem[]
  visited: Record<string, boolean>
  cmdPresenceMounted: boolean
  cmdOpen: boolean
  setCmdOpen: (open: boolean) => void
  ctxFor: (id: string) => any
}) {
  const { enabled } = useFeatures()
  const shouldMount = useLazyVisitMount(module)
  const { openConnectors, setTheme, theme } = useChrome()
  const switcherModules = useSwitcherModules()
  const { commands: commandMap, searches: searchMap } = useCommandRegistry()
  const distributionCommands = (options.useCommands || noCommands)()

  const meta = shellModuleById(module)
  const isDisabledBuiltin = Boolean(meta && !meta.locked && module !== HOME && !modulePageEnabled(module, enabled))

  const moduleLabels = useMemo<Record<string, string>>(() => {
    const map: Record<string, string> = { [HOME]: homeSwitcherMeta().label, ...options.moduleLabels }
    for (const m of switcherModules) map[m.id] = m.label
    return map
  }, [switcherModules, options.moduleLabels])

  const menuCommands = useMemo<ShellCommand[]>(() => {
    const connectorTitleById = new Map(connectors.map((c) => [c.id, c.title]))
    const railItems = [homeSwitcherMeta(), ...switcherModules]
    const items: ShellCommand[] = railItems.map((m) => {
      const extra = moduleKeywords(m.id)
      const cTitle = connectorTitleById.get(m.id)
      const keywords = [m.id, ...(m.group ? [m.group] : []), ...(cTitle && cTitle !== m.label ? [cTitle] : []), ...extra]
      return {
        id: `menu:${m.id}`,
        category: '菜单栏',
        title: m.label,
        sub: m.sub,
        keywords,
        badge: module === m.id ? '当前' : m.group || '',
        icon: m.icon,
        module: m.id,
        run: () => setModule(m.id),
      }
    })
    items.push({
      id: 'menu:connectors',
      category: '菜单栏',
      title: '扩展中心',
      sub: '外部工具与前端插件',
      keywords: ['connectors', 'extensions', 'plugins', 'kuozhan', 'chajian', '扩展', '插件', '外部工具'],
      badge: '扩展',
      icon: Puzzle,
      module,
      run: () => openConnectors(),
    })
    return items
  }, [connectors, module, openConnectors, setModule, switcherModules])

  const themeCommands = useMemo<ShellCommand[]>(
    () => [
      { id: 'theme-system', category: '外观主题', title: '外观：跟随系统', sub: theme === 'system' ? '当前' : '自动切换浅色/深色', icon: Monitor, module, run: () => setTheme('system') },
      { id: 'theme-light', category: '外观主题', title: '外观：浅色模式', sub: theme === 'light' ? '当前' : '清透冷白', icon: Sun, module, run: () => setTheme('light') },
      { id: 'theme-dark', category: '外观主题', title: '外观：深色模式', sub: theme === 'dark' ? '当前' : '深石墨灰', icon: Moon, module, run: () => setTheme('dark') },
    ],
    [theme, setTheme, module],
  )

  const commands = useMemo(() => {
    const list: ShellCommand[] = [...menuCommands]
    for (const [mid, items] of Object.entries(commandMap)) {
      if (!items) continue
      if (shellModuleById(mid) && !modulePageEnabled(mid, enabled)) continue
      list.push(...items)
    }
    return [...list, ...distributionCommands.map((c) => ({ ...c, module: c.module || module })), ...themeCommands]
  }, [menuCommands, commandMap, distributionCommands, themeCommands, enabled, module])

  const searches = useMemo(() => {
    const list: ShellCommandSearch[] = []
    const covered = new Set<string>()
    for (const [mid, fn] of Object.entries(searchMap)) {
      if (!fn) continue
      if (shellModuleById(mid) && !enabled(mid)) continue
      covered.add(mid)
      list.push(fn)
    }
    for (const [mid, fn] of Object.entries(options.searches || {})) {
      if (!fn || covered.has(mid)) continue
      if (shellModuleById(mid) && !enabled(mid)) continue
      list.push(fn)
    }
    return list
  }, [searchMap, enabled, options.searches])

  const pages = options.modules.filter((m) => m.Page || m.lazyPage)
  const connectorPages = options.connectorPages || {}

  return (
    <>
      <NotificationCenter />
      <AppShell>
        <HomeModule active={module === HOME} />
        {isDisabledBuiltin && <ModuleDisabled moduleId={module} />}
        {pages
          .filter((m) => modulePageEnabled(m.id, enabled) && shouldMount(m.id))
          .map((m) => (
            <Suspense key={m.id} fallback={module === m.id ? <ModuleLoading /> : null}>
              <ModulePage mod={m} active={module === m.id} ctx={ctxFor(m.id)} />
              <ModuleMountedSignal id={m.id} />
            </Suspense>
          ))}
        {connectors
          .filter((c) => c.enabled && visited[c.id] && connectorPages[c.id] && !pages.some((p) => p.id === c.id))
          .map((c) => {
            const Comp = connectorPages[c.id]
            return (
              <Suspense key={c.id} fallback={null}>
                <Comp active={module === c.id} />
              </Suspense>
            )
          })}
        <PluginPages module={module} />
      </AppShell>
      {cmdPresenceMounted && (
        <Suspense fallback={null}>
          <CommandPalette
            open={cmdOpen}
            module={module}
            commands={commands}
            searches={searches}
            moduleLabels={moduleLabels}
            onClose={() => setCmdOpen(false)}
            onRun={(it) => {
              if (it.module !== module) setModule(it.module)
              it.run()
            }}
          />
        </Suspense>
      )}
    </>
  )
}

const noCommands = (): ShellCommand[] => []

/** The shell: host UI around the panel. */
export function WorkbenchShell(props: { options: WorkbenchShellOptions; brand: BrandPayload }) {
  return (
    <HostUIProvider>
      <ShellRoot {...props} />
    </HostUIProvider>
  )
}

function ShellRoot({ options, brand: initialBrand }: { options: WorkbenchShellOptions; brand: BrandPayload }) {
  const [module, setModuleState] = useState<string>(initialModule)
  const setModule = useCallback((target: string) => {
    const m = canonicalModule(target)
    setModuleState(m)
    try {
      localStorage.setItem(hostKey('_module'), m)
    } catch {
      // ignore
    }
  }, [])

  const { theme, resolvedTheme, setTheme, cycleTheme } = useThemeController(hostKey('_theme'))

  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(hostKey('_sidebar_collapsed')) === '1'
    } catch {
      return false
    }
  })
  // Narrow windows: the panel becomes a floating overlay with its own open state, so the saved
  // wide-window preference is left alone.
  const compactLayout = useMediaQuery(COMPACT_QUERY)
  const mobileLayout = useMediaQuery(MOBILE_QUERY)
  const [compactPanelOpen, setCompactPanelOpen] = useState(false)
  useEffect(() => {
    setCompactPanelOpen(false)
  }, [compactLayout, module])
  useEffect(() => {
    if (!compactLayout) return
    const close = () => setCompactPanelOpen(false)
    const ev = locationEvent()
    window.addEventListener(ev, close)
    window.addEventListener('hashchange', close)
    return () => {
      window.removeEventListener(ev, close)
      window.removeEventListener('hashchange', close)
    }
  }, [compactLayout])
  const effectiveCollapsed = compactLayout ? !compactPanelOpen : sidebarCollapsed

  const closeSidebar = useCallback(() => {
    if (compactLayout) setCompactPanelOpen(false)
  }, [compactLayout])

  const toggleSidebar = useCallback(() => {
    if (compactLayout) {
      setCompactPanelOpen((o) => !o)
      return
    }
    setSidebarCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem(hostKey('_sidebar_collapsed'), next ? '1' : '0')
      } catch {
        // ignore
      }
      return next
    })
  }, [compactLayout])

  // Auth & settings
  const [authStatus, setAuthStatus] = useState<any | null>(null)
  const [authChecked, setAuthChecked] = useState(false)
  // "#settings/<tab>[/<focus>]" opens the settings center over the current module; while it is open
  // the address follows its tab, and closing it restores the address it was opened from.
  const [settingsOpen, setSettingsOpen] = useState(() => !!readSettingsRoute())
  const [settingsTab, setSettingsTab] = useState<string>(() => readSettingsRoute()?.tab || 'general')
  const [settingsFocus, setSettingsFocus] = useState<string>(() => readSettingsRoute()?.focus || '')
  const [settingsLoaded, setSettingsLoaded] = useState(false)
  useEffect(() => {
    if (settingsOpen) setSettingsLoaded(true)
  }, [settingsOpen])
  const settingsReturn = useRef<string | null>(null)
  const openSettings = useCallback((tab: string, focus = '') => {
    if (!readSettingsRoute()) settingsReturn.current = window.location.hash
    setSettingsTab(tab || 'general')
    setSettingsFocus(focus)
    setSettingsOpen(true)
  }, [])
  useEffect(() => {
    const onHash = () => {
      const r = readSettingsRoute()
      if (r) openSettings(r.tab, r.focus)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [openSettings])
  const onSettingsTab = useCallback((tab: string) => {
    const next = settingsHref(tab)
    if (window.location.hash === next) return
    if (!readSettingsRoute()) settingsReturn.current = window.location.hash
    window.history.replaceState(null, '', next)
  }, [])
  const [connectorsOpen, setConnectorsOpen] = useState<{ focus?: string } | null>(null)

  // Module manifests: which connector modules exist and are enabled (polled for health dots).
  const [connectors, setConnectors] = useState<ManifestItem[]>([])
  const [manifestsLoaded, setManifestsLoaded] = useState(false)
  const refreshModules = useCallback(async () => {
    try {
      const res = await shellApi<{ manifests?: ManifestItem[] }>('/api/modules')
      setConnectors((res.manifests || []).filter((m) => m.kind === 'connector'))
      setManifestsLoaded(true)
    } catch {
      // keep the previous list (e.g. session expired; the lock screen takes over)
    }
  }, [])
  // Connector modules mount on first visit and then stay mounted, like the declared modules.
  const connectorPages = options.connectorPages
  const [visited, setVisited] = useState<Record<string, boolean>>({})
  useEffect(() => {
    if (connectorPages?.[module]) setVisited((v) => (v[module] ? v : { ...v, [module]: true }))
  }, [module, connectorPages])

  const refreshAuth = useCallback(async () => {
    try {
      const st = normalizeAuth(await shellApi<any>('/api/auth/status'))
      setAuthStatus(st)
      return st
    } catch {
      return null
    } finally {
      setAuthChecked(true)
    }
  }, [])

  useEffect(() => {
    refreshAuth()
  }, [refreshAuth])

  // Any request that finds the session gone (the API client fires authLostEvent) re-checks auth
  // once, so the lock screen replaces a burst of 401 error toasts.
  useEffect(() => {
    let last = 0
    const onLost = () => {
      const now = Date.now()
      if (now - last < 3000) return
      last = now
      refreshAuth()
    }
    const ev = authLostEvent()
    window.addEventListener(ev, onLost)
    return () => window.removeEventListener(ev, onLost)
  }, [refreshAuth])

  const locked = Boolean(authStatus && !authStatus.authenticated && (authStatus.auth_required ?? true))
  const unlocked = authChecked && !locked
  useEffect(() => {
    if (!unlocked) return
    // Connector changes arrive over the live stream (ManifestSync); this is only a fallback.
    return startPolling(refreshModules, 120000)
  }, [unlocked, refreshModules])

  // A connector module that is not enabled, a plugin page that is not installed / enabled, or an
  // unknown module falls back to home — only once both lists have loaded, so a first load of
  // "#<plugin-id>/…" is not bounced before GET /api/plugins answers. Builtin modules stay on their
  // route even when disabled so the ModuleDisabled placeholder is shown.
  const pluginsState = usePlugins()
  useEffect(() => {
    if (module === HOME || shellModuleById(module)) return
    if (!manifestsLoaded) return
    if (connectors.some((c) => c.id === module && c.enabled)) return
    if ((!pluginsState.loaded || !pluginsState.connectorsLoaded) && !connectorPages?.[module]) return
    if (pagePlugins(pluginsState).some((p) => p.id === module)) return
    setModuleState(HOME)
  }, [manifestsLoaded, connectors, module, pluginsState, connectorPages])

  // Follow manual hash edits / links such as "#local/services" or legacy addresses.
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module) setModuleState(h.module)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Links that target shell-level dialogs (settings / connectors).
  useEffect(() => {
    const onOpenPanel = (e: Event) => {
      const req = (e as CustomEvent<OpenPanelRequest>).detail
      if (!req) return
      if (req.kind === 'settings') {
        openSettings(options.normalizeSettingsTab ? options.normalizeSettingsTab(req.tab) : req.tab || 'general', req.ref || '')
      } else if (req.kind === 'connectors') {
        if (options.ConnectorsCenter) setConnectorsOpen({ focus: req.ref })
        else openSettings('extensions')
      }
    }
    const ev = openPanelEvent()
    window.addEventListener(ev, onOpenPanel)
    return () => window.removeEventListener(ev, onOpenPanel)
  }, [options.ConnectorsCenter, options.normalizeSettingsTab, openSettings])

  const onAuthStatus = options.onAuthStatus
  useEffect(() => {
    if (authStatus) onAuthStatus?.(authStatus)
  }, [authStatus, onAuthStatus])

  const { notify, confirm: setConfirmState } = useHostNotify()

  // ⌘K palette
  const [cmdOpen, setCmdOpen] = useState(false)
  const cmdPresence = usePresence(cmdOpen, 140)
  const openPanelSettings = useCallback((tab?: string) => openSettings(tab || 'general'), [openSettings])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        // In a web terminal Ctrl+K belongs to the shell (kill to end of line); ⌘K on macOS does not clash.
        if (!e.metaKey && (e.target as Element | null)?.closest?.('.xterm')) return
        e.preventDefault()
        setCmdOpen((v) => !v)
      }
    }
    const onOpenPalette = () => setCmdOpen(true)
    const ev = openPaletteEvent()
    window.addEventListener('keydown', onKey)
    window.addEventListener(ev, onOpenPalette)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener(ev, onOpenPalette)
    }
  }, [])

  const openConnectors = useCallback(
    (id?: string) => {
      if (options.ConnectorsCenter) setConnectorsOpen({ focus: id })
      else openPanelSettings('extensions')
    },
    [options.ConnectorsCenter, openPanelSettings],
  )

  const chrome = useMemo<ShellChromeApi & Record<string, any>>(
    () => ({
      module,
      setModule,
      notify,
      confirm: setConfirmState,
      ui: hostUI,
      openPalette: () => setCmdOpen(true),
      openPanelSettings,
      authStatus,
      refreshAuth: () => {
        refreshAuth()
      },
      sidebarCollapsed: effectiveCollapsed,
      toggleSidebar,
      closeSidebar,
      compactLayout,
      mobileLayout,
      theme,
      resolvedTheme,
      setTheme,
      cycleTheme,
      registerCommands: setCommands,
      registerSearch: setCommandSearch,
      connectors,
      refreshModules: () => {
        refreshModules()
      },
      openConnectors,
      // The distribution's terminal dock (an overlay) listens for this request.
      openTerminal: (host, opts) => window.dispatchEvent(new CustomEvent<OpenTerminalRequest>(openTerminalEvent(), { detail: { host, opts } })),
    }),
    [module, setModule, notify, setConfirmState, authStatus, refreshAuth, effectiveCollapsed, toggleSidebar, closeSidebar, compactLayout, mobileLayout, theme, resolvedTheme, setTheme, cycleTheme, connectors, refreshModules, openConnectors, openPanelSettings],
  )

  // Brand: the given one, else /api/brand merged with the auth status app name.
  const brand = useMemo<BrandPayload>(() => ({ ...initialBrand, app_name: initialBrand.app_name || authStatus?.app_name || 'Workbench' }), [initialBrand, authStatus?.app_name])

  // Broker, plugin runtime and module contexts.
  const brokerRef = useRef<WorkbenchBrokerRuntime | null>(null)
  if (!brokerRef.current) brokerRef.current = options.broker || new WorkbenchBrokerRuntime()
  const broker = brokerRef.current
  configureShellPluginHost(broker, options.pluginBrokerPort || ((b) => b as unknown as PluginBrokerPort))
  setSlotHostBroker(broker)
  const ctxCache = useRef(new Map<string, any>())
  const ctxKey = `${resolvedTheme}|${brand.app_name}`
  const ctxFor = useCallback(
    (id: string) => {
      const k = `${id}|${ctxKey}`
      let c = ctxCache.current.get(k)
      if (!c) {
        const meta = shellModuleById(id)
        const mod = options.modules.find((m) => m.id === id)
        c = createModuleContext(id, { broker, brand, theme: resolvedTheme, title: meta?.label || mod?.title || id, icon: meta?.icon })
        ctxCache.current.set(k, c)
      }
      return c
    },
    [broker, brand, resolvedTheme, ctxKey, options.modules],
  )
  // Home blocks and settings panes resolve module contexts while this renders.
  setModuleContextResolver(ctxFor)
  // Slot contributions and capability providers run with their module's context.
  useEffect(() => {
    broker.setContextResolver(ctxFor)
  }, [broker, ctxFor])

  // Plugins / external connectors when the host serves them.
  const [extensions, setExtensions] = useState<boolean>(options.extensions ?? false)
  useEffect(() => {
    if (options.extensions !== undefined) return
    void shellApi<{ extensions?: boolean }>('/api/host')
      .then((h) => setExtensions(Boolean(h.extensions)))
      .catch(() => {})
  }, [options.extensions])

  const settingsEnv = useMemo<KernelSettingsEnv>(
    () => ({
      brand,
      modules: options.modules,
      broker,
      extraTabs: options.settingsTabs || [],
      extensions,
      events: moduleEventsClient,
      makeContext: ctxFor,
      config: options.settings || {},
      hasConnectorsCenter: !!options.ConnectorsCenter,
    }),
    [brand, options.modules, broker, options.settingsTabs, extensions, ctxFor, options.settings, options.ConnectorsCenter],
  )

  const handleLogin = async (password: string) => {
    await shellApi('/api/auth/login', { method: 'POST', body: JSON.stringify({ password }) })
    const wasSetup = Boolean(authStatus?.setup_required)
    await refreshAuth()
    // First login on a fresh server: go straight to setting the panel password.
    if (wasSetup) openLink({ module: 'settings', tab: 'general', ref: 'panel-password' })
  }

  if (!authChecked) {
    return (
      <div data-tauri-drag-region className="flex h-[100dvh] w-full items-center justify-center bg-canvas text-muted">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  }

  if (locked) {
    return <LockScreen appName={authStatus?.app_name || brand.app_name} setup={Boolean(authStatus?.setup_required)} setupHint={options.setupHint} onLogin={handleLogin} />
  }

  const Settings = options.SettingsCenter
  const Connectors = options.ConnectorsCenter
  const settingsProps: SettingsCenterProps = {
    open: settingsOpen,
    initialTab: settingsTab,
    focusAction: settingsFocus,
    onFocusHandled: () => setSettingsFocus(''),
    authStatus,
    onClose: () => {
      setSettingsOpen(false)
      setSettingsTab('general')
      setSettingsFocus('')
      if (readSettingsRoute()) {
        const back = settingsReturn.current ?? (module === HOME ? '' : `#${module}`)
        window.history.replaceState(null, '', back || window.location.pathname + window.location.search)
      }
      settingsReturn.current = null
    },
    onUpdated: refreshAuth,
    onNotify: notify,
    onTabChange: onSettingsTab,
  }

  let content: ReactNode = (
    <>
      <ManifestSync onChange={refreshModules} />
      <ModuleEventsBridge />
      <ModuleActivation modules={options.modules} ctxFor={ctxFor} module={module} />
      {extensions && <PluginRuntimeBridge />}
      <BrokerBridge broker={broker} moduleFeature={options.moduleFeature} />
      <ErrorToasts />
      <SyncAlerts />
      {(options.overlays || []).map((O, i) => (
        <O key={i} />
      ))}
      <ShellBody
        module={module}
        setModule={setModule}
        options={options}
        connectors={connectors}
        visited={visited}
        cmdPresenceMounted={cmdPresence.mounted}
        cmdOpen={cmdOpen}
        setCmdOpen={setCmdOpen}
        ctxFor={ctxFor}
      />
      <RightDockHost />

      {/* Mounted from the first open on (lazy chunk), then kept so its close animation still plays. */}
      {Settings && (settingsOpen || settingsLoaded) && (
        <Suspense fallback={null}>
          <Settings
            {...settingsProps}
            env={settingsEnv}
          />
        </Suspense>
      )}

      {connectorsOpen && Connectors && (
        <Suspense fallback={null}>
          <Connectors focus={connectorsOpen.focus} onClose={() => setConnectorsOpen(null)} onChanged={refreshModules} onNotify={notify} />
        </Suspense>
      )}

      <CornerDock>
        {(options.cornerDock || DEFAULT_CORNER_DOCK).map((C, i) => (
          <C key={i} />
        ))}
      </CornerDock>
      {(options.floating || DEFAULT_FLOATING).map((F, i) => (
        <F key={i} />
      ))}
      {/* Module modals / drawers (ctx.ui.openModal) render inside the shell's providers. */}
      <HostModalOutlet />
    </>
  )
  for (const P of [...(options.providers || [])].reverse()) content = <P>{content}</P>

  return (
    <ShellChromeProvider value={chrome}>
      <AudioPlayerProvider activeModule={module} articleModule={options.media?.articleModule}>
        <VideoPlayerProvider commandModule={options.media?.commandModule}>
          <LiveProvider onAuthLost={refreshAuth}>
            <FeaturesProvider>{content}</FeaturesProvider>
          </LiveProvider>
        </VideoPlayerProvider>
      </AudioPlayerProvider>
    </ShellChromeProvider>
  )
}
