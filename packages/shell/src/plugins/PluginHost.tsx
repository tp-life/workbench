import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronRight, CloudDownload, Loader2, PanelRightClose, PanelRightOpen, Plug, Puzzle } from 'lucide-react'
import { api, hostKey } from './host'
import { useShell, useRegisterCommands, type CommandItem } from './host'
import { setKnownPluginPages, readHash, writeHash, pageLayout, type PluginNavItem, type PluginPageLayoutProps } from './host'
import { ModuleSidebarLayout, SidebarNav } from '../ModuleSidebarLayout'
import { useLiveEvent } from './host'
import { EmptyState } from '@workbench/ui'
import { PluginError, PluginMount } from './PluginMount'
import { dispatchLive, ensurePluginActivated, openConnectorsEvent, restartPlugin, startPluginRuntime } from './runtime'
import { pluginIcon } from './icons'
import { extKey, getPluginsState, isConnector, pagePlugins, refreshConnectors, refreshPlugins, SAFE_MODE, usePlugins } from './store'
import { ConnectorPagePlaceholder, connectorReady } from './ConnectorPlaceholder'
import { ConnectorDirectOpen, ConnectorFrame } from './ConnectorFrame'
import type { DynamicConnectorInfo, PluginInfo } from './types'

// ---------------------------------------------------------------- bridge

/**
 * Loads the plugin list, starts the runtime and feeds it live events: list changes (install, sync,
 * dev reload), KV changes for storage.onChange, allowed host events, popup notifications; also
 * registers plugin ⌘K commands and keeps the hash parser in step with the known plugin pages.
 */
export function PluginRuntimeBridge() {
  const { notify, module, openConnectors, openPanelSettings } = useShell()
  const state = usePlugins()
  useEffect(() => {
    void Promise.all([refreshPlugins(), refreshConnectors()]).then(startPluginRuntime)
  }, [])
  // ctx.connector.openSettings() asks the shell to open the extension center on that connector.
  useEffect(() => {
    const on = (e: Event) => openConnectors((e as CustomEvent<string>).detail)
    window.addEventListener(openConnectorsEvent(), on)
    return () => window.removeEventListener(openConnectorsEvent(), on)
  }, [openConnectors])
  useEffect(() => {
    if (state.loaded) setKnownPluginPages(pagePlugins(state).map((p) => p.id))
  }, [state])
  useLiveEvent((m: any) => {
    if (m.type === 'connectors.changed') {
      void refreshConnectors()
      return
    }
    if (m.type === 'connector.status' && getPluginsState().connectors.some((c) => c.id === m.connector?.id)) {
      void refreshConnectors()
      return
    }
    if (m.type === 'plugins.changed' || m.type === 'reset') {
      void refreshPlugins()
      if (m.type === 'reset') void refreshConnectors()
      if (m.type === 'plugins.changed' && m.plugin?.source === 'sync') dispatchLive({ ...m, type: 'plugins.kv_changed' })
      return
    }
    if (m.type === 'plugin.notify') {
      // Errors are already toasted by <ErrorToasts>; everything else pops up here once.
      if (m.seq && m.activity && m.activity.severity !== 'error') notify(m.activity.title, { link: m.activity.link, actionLabel: '打开插件' })
      return
    }
    dispatchLive(m)
  })

  const commands = useMemo<CommandItem[]>(() => {
    const out: CommandItem[] = [
      { id: 'plugins:manage', category: '插件', title: '管理前端插件（扩展中心）', sub: '安装、启用、权限与设置', icon: Puzzle, module, run: () => openConnectors('plugins') },
      { id: 'connectors:add', category: '扩展', title: '添加外部连接器', sub: '接入自带界面的外部程序', icon: Plug, module, run: () => openConnectors('connector:new') },
      { id: 'plugins:bus', category: '扩展', title: '模块能力与插槽总线拓扑', sub: '查看跨模块开放能力、插槽注入与 Manifest v2 懒激活状态', icon: Puzzle, module, run: () => openConnectors('bus') },
      { id: 'settings:module-data', category: '设置', title: '结构化模块数据底座（Tier 2）', sub: '查看字段级 HLC 多端同步集合配额与记录浏览器', icon: Puzzle, module, run: () => openPanelSettings('data-collections') },
    ]
    if (state.plugins.some((p) => p.enabled && p.manifest.contributes?.right_dock)) {
      out.push(
        { id: 'plugins:dock-show', category: '插件', title: '显示右侧插件面板', icon: PanelRightOpen, module, run: () => setRightDockMode('open') },
        { id: 'plugins:dock-hide', category: '插件', title: '隐藏右侧插件面板', icon: PanelRightClose, module, run: () => setRightDockMode('hidden') },
      )
    }
    for (const p of state.plugins) {
      const rt = state.runtime[p.id]
      if (!p.enabled) continue
      const Icon = pluginIcon(p)
      for (const c of rt?.commands || []) {
        out.push({
          id: `${extKey(p)}:${c.id}`,
          category: p.name,
          title: c.title,
          sub: c.sub,
          icon: Icon,
          module,
          run: () => {
            try {
              c.run()
            } catch (e: any) {
              notify(`插件「${p.name}」命令出错：${e.message}`, true)
            }
          },
        })
      }
    }
    return out
  }, [state.plugins, state.runtime, module, notify, openConnectors])
  useRegisterCommands('plugins', commands)
  return null
}

// ---------------------------------------------------------------- pages

/** Renders every enabled plugin page that was visited (kept alive like connector modules). */
export function PluginPages({ module }: { module: string }) {
  const state = usePlugins()
  const [visited, setVisited] = useState<Record<string, boolean>>({})
  const pages = pagePlugins(state)
  useEffect(() => {
    if (pages.some((p) => p.id === module)) setVisited((v) => (v[module] ? v : { ...v, [module]: true }))
  }, [module, pages])
  return (
    <>
      {pages
        .filter((p) => visited[p.id])
        .map((p) => (
          <PluginPage key={p.id} plugin={p} active={module === p.id} />
        ))}
    </>
  )
}

function PluginPage({ plugin: p, active }: { plugin: PluginInfo; active: boolean }) {
  const { runtime } = usePlugins()
  const { openConnectors } = useShell()
  const rt = runtime[p.id]
  const conn = isConnector(p) ? p.connector : undefined
  const [busy, setBusy] = useState(false)
  // The initial tab comes from the URL ("#pomodoro-player/focus"); later navigation is the plugin's.
  const initial = useRef(readHash())
  const data = useMemo(() => ({ tab: initial.current.module === p.id ? initial.current.tab : undefined }), [p.id])
  // The page is mounted once into a persistent element (keep-alive) that moves between the shell's
  // main slot (active) and a hidden parking element, so switching modules never remounts the plugin.
  const framed = !!conn && conn.ui_mode === 'iframe'
  const keeper =
    SAFE_MODE || (conn && !connectorReady(conn)) ? null : framed ? (
      conn.iframe_embeddable ? <FrameKeeper id={p.id} c={conn} /> : null
    ) : rt?.page ? (
      <PageKeeper plugin={p} mount={rt.page} data={data} />
    ) : null
  const nav = rt?.pageNav
  // URL ↔ sub-view (setPageNav). A later "#<id>/<tab>" (back/forward, a notification or ⌘K link)
  // selects that view through the plugin's own onSelect; the plugin's selection is mirrored back
  // into the URL with replaceState so a reload restores it.
  useEffect(() => {
    if (active) void ensurePluginActivated(p.id, `onPage:${p.id}`)
  }, [active, p.id])
  const urlTab = useHashTab(p.id, active)
  const navRef = useRef(nav)
  navRef.current = nav
  useEffect(() => {
    const n = navRef.current
    if (!active || !n || !urlTab || urlTab === n.active || !n.items.some((it) => it.id === urlTab)) return
    try {
      n.onSelect(urlTab)
    } catch (e) {
      console.error(`[plugin ${p.id}] setPageNav onSelect`, e)
    }
  }, [active, urlTab, p.id, !!nav])
  // A shell that switches modules without touching the URL (sidebar, ⌘K, a widget's link handled
  // in-app) leaves the previous module's hash behind: claim it, so a reload or a copied link lands
  // back on this page instead of the module it came from.
  useEffect(() => {
    if (active && readHash().module !== p.id) writeHash(p.id, navRef.current?.active || '')
  }, [active, p.id])
  useEffect(() => {
    if (active && nav?.active && readHash().module === p.id && readHash().tab !== nav.active) writeHash(p.id, nav.active)
  }, [active, nav?.active, p.id])
  if (!active) return keeper

  const navItems: PluginNavItem[] = (nav?.items || []).map((it) => ({ id: it.id, label: it.label, icon: pluginIcon(p, it.icon || 'puzzle'), badge: it.badge, section: it.section }))
  let body: React.ReactNode = null
  if (SAFE_MODE) body = <EmptyState icon={Puzzle} title="安全模式" description="本次打开没有加载插件和外部连接器。" />
  else if (conn && !connectorReady(conn)) body = <ConnectorPagePlaceholder c={conn} />
  else if (conn && framed) body = conn.iframe_embeddable ? null : <ConnectorDirectOpen c={conn} />
  else if (p.install_state === 'pending_download')
    body = (
      <EmptyState
        icon={CloudDownload}
        title="本机还没有这个插件的安装包"
        description="它是从其他设备同步来的。"
        action={
          <button
            type="button"
            className="ui-btn ui-btn-primary"
            disabled={busy}
            onClick={async () => {
              setBusy(true)
              try {
                await api(`/api/plugins/${encodeURIComponent(p.id)}/download`, { method: 'POST' })
                await refreshPlugins()
              } finally {
                setBusy(false)
              }
            }}
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            下载到本机
          </button>
        }
      />
    )
  else if (p.install_state !== 'ready')
    body = (
      <EmptyState
        icon={Puzzle}
        title="插件暂时无法加载"
        description={p.install_state === 'missing_dev_dir' ? `开发目录 ${p.dev_path || ''} 不存在` : '本机缺少安装包'}
        action={
          <button type="button" className="ui-btn" onClick={() => openConnectors(extKey(p))}>
            打开扩展中心
          </button>
        }
      />
    )
  else if (rt?.status === 'error') body = <PluginError plugin={p} message={rt.error || '未知错误'} onRetry={() => void restartPlugin(p.id)} />
  else if (!rt?.page)
    body =
      rt?.status === 'active' ? (
        <EmptyState icon={conn ? Plug : Puzzle} title={conn ? '这个连接器没有注册页面' : '这个插件没有注册页面'} />
      ) : (
        <div className="flex h-40 items-center justify-center text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      )
  if (body) body = <div className="mx-auto w-full max-w-7xl px-6 pb-14 pt-8 lg:px-10">{body}</div>
  else body = <PageSlot id={p.id} />
  const hasNav = !!(nav && navItems.length > 0)
  const metaButton = (
    <button
      type="button"
      onClick={() => openConnectors(extKey(p))}
      className={
        hasNav
          ? 'flex w-full items-center justify-between gap-2 truncate text-left hover:text-body'
          : 'inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-[12px] text-muted transition-colors hover:bg-surface-strong hover:text-body'
      }
      title="在扩展中心管理"
    >
      <span className="truncate">
        {conn ? '外部连接器' : '插件'} · {p.name} {p.version && <span className="font-mono">v{p.version}</span>}
      </span>
      <ChevronRight className="h-3.5 w-3.5 shrink-0" />
    </button>
  )
  return (
    <>
      {keeper}
      <PageFrame nav={hasNav ? { items: navItems, active: nav.active, onSelect: (id) => nav.onSelect(id) } : undefined} meta={metaButton}>
        {body === null ? null : <div className="h-full overflow-y-auto">{body}</div>}
      </PageFrame>
    </>
  )
}

/** The URL's sub-view for plugin page `id` while it is the active module ('' otherwise). */
function useHashTab(id: string, active: boolean): string {
  const read = () => {
    const h = readHash()
    return h.module === id ? h.tab : ''
  }
  const [tab, setTab] = useState(read)
  useEffect(() => {
    if (!active) return
    setTab(read())
    const on = () => setTab(read())
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, active])
  return tab
}

const hosts = new Map<string, HTMLDivElement>()
function persistentHost(id: string): HTMLDivElement {
  let el = hosts.get(id)
  if (!el) {
    el = document.createElement('div')
    el.className = 'h-full'
    hosts.set(id, el)
  }
  return el
}

function parking(): HTMLElement {
  let el = document.getElementById('plugin-parking')
  if (!el) {
    el = document.createElement('div')
    el.id = 'plugin-parking'
    el.hidden = true
    document.body.appendChild(el)
  }
  return el
}

/**
 * Moves a kept-alive page element. moveBefore() (where supported) keeps iframes and media running
 * across the move; appendChild() would reload an iframe-mode connector on every module switch.
 */
function moveInto(parent: Element, el: Element) {
  const p = parent as Element & { moveBefore?: (node: Node, child: Node | null) => void }
  if (p.moveBefore && el.isConnected && parent.isConnected) {
    try {
      p.moveBefore(el, null)
      return
    } catch {
      /* fall back */
    }
  }
  parent.appendChild(el)
}

/** iframe-mode connector page, kept alive like plugin pages. */
function FrameKeeper({ id, c }: { id: string; c: DynamicConnectorInfo }) {
  const el = persistentHost(id)
  useEffect(() => {
    if (!el.isConnected) parking().appendChild(el)
    return () => el.remove()
  }, [el])
  return createPortal(<ConnectorFrame c={c} />, el)
}

function PageKeeper({ plugin, mount, data }: { plugin: PluginInfo; mount: any; data: any }) {
  const el = persistentHost(plugin.id)
  useEffect(() => {
    if (!el.isConnected) parking().appendChild(el)
    return () => el.remove()
  }, [el])
  return createPortal(<PluginMount plugin={plugin} mount={mount} data={data} fill label={plugin.name} />, el)
}

function PageSlot({ id }: { id: string }) {
  const ref = useRef<HTMLDivElement | null>(null)
  // Layout effect: its cleanup runs before React detaches this slot, so the page is moved out while
  // still connected (a detached iframe would reload).
  useLayoutEffect(() => {
    const el = persistentHost(id)
    if (ref.current) moveInto(ref.current, el)
    return () => {
      moveInto(parking(), el)
    }
  }, [id])
  return <div ref={ref} className="h-full min-h-full" />
}

// ---------------------------------------------------------------- right dock

const DOCK_STRIP = 44
type DockMode = 'hidden' | 'strip' | 'open'

function readDockPref(): { mode: DockMode; active: string; widths: Record<string, number> } {
  try {
    const raw = JSON.parse(localStorage.getItem(hostKey('_right_dock')) || '{}')
    return { mode: raw.mode === 'open' || raw.mode === 'hidden' ? raw.mode : 'strip', active: raw.active || '', widths: raw.widths || {} }
  } catch {
    return { mode: 'strip', active: '', widths: {} }
  }
}

/**
 * Right dock (plan §6.3): three states — hidden, an icon strip, or open with one plugin's panel.
 * Panels stay mounted once opened (a music player keeps playing when collapsed). The occupied width
 * is published as --right-dock-w so the shell, corner dock and toasts make room for it.
 */
export function RightDockHost() {
  const { plugins, runtime } = usePlugins()
  const docks = plugins.filter((p) => p.enabled && p.manifest.contributes?.right_dock && (runtime[p.id]?.dock || runtime[p.id]?.status === 'registered') && (!isConnector(p) || connectorReady(p.connector)))
  const [pref, setPref] = useState(readDockPref)
  useEffect(() => {
    const on = () => setPref(readDockPref())
    window.addEventListener(hostKey(':right-dock'), on)
    return () => window.removeEventListener(hostKey(':right-dock'), on)
  }, [])
  const [opened, setOpened] = useState<Record<string, boolean>>({})
  const save = (next: typeof pref) => {
    setPref(next)
    try {
      localStorage.setItem(hostKey('_right_dock'), JSON.stringify(next))
    } catch {
      // ignore
    }
  }
  const current = docks.find((p) => p.id === pref.active) || docks[0]
  // Below 768px (phone): hide the permanent 44px strip so it doesn't eat viewport width; open docks clamp to 100vw.
  const [narrow, setNarrow] = useState(() => window.matchMedia('(max-width: 1023px)').matches)
  const [phone, setPhone] = useState(() => window.matchMedia('(max-width: 767.98px)').matches)
  useEffect(() => {
    const mq = window.matchMedia('(max-width: 1023px)')
    const mqPhone = window.matchMedia('(max-width: 767.98px)')
    const on = () => setNarrow(mq.matches)
    const onPhone = () => setPhone(mqPhone.matches)
    mq.addEventListener('change', on)
    mqPhone.addEventListener('change', onPhone)
    return () => {
      mq.removeEventListener('change', on)
      mqPhone.removeEventListener('change', onPhone)
    }
  }, [])
  const mode: DockMode = docks.length === 0 ? 'hidden' : phone && pref.mode === 'strip' ? 'hidden' : pref.mode
  const width = current ? Math.min(480, Math.max(260, pref.widths[current.id] || current.manifest.contributes?.right_dock?.default_width || 320)) : 0
  const visual = mode === 'hidden' ? 0 : mode === 'strip' ? DOCK_STRIP : DOCK_STRIP + width
  const occupied = phone ? 0 : narrow && mode === 'open' ? DOCK_STRIP : visual

  useEffect(() => {
    if (mode === 'open' && current) {
      void ensurePluginActivated(current.id, 'onRightDock')
      setOpened((o) => (o[current.id] ? o : { ...o, [current.id]: true }))
    }
  }, [mode, current])
  useEffect(() => {
    document.documentElement.style.setProperty('--right-dock-w', `${occupied}px`)
    return () => document.documentElement.style.setProperty('--right-dock-w', '0px')
  }, [occupied])

  // Drag the left edge to resize (260–480px, remembered per plugin).
  const dragRef = useRef<{ x: number; w: number } | null>(null)
  const onResizeStart = (e: React.PointerEvent) => {
    if (!current) return
    dragRef.current = { x: e.clientX, w: width }
    document.documentElement.setAttribute('data-dock-resizing', '')
    ;(e.target as HTMLElement).setPointerCapture(e.pointerId)
  }
  const onResizeMove = (e: React.PointerEvent) => {
    const d = dragRef.current
    if (!d || !current) return
    const w = Math.min(480, Math.max(260, d.w + (d.x - e.clientX)))
    setPref((p) => ({ ...p, widths: { ...p.widths, [current.id]: w } }))
  }
  const onResizeEnd = () => {
    if (!dragRef.current) return
    dragRef.current = null
    document.documentElement.removeAttribute('data-dock-resizing')
    save(pref)
  }

  if (docks.length === 0) return null
  return (
    <aside
      aria-label="插件侧边面板"
      data-mode={mode}
      className={`right-dock fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px))] right-0 top-[env(safe-area-inset-top)] flex max-w-full justify-end overflow-hidden bg-surface ${mode === 'hidden' ? 'invisible' : 'border-l border-hairline'} ${narrow && mode === 'open' ? 'z-[45] shadow-2xl' : 'z-[30]'}`}
      style={{ width: `min(${visual}px, 100vw)` }}
      inert={mode === 'hidden' || undefined}
    >
      {/* Panels: kept mounted once opened; only the current one is visible. The panel keeps its full
          width and is anchored to the strip, so opening/closing slides it instead of squeezing it. */}
      <div className="relative min-w-0 flex-1 overflow-hidden" inert={mode !== 'open' || undefined} aria-hidden={mode !== 'open' || undefined}>
        <div className={`right-dock-panel absolute inset-y-0 right-0 max-w-full ${mode === 'open' ? 'opacity-100' : 'opacity-0'}`} style={{ width: `min(${width}px, calc(100vw - ${DOCK_STRIP}px))` }}>
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="调整面板宽度"
          onPointerDown={onResizeStart}
          onPointerMove={onResizeMove}
          onPointerUp={onResizeEnd}
          className="absolute inset-y-0 left-0 z-10 w-1.5 cursor-col-resize hover:bg-primary/30"
        />
        {docks
          // persistent panels stay mounted once opened (audio keeps playing); others unmount when hidden
          .filter((p) => opened[p.id] && (p.manifest.contributes?.right_dock?.persistent !== false || (mode === 'open' && p.id === current?.id)))
          .map((p) => (
            <div key={p.id} className="flex h-full flex-col" hidden={p.id !== current?.id}>
              <div className="flex h-12 shrink-0 items-center justify-between border-b border-hairline px-3.5">
                <span className="truncate text-[13px] font-semibold text-ink">{p.manifest.contributes?.right_dock?.title || p.name}</span>
                <button type="button" className="ui-icon-btn h-7 w-7" aria-label="收起面板" onClick={() => save({ ...pref, mode: 'strip' })}>
                  <PanelRightClose className="h-4 w-4" />
                </button>
              </div>
              <div className="min-h-0 flex-1 overflow-y-auto">
                {runtime[p.id]?.dock ? (
                <PluginMount
                  plugin={p}
                  mount={runtime[p.id]!.dock!}
                  data={{ width, collapsed: !(mode === 'open' && p.id === current?.id) }}
                  liveData
                  fill
                  label={p.name}
                />
                ) : (
                  <div className="flex h-32 items-center justify-center text-muted">
                    <Loader2 className="h-4 w-4 animate-spin" />
                  </div>
                )}
              </div>
            </div>
          ))}
        </div>
      </div>
      <div className="flex w-11 shrink-0 flex-col items-center gap-1 border-l border-hairline-soft py-2.5">
        {docks.map((p) => {
          const Icon = pluginIcon(p, p.manifest.contributes?.right_dock?.icon)
          const on = mode === 'open' && current?.id === p.id
          const badge = runtime[p.id]?.dockBadge
          const title = p.manifest.contributes?.right_dock?.title || p.name
          return (
            <button
              key={p.id}
              type="button"
              data-tip={title}
              aria-label={title}
              aria-pressed={on}
              onClick={() => save({ ...pref, active: p.id, mode: on ? 'strip' : 'open' })}
              className={`ui-tip relative flex h-9 w-9 items-center justify-center rounded-lg transition-colors ${on ? 'bg-canvas text-primary shadow-xs' : 'text-muted hover:bg-surface-strong hover:text-ink'}`}
            >
              <Icon className="h-[18px] w-[18px]" />
              {badge && (badge.text || badge.pulse) && (
                <span
                  className={`absolute -right-0.5 -top-0.5 min-w-4 rounded-full px-1 text-center font-mono text-[10px] leading-4 text-white ring-2 ring-surface ${
                    badge.tone === 'error' ? 'bg-tone-error-bright' : badge.tone === 'warn' ? 'bg-tone-warn-bright' : badge.tone === 'ok' ? 'bg-tone-ok-bright' : 'bg-tone-info-bright'
                  } ${badge.pulse ? 'animate-pulse' : ''}`}
                >
                  {badge.text || ''}
                </span>
              )}
            </button>
          )
        })}
      </div>
    </aside>
  )
}

/** Toggles the right dock between hidden and the icon strip (⌘K command / top bar). */
export function setRightDockMode(mode: DockMode) {
  const pref = readDockPref()
  try {
    localStorage.setItem(hostKey('_right_dock'), JSON.stringify({ ...pref, mode }))
  } catch {
    // ignore
  }
  window.dispatchEvent(new Event(hostKey(':right-dock')))
}

/** The host's page frame, or the kernel default: a sub-view sidebar when the page has one. */
function PageFrame(props: PluginPageLayoutProps) {
  const Custom = pageLayout()
  if (Custom) return <Custom {...props} />
  const { nav, meta, children } = props
  if (!nav)
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="flex shrink-0 justify-end px-4 pt-2">{meta}</div>
        <div className="min-h-0 flex-1">{children}</div>
      </div>
    )
  return (
    <ModuleSidebarLayout nav={<SidebarNav items={nav.items} active={nav.active} onSelect={nav.onSelect} />} footer={meta}>
      {children}
    </ModuleSidebarLayout>
  )
}
