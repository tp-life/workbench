import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ButtonHTMLAttributes, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { modKey } from '../platform'
import {
  Check,
  ChevronDown,
  Grip,
  HardDrive,
  Loader2,
  Lock,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  Pin,
  PinOff,
  Rocket,
  Search,
  Settings,
  X,
  ArrowUp,
  ArrowDown,
  ArrowUpToLine,
  RotateCcw,
  Sun,
  Moon,
  Monitor,
} from 'lucide-react'
import { ENTER_X, ENTER_Y, useEnterOnChange, useEscape, usePresence, useSlidingIndicator } from '@workbench/ui'
import { shellApi as api } from '../services/host'
import { useShellChrome as useShell } from '../services/chrome'
import type { ThemePreference } from '../theme'
import { useLive, type Tone } from '../services/live'
import { useFeatures } from '../services/features'
import { pagePlugins, usePlugins } from '../plugins/store'
import { pluginIcon } from '../plugins/icons'
import { NotificationBell, TaskTray } from './TaskTray'
import { AttachRuntimeLabel } from './ConnectorRuntime'
import { applyOrder, moveTo, partitionSidebarModules, saveSidebarPrefs, useSidebarPrefs } from './sidebarOrder'
import { RailMorePopover } from './RailMorePopover'
import { shellFrame } from './frame'
import {
  connectorGroup,
  connectorMeta,
  extensionGroup,
  fallbackConnectorMeta,
  isHiddenConnector,
  modulePageEnabled,
  shellHomeModule,
  shellModuleById,
  shellModules,
  sortByGroup,
  summaryOnlyModules,
} from './modules'

type ModuleId = string

/*
 * Workbench shell (DESIGN.md §4). Two tiers of navigation that never remount:
 *   rail  — every module as an icon (which tool am I in?), status dots, global settings;
 *   panel — the active module: its name and state, primary action, and its pages.
 * Modules render <ShellLayout> while active; it portals their nav, footer and page content into the
 * shell's slots, so switching modules only swaps the slot contents (with an entrance animation).
 */

export interface NavItem<T extends string = string> {
  id: T
  label: string
  icon: any
  badge?: number
  /** Show the badge in an alert colour when > 0. */
  alert?: boolean
  pulse?: boolean
  dot?: boolean
  /** Optional group heading; shown above the first item of each section. */
  section?: string
}

export interface SwitcherMeta {
  id: ModuleId
  label: string
  sub: string
  icon: any
  group?: string
  /** Connector health (ok | error | unknown). */
  state?: string
  /** True for installed frontend plugins and dynamic external connectors (subject to auto-overflow). */
  isExtension?: boolean
}

/** The home entry of the switcher (from the module table). */
export function homeSwitcherMeta(): SwitcherMeta {
  const h = shellHomeModule()
  return { id: h.id, label: h.label, sub: h.sub, icon: h.icon }
}

/**
 * Modules that no longer have a rail entry but still report summaries, alerts and activity under
 * their own id (the module table's `summaryOnly`).
 */
export function mergedSwitcherMeta(id: string): SwitcherMeta | undefined {
  const m = summaryOnlyModules()[id]
  return m ? { id: m.id, label: m.label, sub: m.sub, icon: m.icon } : undefined
}

/** Enabled builtin modules, enabled connector modules and plugin pages in flat saved order (default grouped order when unsaved). */
export function useSwitcherModules(): SwitcherMeta[] {
  const { connectors } = useShell()
  const { enabled } = useFeatures()
  const prefs = useSidebarPrefs()
  const plugins = usePlugins()
  return useMemo(() => {
    const builtins: SwitcherMeta[] = shellModules().modules.filter((m) => !m.mergedInto && modulePageEnabled(m.id, enabled)).map((m) => ({
      id: m.id,
      label: m.label,
      sub: m.sub,
      icon: m.icon,
      group: m.group,
    }))
    const extra: SwitcherMeta[] = connectors
      .filter((c: any) => c.enabled && !isHiddenConnector(c.id))
      .map((c: any) => {
        const def: { sub: string; icon: any; label?: string } = connectorMeta(c.id) || fallbackConnectorMeta()
        return { id: c.id, label: def.label || c.title, sub: def.sub, icon: def.icon, group: connectorGroup(), state: c.state }
      })
    const pages: SwitcherMeta[] = pagePlugins(plugins).map((p) => {
      const page = p.manifest.contributes!.page!
      const rt = plugins.runtime[p.id]
      const c = p.kind === 'connector' ? p.connector : undefined
      const state = c
        ? c.local_state !== 'enabled'
          ? 'unknown'
          : c.status.state === 'error' || rt?.status === 'error'
            ? 'error'
            : undefined
        : p.install_state !== 'ready'
          ? 'unknown'
          : rt?.status === 'error'
            ? 'error'
            : undefined
      return {
        id: p.id,
        label: page.title || p.name,
        sub: page.sub || p.description || (c ? '外部连接器' : '插件'),
        icon: pluginIcon(p, page.icon),
        group: extensionGroup(),
        state,
        isExtension: true,
      }
    })
    const combined = [...builtins, ...extra, ...pages]
    const defaultOrdered: SwitcherMeta[] = sortByGroup(combined)
    return prefs.order.length ? applyOrder(defaultOrdered, prefs.order) : defaultOrdered
  }, [connectors, enabled, prefs.order, plugins])
}

// ---------------------------------------------------------------- slots

interface Slots {
  actions: HTMLElement | null
  nav: HTMLElement | null
  footer: HTMLElement | null
  topbar: HTMLElement | null
  main: HTMLElement | null
}

interface PageNav {
  items: { id: string; label: string; icon: any }[]
  active: string
}

interface ChromeApi {
  slots: Slots
  /** Published by <SidebarNav> so the top bar can show the page crumb and page menu. */
  setPageNav: (nav: PageNav | null, select: ((id: string) => void) | null) => void
  /** Full-bleed main area (no padding / max width / page scroll): the page lays out its own panes. */
  setBleed: (v: boolean) => void
  /** Hide the secondary module sidebar on desktop when the active page has no secondary nav. */
  setHideSidebar: (v: boolean) => void
}

const ChromeContext = createContext<ChromeApi | null>(null)

/** True inside <AppShell> (module layouts portal into its slots). */
export function useInShellFrame(): boolean {
  return useContext(ChromeContext) !== null
}

const STATE_LABEL: Partial<Record<Tone, string>> = { ok: '正常', warn: '需要关注', error: '异常', info: '进行中', unknown: '状态未知' }
const TONE_DOT: Record<string, string> = {
  ok: 'bg-tone-ok',
  warn: 'bg-tone-warn',
  error: 'bg-tone-error',
  info: 'bg-tone-info',
  unknown: 'bg-tone-muted',
  muted: 'bg-tone-muted',
}

// ---------------------------------------------------------------- rail

function RailButton({
  meta,
  active,
  onClick,
  compact = true,
  ephemeral = false,
  drop,
  dragging,
  ...rest
}: {
  meta: SwitcherMeta
  active: boolean
  onClick: () => void
  /** Compact 36px button on desktop rail; 40px touch target inside mobile drawer. */
  compact?: boolean
  /** Temporarily shown on the rail because this overflow module is currently active. */
  ephemeral?: boolean
  /** Where a dragged module would land relative to this one. */
  drop?: 'before' | 'after' | null
  dragging?: boolean
} & Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'onClick'>) {
  const { summary } = useLive()
  const sum = summary?.summaries.find((s) => s.module_id === meta.id)
  const alerts = sum?.alerts.length || 0
  const errorish = sum?.state === 'error' || meta.state === 'error'
  const Icon = meta.icon
  const baseTip = alerts ? `${meta.label} · ${alerts} 项需要关注` : meta.label
  const tip = ephemeral ? `${baseTip} · 未固定（右键可固定）` : baseTip
  const sizeClass = compact ? 'h-9 w-9' : 'h-10 w-10'
  return (
    <button
      type="button"
      onClick={onClick}
      data-active={active}
      data-tip={tip}
      aria-label={tip}
      aria-current={active ? 'page' : undefined}
      {...rest}
      className={`relative z-10 flex ${sizeClass} shrink-0 items-center justify-center rounded-lg transition-[color,background-color,transform] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] active:scale-[0.92] ${
        active ? 'text-primary' : 'text-muted hover:bg-surface-strong/80 hover:text-ink'
      } ${ephemeral ? 'border border-dashed border-primary/45' : ''} ${dragging ? 'opacity-40' : ''}`}
    >
      {drop && <span aria-hidden className={`pointer-events-none absolute inset-x-1 h-0.5 rounded-full bg-primary ${drop === 'before' ? '-top-[3px]' : '-bottom-[3px]'}`} />}
      <Icon className="h-[18px] w-[18px]" strokeWidth={active ? 2.15 : 1.8} />
      {alerts > 0 ? (
        <span
          className={`ui-badge-pop absolute -right-0.5 -top-0.5 min-w-4 rounded-full px-1 text-center font-mono text-[10px] font-semibold leading-4 text-white ring-2 ring-surface-sunken ${
            errorish ? 'bg-tone-error-bright' : 'bg-tone-warn-bright'
          }`}
        >
          {alerts > 9 ? '9+' : alerts}
        </span>
      ) : meta.state && meta.state !== 'ok' ? (
        <span className={`absolute bottom-1 right-1 h-2 w-2 rounded-full ring-2 ring-surface-sunken ${TONE_DOT[meta.state] || 'bg-tone-muted'}`} />
      ) : null}
    </button>
  )
}

function Rail({ inDrawer = false, hideSidebar = false }: { inDrawer?: boolean; hideSidebar?: boolean }) {
  const { module, setModule, openConnectors, openPanelSettings, authStatus, refreshAuth, notify, sidebarCollapsed, toggleSidebar, closeSidebar } = useShell()
  const { summary } = useLive()
  const modules = useSwitcherModules()
  const FrameLogo = shellFrame().Logo
  const prefs = useSidebarPrefs()
  const { pinned, overflow, autoOverflowIds, customized } = useMemo(() => partitionSidebarModules(modules, prefs), [modules, prefs])
  const pinnedIds = useMemo(() => pinned.map((m) => m.id), [pinned])
  const overflowIds = useMemo(() => overflow.map((m) => m.id), [overflow])
  const pinnedSet = useMemo(() => new Set(pinnedIds), [pinnedIds])
  const activeOverflowMeta = useMemo(() => (module === 'home' ? null : overflow.find((m) => m.id === module) || null), [module, overflow])

  const listRef = useRef<HTMLDivElement | null>(null)
  const indRef = useRef<HTMLDivElement | null>(null)
  const moreBtnRef = useRef<HTMLButtonElement | null>(null)
  const pinnedKey = pinnedIds.join(',')
  useSlidingIndicator(listRef, indRef, [module, pinnedKey, activeOverflowMeta?.id || '', inDrawer])

  // Aggregate alerts and health across overflow modules so issues tucked inside "更多" stay visible.
  const overflowStatus = useMemo(() => {
    let alerts = 0
    let error = false
    let nonOk = false
    for (const m of overflow) {
      const sum = summary?.summaries.find((s) => s.module_id === m.id)
      const count = sum?.alerts.length || 0
      alerts += count
      if (sum?.state === 'error' || m.state === 'error') error = true
      if (m.state && m.state !== 'ok') nonOk = true
    }
    return { alerts, error, nonOk }
  }, [overflow, summary])

  // Soft edge fade when the pinned list overflows vertically.
  const [scrollFade, setScrollFade] = useState<{ top: boolean; bottom: boolean }>({ top: false, bottom: false })
  useEffect(() => {
    const el = listRef.current
    if (!el) return
    const update = () => {
      const top = el.scrollTop > 2
      const bottom = el.scrollTop + el.clientHeight < el.scrollHeight - 2
      setScrollFade((cur) => (cur.top === top && cur.bottom === bottom ? cur : { top, bottom }))
    }
    update()
    el.addEventListener('scroll', update, { passive: true })
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => {
      el.removeEventListener('scroll', update)
      ro.disconnect()
    }
  }, [pinnedKey, activeOverflowMeta?.id, inDrawer])

  const scrollMask = scrollFade.top && scrollFade.bottom
    ? 'linear-gradient(to bottom, transparent 0, black 16px, black calc(100% - 16px), transparent 100%)'
    : scrollFade.top
      ? 'linear-gradient(to bottom, transparent 0, black 16px, black 100%)'
      : scrollFade.bottom
        ? 'linear-gradient(to bottom, black 0, black calc(100% - 16px), transparent 100%)'
        : undefined

  // Reordering (flat across all pinned modules), context menu, and "更多" popover state.
  const [drag, setDrag] = useState<string | null>(null)
  const [drop, setDrop] = useState<{ id: string; after: boolean } | null>(null)
  const [menu, setMenu] = useState<{ id: string; x: number; y: number; ephemeral?: boolean } | null>(null)
  const [moreOpen, setMoreOpen] = useState(false)

  // Floating tooltip for scrollable rail icons: rendered in a portal so it neither triggers
  // horizontal overflow nor gets clipped by listRef's vertical scroll container.
  const [railTip, setRailTip] = useState<{ text: string; left: number; top: number } | null>(null)
  const railTipTarget = useRef<HTMLElement | null>(null)
  const railTipTimer = useRef<number | null>(null)
  const railTipOpen = useRef(false)
  railTipOpen.current = railTip !== null
  const clearRailTipTimer = useCallback(() => {
    if (railTipTimer.current !== null) {
      window.clearTimeout(railTipTimer.current)
      railTipTimer.current = null
    }
  }, [])
  const hideRailTip = useCallback(() => {
    clearRailTipTimer()
    railTipTarget.current = null
    setRailTip(null)
  }, [clearRailTipTimer])
  const showRailTip = useCallback(
    (el: HTMLElement | null, immediate: boolean) => {
      if (!el || moreOpen || window.matchMedia?.('(hover: none)').matches) {
        hideRailTip()
        return
      }
      if (el === railTipTarget.current && (railTipOpen.current || railTipTimer.current !== null)) return
      const text = el.dataset.tip
      if (!text) {
        hideRailTip()
        return
      }
      railTipTarget.current = el
      const r = el.getBoundingClientRect()
      const next = { text, left: r.right + 10, top: r.top + r.height / 2 }
      clearRailTipTimer()
      if (immediate || railTipOpen.current) {
        setRailTip(next)
      } else {
        railTipTimer.current = window.setTimeout(() => {
          railTipTimer.current = null
          setRailTip(next)
        }, 280)
      }
    },
    [clearRailTipTimer, hideRailTip, moreOpen],
  )
  useEffect(() => clearRailTipTimer, [clearRailTipTimer])

  const persistSidebar = useCallback(
    (nextPinned: string[], nextOverflow: string[]) => {
      saveSidebarPrefs([...nextPinned, ...nextOverflow], nextOverflow).catch((e) => notify(`保存侧栏配置失败：${e.message}`, true))
    },
    [notify],
  )
  const movePinned = useCallback(
    (id: string, targetIdx: number) => {
      const nextPinned = moveTo(pinnedIds, id, targetIdx)
      if (nextPinned.join(',') === pinnedIds.join(',')) return
      persistSidebar(nextPinned, overflowIds)
    },
    [overflowIds, persistSidebar, pinnedIds],
  )
  const togglePin = useCallback(
    (id: string) => {
      if (pinnedSet.has(id)) {
        const nextPinned = pinnedIds.filter((x) => x !== id)
        const nextOverflow = [id, ...overflowIds.filter((x) => x !== id)]
        persistSidebar(nextPinned, nextOverflow)
      } else {
        const nextPinned = [...pinnedIds, id]
        const nextOverflow = overflowIds.filter((x) => x !== id)
        persistSidebar(nextPinned, nextOverflow)
      }
    },
    [overflowIds, persistSidebar, pinnedIds, pinnedSet],
  )
  const resetDefault = useCallback(() => {
    saveSidebarPrefs([], []).catch((e) => notify(`恢复默认失败：${e.message}`, true))
  }, [notify])

  const dragProps = (m: SwitcherMeta) => ({
    draggable: true,
    dragging: drag === m.id,
    drop: drag && drop?.id === m.id && drag !== m.id ? (drop.after ? ('after' as const) : ('before' as const)) : null,
    onDragStart: (e: React.DragEvent) => {
      hideRailTip()
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', m.id)
      setDrag(m.id)
    },
    onDragOver: (e: React.DragEvent) => {
      if (!drag) return
      e.preventDefault()
      const r = e.currentTarget.getBoundingClientRect()
      const after = e.clientY > r.top + r.height / 2
      if (drop?.id !== m.id || drop.after !== after) setDrop({ id: m.id, after })
    },
    onDrop: (e: React.DragEvent) => {
      e.preventDefault()
      if (drag && drop && drag !== drop.id) {
        const rest = pinnedIds.filter((x) => x !== drag)
        const idx = rest.indexOf(drop.id)
        if (idx >= 0) movePinned(drag, idx + (drop.after ? 1 : 0))
      }
      setDrag(null)
      setDrop(null)
    },
    onDragEnd: () => {
      setDrag(null)
      setDrop(null)
    },
    onKeyDown: (e: React.KeyboardEvent<HTMLButtonElement>) => {
      if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
      e.preventDefault()
      const el = e.currentTarget
      movePinned(m.id, pinnedIds.indexOf(m.id) + (e.key === 'ArrowUp' ? -1 : 1))
      requestAnimationFrame(() => el.focus())
    },
    onContextMenu: (e: React.MouseEvent) => {
      e.preventDefault()
      hideRailTip()
      setMenu({ id: m.id, x: e.clientX, y: e.clientY })
    },
  })

  const lock = async () => {
    try {
      await api('/api/auth/logout', { method: 'POST' })
    } catch (e: any) {
      notify(`锁定失败：${e.message}`, true)
    }
    refreshAuth()
  }

  const compact = !inDrawer
  const utility = compact ? 'ui-tip ui-icon-btn h-9 w-9' : 'ui-tip ui-icon-btn h-10 w-10'
  const moreTip = moreOpen
    ? undefined
    : overflowStatus.alerts > 0
      ? `更多应用（已收起 ${overflow.length} 项）· ${overflowStatus.alerts} 项需要关注`
      : overflow.length > 0
        ? `更多应用（已收起 ${overflow.length} 项）· 整理侧栏与扩展`
        : '更多应用 · 整理侧栏与扩展中心'

  const menuItems = menu
    ? menu.ephemeral
      ? [
          { label: '固定到侧栏', icon: Pin, onClick: () => togglePin(menu.id) },
          {
            label: '在「更多」中管理',
            icon: Grip,
            separator: true,
            onClick: () => setMoreOpen(true),
          },
        ]
      : [
          { label: '移到最前', icon: ArrowUpToLine, disabled: pinnedIds[0] === menu.id, onClick: () => movePinned(menu.id, 0) },
          { label: '上移', icon: ArrowUp, disabled: pinnedIds[0] === menu.id, onClick: () => movePinned(menu.id, pinnedIds.indexOf(menu.id) - 1) },
          { label: '下移', icon: ArrowDown, disabled: pinnedIds[pinnedIds.length - 1] === menu.id, onClick: () => movePinned(menu.id, pinnedIds.indexOf(menu.id) + 1) },
          { label: '收进「更多」', icon: PinOff, separator: true, onClick: () => togglePin(menu.id) },
          ...(customized
            ? [
                {
                  label: '恢复默认布局',
                  icon: RotateCcw,
                  separator: true,
                  onClick: resetDefault,
                },
              ]
            : []),
        ]
    : []

  return (
    <nav aria-label="模块" data-tauri-drag-region className="ui-rail flex h-full w-14 shrink-0 flex-col items-center border-r border-hairline py-2.5">
      <FrameLogo size={36} className="mb-2 shrink-0 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] hover:scale-[1.04]" />
      <div
        ref={listRef}
        data-tauri-drag-region
        style={scrollMask ? { maskImage: scrollMask, WebkitMaskImage: scrollMask } : undefined}
        onMouseOver={(e) => {
          const el = (e.target as HTMLElement | null)?.closest<HTMLElement>('[data-tip]') ?? null
          showRailTip(el && listRef.current?.contains(el) ? el : null, false)
        }}
        onMouseLeave={hideRailTip}
        onMouseDown={hideRailTip}
        onScroll={hideRailTip}
        onFocus={(e) => {
          const el = (e.target as HTMLElement | null)?.closest<HTMLElement>('[data-tip]') ?? null
          if (el && listRef.current?.contains(el) && el.matches(':focus-visible')) showRailTip(el, true)
        }}
        onBlur={hideRailTip}
        className="no-scrollbar relative flex min-h-0 w-full flex-1 flex-col items-center gap-0.5 overflow-x-hidden overflow-y-auto py-1"
      >
        {/* Sliding selection tile behind the active module icon. */}
        <div
          ref={indRef}
          aria-hidden
          style={{ boxShadow: 'var(--shadow-indicator)' }}
          className={`pointer-events-none absolute inset-x-0 top-0 mx-auto rounded-lg border border-hairline bg-canvas opacity-0 transition-[transform,height,opacity] duration-[var(--duration-slow)] ease-[var(--ease-spring)] before:absolute before:top-1/2 before:h-4 before:w-[3px] before:-translate-y-1/2 before:rounded-r-full before:bg-primary ${
            compact ? 'w-9 before:-left-[10px]' : 'w-10 before:-left-[8px]'
          }`}
        />
        <RailButton meta={homeSwitcherMeta()} active={module === 'home'} compact={compact} onClick={() => setModule('home')} />
        {(pinned.length > 0 || activeOverflowMeta) && <div className="mx-auto my-1 h-px w-5 shrink-0 bg-hairline" />}
        {pinned.map((m) => (
          <RailButton key={m.id} meta={m} active={module === m.id} compact={compact} onClick={() => setModule(m.id)} {...dragProps(m)} />
        ))}
        {activeOverflowMeta && (
          <>
            {pinned.length > 0 && <div className="mx-auto my-1 h-px w-5 shrink-0 border-t border-dashed border-hairline-strong" />}
            <RailButton
              meta={activeOverflowMeta}
              active
              compact={compact}
              ephemeral
              onClick={() => setModule(activeOverflowMeta.id)}
              onContextMenu={(e) => {
                e.preventDefault()
                hideRailTip()
                setMenu({ id: activeOverflowMeta.id, x: e.clientX, y: e.clientY, ephemeral: true })
              }}
            />
          </>
        )}
      </div>

      <div data-tauri-drag-region className="mt-auto flex flex-col items-center gap-1 border-t border-hairline-soft pt-2">
        <button
          ref={moreBtnRef}
          type="button"
          onClick={() => {
            hideRailTip()
            setMoreOpen((v) => !v)
          }}
          aria-expanded={moreOpen}
          aria-haspopup="dialog"
          data-tip={moreTip}
          aria-label="更多应用与侧栏管理"
          className={`relative ${utility}`}
        >
          <Grip className="h-[18px] w-[18px]" strokeWidth={1.85} />
          {overflowStatus.alerts > 0 ? (
            <span
              className={`ui-badge-pop absolute -right-0.5 -top-0.5 min-w-4 rounded-full px-1 text-center font-mono text-[10px] font-semibold leading-4 text-white ring-2 ring-surface-sunken ${
                overflowStatus.error ? 'bg-tone-error-bright' : 'bg-tone-warn-bright'
              }`}
            >
              {overflowStatus.alerts > 9 ? '9+' : overflowStatus.alerts}
            </span>
          ) : overflowStatus.error ? (
            <span className="absolute bottom-1 right-1 h-2 w-2 rounded-full bg-tone-error ring-2 ring-surface-sunken" />
          ) : overflowStatus.nonOk ? (
            <span className="absolute bottom-1 right-1 h-2 w-2 rounded-full bg-tone-muted ring-2 ring-surface-sunken" />
          ) : autoOverflowIds.size > 0 ? (
            <span className="absolute bottom-1 right-1 h-2 w-2 rounded-full bg-primary ring-2 ring-surface-sunken" />
          ) : null}
        </button>
        <div className="mx-auto my-0.5 h-px w-5 bg-hairline" />
        <button
          type="button"
          onClick={() => {
            if (inDrawer) closeSidebar()
            openPanelSettings()
          }}
          data-tip="面板设置：常规、同步、AI 与凭据、接入令牌、各模块设置"
          aria-label="面板设置"
          className={utility}
        >
          <Settings className="h-[18px] w-[18px]" strokeWidth={1.8} />
        </button>
        {authStatus?.password_enabled && (
          <button
            type="button"
            onClick={() => {
              if (inDrawer) closeSidebar()
              void lock()
            }}
            data-tip="锁定面板"
            aria-label="锁定面板"
            className={utility}
          >
            <Lock className="h-[18px] w-[18px]" strokeWidth={1.8} />
          </button>
        )}
        {!inDrawer && !hideSidebar && (
          <button
            type="button"
            onClick={toggleSidebar}
            data-tip={sidebarCollapsed ? '展开导航面板' : '收起导航面板'}
            aria-label={sidebarCollapsed ? '展开导航面板' : '收起导航面板'}
            className={utility}
          >
            {sidebarCollapsed ? <PanelLeftOpen className="h-[18px] w-[18px]" strokeWidth={1.8} /> : <PanelLeftClose className="h-[18px] w-[18px]" strokeWidth={1.8} />}
          </button>
        )}
      </div>

      <RailMorePopover
        open={moreOpen}
        anchorRef={moreBtnRef}
        allModules={modules}
        pinnedIds={pinnedSet}
        autoOverflowIds={autoOverflowIds}
        activeModule={module}
        customized={customized}
        onClose={() => setMoreOpen(false)}
        onSelect={(id) => {
          setModule(id)
        }}
        onTogglePin={togglePin}
        onResetDefault={resetDefault}
        onOpenConnectors={() => {
          if (inDrawer) closeSidebar()
          openConnectors()
        }}
        onOpenFeatures={() => {
          if (inDrawer) closeSidebar()
          openPanelSettings('features')
        }}
      />

      {railTip &&
        !menu &&
        !moreOpen &&
        createPortal(
          <div
            role="tooltip"
            style={{ left: railTip.left, top: railTip.top }}
            className="pointer-events-none fixed z-[90] -translate-y-1/2 whitespace-nowrap rounded-[6px] bg-ink px-[9px] py-[5px] text-[12px] font-medium leading-[1.35] text-canvas shadow-md"
          >
            {railTip.text}
          </div>,
          document.body,
        )}
      {menu && (
        <RailMenu
          x={menu.x}
          y={menu.y}
          hint={menu.ephemeral ? '临时显示的未固定模块' : '拖动图标也可自由排序'}
          onClose={() => setMenu(null)}
          items={menuItems}
        />
      )}
    </nav>
  )
}

/** Right-click menu of a rail module (reordering & pin/unpin). */
function RailMenu({
  x,
  y,
  hint,
  items,
  onClose,
}: {
  x: number
  y: number
  hint: string
  items: { label: string; icon: any; onClick: () => void; disabled?: boolean; separator?: boolean }[]
  onClose: () => void
}) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEscape(true, onClose)
  useEffect(() => {
    const close = (e: Event) => {
      if (!ref.current?.contains(e.target as Node)) onClose()
    }
    document.addEventListener('mousedown', close)
    window.addEventListener('blur', onClose)
    return () => {
      document.removeEventListener('mousedown', close)
      window.removeEventListener('blur', onClose)
    }
  }, [onClose])
  return createPortal(
    <div
      ref={ref}
      role="menu"
      aria-label="调整侧边栏"
      style={{ left: x, top: Math.min(y, window.innerHeight - 220) }}
      className="ui-pop ui-glass-menu fixed z-[70] w-[178px] rounded-xl border p-1.5 shadow-lg"
    >
      <div className="px-2.5 pb-1 pt-1.5 text-[11px] text-muted-soft">{hint}</div>
      {items.map((it) => (
        <div key={it.label}>
          {it.separator && <div className="my-1 h-px bg-hairline-soft" />}
          <button
            type="button"
            role="menuitem"
            disabled={it.disabled}
            onClick={() => {
              onClose()
              it.onClick()
            }}
            className="flex h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] text-body hover:bg-surface hover:text-ink disabled:pointer-events-none disabled:opacity-40"
          >
            <it.icon className="h-4 w-4 shrink-0 opacity-80" strokeWidth={1.8} />
            {it.label}
          </button>
        </div>
      ))}
    </div>,
    document.body,
  )
}

// ---------------------------------------------------------------- module panel

function PanelHeader({ meta, onClose }: { meta: SwitcherMeta; onClose?: () => void }) {
  const { summary } = useLive()
  const sum = summary?.summaries.find((s) => s.module_id === meta.id)
  const conn = summary?.connectors.find((c) => c.id === meta.id)
  const state = sum?.state
  return (
    <div data-tauri-drag-region className="ui-panel-header flex items-start justify-between gap-2 px-4 pb-3 pt-4 select-none">
      <div className="min-w-0 flex-1">
        <div className="truncate text-[15px] font-semibold tracking-[-0.01em] text-ink">{meta.label}</div>
        <div className="mt-1 flex min-h-[18px] items-center gap-1.5 text-[12px] text-muted">
          {conn ? (
            <AttachRuntimeLabel state={conn} compact />
          ) : state && STATE_LABEL[state] ? (
            <>
              <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${TONE_DOT[state]}`} />
              <span className="truncate">{sum?.headline || STATE_LABEL[state]}</span>
            </>
          ) : (
            <span className="truncate">{meta.sub}</span>
          )}
        </div>
      </div>
      {onClose && (
        <button type="button" onClick={onClose} aria-label="关闭导航菜单" className="ui-icon-btn -mr-1.5 -mt-1 shrink-0">
          <X className="h-4 w-4" />
        </button>
      )}
    </div>
  )
}

function ModulePanel({ setSlot, hideSidebar = false }: { setSlot: (k: keyof Slots) => (el: HTMLElement | null) => void; hideSidebar?: boolean }) {
  const { module, sidebarCollapsed, compactLayout, mobileLayout, toggleSidebar, closeSidebar } = useShell()
  const panelCollapsed = mobileLayout ? sidebarCollapsed : sidebarCollapsed || hideSidebar
  const floating = compactLayout && !panelCollapsed
  useEscape(floating, closeSidebar)
  const modules = useSwitcherModules()
  const builtinFallback = shellModuleById(module)
  const meta =
    [homeSwitcherMeta(), ...modules].find((m) => m.id === module) ||
    (builtinFallback ? { id: builtinFallback.id, label: builtinFallback.label, sub: builtinFallback.sub, icon: builtinFallback.icon } : homeSwitcherMeta())
  const bodyRef = useRef<HTMLDivElement | null>(null)
  useEnterOnChange(bodyRef, module, ENTER_X, 220)

  const asideClass = mobileLayout
    ? `fixed inset-y-0 left-0 z-50 flex h-full w-[min(88vw,312px)] max-w-full overflow-hidden border-r border-hairline bg-surface pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] shadow-2xl transition-transform duration-[var(--duration-slower)] ease-[var(--ease-out)] ${
        panelCollapsed ? 'pointer-events-none -translate-x-full' : 'translate-x-0'
      }`
    : `h-full shrink-0 overflow-hidden border-hairline bg-surface transition-[width,border-color] duration-[var(--duration-slower)] ease-[var(--ease-out)] ${
        panelCollapsed ? 'w-0 border-r-0 border-transparent' : 'w-[232px] border-r'
      } ${compactLayout ? 'absolute inset-y-0 left-14 z-40' : ''} ${floating ? 'shadow-2xl' : ''}`

  return (
    <>
      {/* Narrow window / mobile: the panel floats over the page; a tap beside it closes it. */}
      {floating && (
        <div
          aria-hidden
          className={mobileLayout ? 'fixed inset-0 z-40 bg-black/35 backdrop-blur-[1px]' : 'absolute inset-y-0 left-14 right-0 z-30 bg-black/15'}
          onClick={toggleSidebar}
        />
      )}
      <aside aria-label={`${meta.label} 导航`} aria-hidden={panelCollapsed || undefined} inert={panelCollapsed || undefined} className={asideClass}>
        {mobileLayout && <Rail inDrawer />}
        <div
          ref={bodyRef}
          className={`flex h-full flex-col transition-[opacity,transform] duration-[var(--duration-base)] ease-[var(--ease-out)] ${
            mobileLayout ? 'min-w-0 flex-1' : 'w-[232px]'
          } ${panelCollapsed ? 'pointer-events-none -translate-x-2 opacity-0' : 'translate-x-0 opacity-100'}`}
        >
          <PanelHeader meta={meta} onClose={mobileLayout ? closeSidebar : undefined} />
          <div ref={setSlot('actions')} className="px-3 pb-3 empty:hidden" />
          <div ref={setSlot('nav')} className="min-h-0 flex-1 overflow-y-auto px-2 pb-3" />
          <div ref={setSlot('footer')} className="shrink-0 border-t border-hairline px-4 py-2.5 text-[12px] text-muted empty:hidden" />
        </div>
      </aside>
    </>
  )
}

/** Page navigation of the active module (portaled into the module panel). */
export function FrameSidebarNav<T extends string>({ items, active, onSelect }: { items: NavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const { closeSidebar } = useShell()
  const chrome = useContext(ChromeContext)
  const listRef = useRef<HTMLDivElement | null>(null)
  const indRef = useRef<HTMLDivElement | null>(null)
  useSlidingIndicator(listRef, indRef, [active, items.length])

  // Publish the page list for the breadcrumb menu (only when it actually changes).
  const sig = items.map((i) => i.id + ':' + i.label).join('|') + '#' + active
  const selectRef = useRef(onSelect)
  selectRef.current = onSelect
  useEffect(() => {
    chrome?.setPageNav(
      { items: items.map(({ id, label, icon }) => ({ id, label, icon })), active },
      (id) => selectRef.current(id as T),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig])
  useEffect(() => () => chrome?.setPageNav(null, null), [chrome])

  return (
    <div ref={listRef} className="relative">
      <div
        ref={indRef}
        aria-hidden
        style={{ boxShadow: 'var(--shadow-indicator)' }}
        className="pointer-events-none absolute left-0 right-0 top-0 rounded-md border border-hairline-soft bg-canvas opacity-0 transition-[transform,height,opacity] duration-[var(--duration-slow)] ease-[var(--ease-spring)]"
      />
      {items.map((item, i) => {
        const Icon = item.icon
        const isActive = active === item.id
        const heading = item.section && item.section !== items[i - 1]?.section
        return (
          <div key={item.id}>
            {heading && <div className="ui-eyebrow px-2.5 pb-1.5 pt-4">{item.section}</div>}
            <button
              type="button"
              onClick={() => {
                onSelect(item.id)
                closeSidebar()
              }}
              data-active={isActive}
              aria-current={isActive ? 'page' : undefined}
              className={`relative z-10 flex h-8 w-full items-center justify-between gap-2 rounded-md px-2.5 text-[13px] transition-[color,background-color,transform] duration-[var(--duration-fast)] active:scale-[0.985] ${
                isActive ? 'font-medium text-ink' : 'text-body hover:bg-surface-strong/65 hover:text-ink'
              }`}
            >
              <span className="flex min-w-0 items-center gap-2.5">
                <Icon className={`h-4 w-4 shrink-0 ${isActive ? 'text-primary' : 'text-muted'}`} strokeWidth={isActive ? 2.1 : 1.8} />
                <span className="truncate">{item.label}</span>
              </span>
              {item.pulse && item.badge ? (
                <span className="inline-flex shrink-0 items-center gap-1 rounded-sm bg-tone-info-soft px-1.5 font-mono text-[11px] leading-[18px] text-tone-info">
                  <Loader2 className="h-2.5 w-2.5 animate-spin" />
                  {item.badge}
                </span>
              ) : item.badge !== undefined && item.badge > 0 ? (
                <span
                  className={`shrink-0 rounded-sm px-1.5 font-mono text-[11px] leading-[18px] tabular-nums ${
                    item.alert ? 'bg-tone-error-soft font-semibold text-tone-error' : 'text-muted'
                  }`}
                >
                  {item.badge}
                </span>
              ) : item.dot ? (
                <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-tone-ok" title="已配置" />
              ) : null}
            </button>
          </div>
        )
      })}
    </div>
  )
}

// ---------------------------------------------------------------- top bar

function PageMenu({ nav, onSelect }: { nav: PageNav; onSelect: (id: string) => void }) {
  const [open, setOpen] = useState(false)
  const { mounted, state } = usePresence(open, 120)
  const ref = useRef<HTMLDivElement | null>(null)
  const close = useCallback(() => setOpen(false), [])
  useEscape(open, close)
  useEffect(() => {
    if (!open) return
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [open])
  const current = nav.items.find((i) => i.id === nav.active)
  return (
    <div ref={ref} className="relative min-w-0">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        aria-haspopup="menu"
        className="flex h-7 min-w-0 items-center gap-1 rounded-md px-1.5 font-medium text-ink hover:bg-surface-strong"
      >
        <span className="truncate">{current?.label || '页面'}</span>
        <ChevronDown className={`h-3.5 w-3.5 shrink-0 text-muted transition-transform duration-[var(--duration-base)] ${open ? 'rotate-180' : ''}`} />
      </button>
      {mounted && (
        <div
          role="menu"
          data-state={state}
          className="ui-pop ui-glass-menu absolute left-0 top-full z-50 mt-1.5 w-56 origin-top-left rounded-xl border p-1.5 shadow-lg"
          style={{ transformOrigin: 'top left' }}
        >
          {nav.items.map((it) => {
            const Icon = it.icon
            const on = it.id === nav.active
            return (
              <button
                key={it.id}
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpen(false)
                  onSelect(it.id)
                }}
                className={`flex h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] active:scale-[0.98] ${on ? 'bg-primary-soft/80 font-medium text-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'}`}
              >
                <Icon className={`h-4 w-4 shrink-0 ${on ? 'text-primary' : 'text-muted'}`} />
                <span className="flex-1 truncate">{it.label}</span>
                {on && <Check className="h-3.5 w-3.5 text-primary" />}
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}

const THEME_OPTIONS: { id: ThemePreference; label: string; hint: string; icon: typeof Sun }[] = [
  { id: 'system', label: '跟随系统', hint: '自动同步浅色与深色', icon: Monitor },
  { id: 'light', label: '浅色模式', hint: '清透冷白工作台', icon: Sun },
  { id: 'dark', label: '深色模式', hint: '深石墨灰护眼界面', icon: Moon },
]

function ThemeMenu() {
  const { theme, resolvedTheme, setTheme } = useShell()
  const [open, setOpen] = useState(false)
  const { mounted, state } = usePresence(open, 130)
  const ref = useRef<HTMLDivElement | null>(null)
  const close = useCallback(() => setOpen(false), [])
  useEscape(open, close)
  useEffect(() => {
    if (!open) return
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [open])

  const ActiveIcon = theme === 'system' ? Monitor : resolvedTheme === 'dark' ? Moon : Sun
  const label = theme === 'system' ? `外观：跟随系统（当前${resolvedTheme === 'dark' ? '深色' : '浅色'}）` : theme === 'dark' ? '外观：深色模式' : '外观：浅色模式'

  return (
    <div ref={ref} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-label={label}
        title={label}
        aria-expanded={open}
        aria-haspopup="menu"
        className="ui-icon-btn"
      >
        <ActiveIcon key={theme + resolvedTheme} className="ui-badge-pop h-4 w-4" strokeWidth={1.85} />
      </button>
      {mounted && (
        <div
          role="menu"
          aria-label="外观主题"
          data-state={state}
          className="ui-pop ui-glass-menu absolute right-0 top-full z-50 mt-2 w-48 rounded-xl border p-1.5 shadow-xl"
        >
          <div className="ui-eyebrow px-2.5 pb-1 pt-1">外观主题</div>
          {THEME_OPTIONS.map((opt) => {
            const Icon = opt.icon
            const on = theme === opt.id
            return (
              <button
                key={opt.id}
                type="button"
                role="menuitemradio"
                aria-checked={on}
                onClick={() => {
                  setTheme(opt.id)
                  setOpen(false)
                }}
                className={`flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left transition-[color,background-color,transform] duration-[var(--duration-fast)] active:scale-[0.98] ${
                  on ? 'bg-primary-soft/85 text-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                }`}
              >
                <Icon className={`h-4 w-4 shrink-0 ${on ? 'text-primary' : 'text-muted'}`} strokeWidth={1.9} />
                <span className="min-w-0 flex-1">
                  <span className={`block text-[13px] leading-snug ${on ? 'font-medium' : ''}`}>{opt.label}</span>
                  <span className="block text-[11px] text-muted">{opt.hint}</span>
                </span>
                {on && <Check className="h-3.5 w-3.5 shrink-0 text-primary" />}
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}

function LiveIndicator() {
  const { connected } = useLive()
  return (
    <span
      className={`hidden items-center gap-1.5 rounded-full border border-hairline-soft bg-surface/80 px-2.5 py-0.5 text-[12px] lg:inline-flex ${connected ? 'text-muted' : 'border-tone-warn-line bg-tone-warn-soft text-tone-warn'}`}
      title={connected ? '实时事件流已连接，状态变化会自动推送' : '实时连接已断开，正在重连（期间每 60 秒刷新一次）'}
    >
      <span className={`ui-live-dot h-1.5 w-1.5 rounded-full ${connected ? 'bg-tone-ok-bright text-tone-ok-bright' : 'bg-tone-warn-bright text-tone-warn-bright'}`} />
      {connected ? '实时' : '重连中'}
    </span>
  )
}

function TopBar({ pageNav, onSelectPage, setTopbarSlot }: { pageNav: PageNav | null; onSelectPage: (id: string) => void; setTopbarSlot: (el: HTMLElement | null) => void }) {
  const { module, setModule, openPalette, mobileLayout, toggleSidebar, sidebarCollapsed } = useShell()
  const { summary } = useLive()
  const Trays = shellFrame().TopBarTrays
  const all = [homeSwitcherMeta(), ...useSwitcherModules()]
  const meta = all.find((m) => m.id === module) || all[0]
  const showPage = module !== 'home' && pageNav && pageNav.items.length > 0
  const hasAnyAlert = Boolean(summary?.summaries.some((s) => s.alerts.length > 0))
  return (
    <header data-tauri-drag-region className="ui-bar-surface relative z-20 shrink-0 border-b border-hairline pt-[env(safe-area-inset-top)]">
      {/* data-tauri-drag-region: in the desktop app empty header space drags the window (macOS overlay title bar). */}
      <div data-tauri-drag-region className="ui-topbar-row flex h-12 items-center justify-between gap-2 pl-2 pr-2 sm:gap-4 sm:pl-4 sm:pr-3 lg:pl-6">
        <div data-tauri-drag-region className="flex h-full min-w-0 flex-1 items-center gap-1">
          {mobileLayout && (
            <button
              type="button"
              onClick={toggleSidebar}
              aria-label={sidebarCollapsed ? '打开导航菜单' : '关闭导航菜单'}
              aria-expanded={!sidebarCollapsed}
              className="ui-icon-btn relative h-9 w-9 shrink-0"
            >
              <Menu className="h-[18px] w-[18px]" strokeWidth={1.9} />
              {hasAnyAlert && <span aria-hidden className="absolute right-1.5 top-1.5 h-2 w-2 rounded-full bg-tone-warn-bright ring-2 ring-canvas" />}
            </button>
          )}
          <nav aria-label="位置" className="flex min-w-0 items-center gap-0.5 text-[13px]">
            <button
              type="button"
              onClick={() => (mobileLayout ? toggleSidebar() : setModule(meta.id))}
              className={`h-7 truncate rounded-md px-1.5 active:scale-[0.97] sm:px-2 ${showPage ? 'text-muted hover:bg-surface-strong/80 hover:text-ink' : 'font-semibold text-ink'}`}
            >
              {meta.label}
            </button>
            {showPage && (
              <>
                <span className="select-none px-0.5 text-hairline-strong">/</span>
                <PageMenu nav={pageNav!} onSelect={onSelectPage} />
              </>
            )}
          </nav>
        </div>
        <div data-tauri-drag-region className="flex h-full shrink-0 items-center gap-1 sm:gap-1.5">
          <LiveIndicator />
          <button
            type="button"
            onClick={openPalette}
            title={`快捷搜索与跳转 (${modKey}+K)`}
            aria-label="快捷搜索与跳转"
            className="mr-0.5 flex h-8 w-64 items-center justify-between gap-2 rounded-lg border border-hairline bg-surface/90 px-2.5 text-[13px] text-muted shadow-xs transition-[border-color,background-color,box-shadow,color,transform] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] hover:border-hairline-strong hover:bg-canvas hover:text-body hover:shadow-sm active:scale-[0.985] max-lg:w-48 max-md:w-8 max-md:justify-center max-md:px-0"
          >
            <span className="flex items-center gap-2 truncate">
              <Search className="h-3.5 w-3.5 shrink-0" />
              <span className="max-md:hidden">搜索或跳转</span>
            </span>
            <span className="flex gap-0.5 max-md:hidden">
              <kbd className="ui-kbd">{modKey}</kbd>
              <kbd className="ui-kbd">K</kbd>
            </span>
          </button>
          <span ref={setTopbarSlot} className="contents" />
          {Trays && <Trays />}
          <ThemeMenu />
          <TaskTray />
          <NotificationBell />
        </div>
      </div>
    </header>
  )
}

const MOBILE_TAB_PRIORITY: readonly ModuleId[] = ['home', 'schedule', 'notes', 'rss', 'collect', 'market', 'projects', 'hot', 'practice', 'devtools']

/** Bottom tab bar shown on phone viewports (< 768px): 4 quick daily modules + "更多" opening the full drawer. */
function MobileBottomNav() {
  const { module, setModule, toggleSidebar, sidebarCollapsed } = useShell()
  const { summary } = useLive()
  const switcher = useSwitcherModules()

  useEffect(() => {
    const root = document.documentElement
    root.style.setProperty('--mobile-nav-h', 'calc(56px + env(safe-area-inset-bottom))')
    return () => {
      root.style.removeProperty('--mobile-nav-h')
    }
  }, [])

  const quickTabs = useMemo(() => {
    const all = [homeSwitcherMeta(), ...switcher]
    const byId = new Map(all.map((m) => [m.id, m]))
    const picked: SwitcherMeta[] = []
    for (const id of MOBILE_TAB_PRIORITY) {
      const m = byId.get(id)
      if (m && picked.length < 4) picked.push(m)
    }
    for (const m of all) {
      if (picked.length >= 4) break
      if (!picked.some((p) => p.id === m.id)) picked.push(m)
    }
    return picked
  }, [switcher])

  const inQuick = quickTabs.some((t) => t.id === module)
  const moreAlerts = useMemo(() => {
    if (!summary) return 0
    const quickSet = new Set(quickTabs.map((t) => t.id))
    let total = 0
    for (const s of summary.summaries) {
      if (!quickSet.has(s.module_id)) total += s.alerts.length
    }
    return total
  }, [summary, quickTabs])

  return (
    <nav
      aria-label="移动端主导航"
      className="ui-bar-surface z-20 grid shrink-0 border-t border-hairline pb-[env(safe-area-inset-bottom)]"
      style={{ gridTemplateColumns: `repeat(${quickTabs.length + 1}, minmax(0, 1fr))` }}
    >
      {quickTabs.map((t) => {
        const Icon = t.icon
        const active = module === t.id && sidebarCollapsed
        const alerts = summary?.summaries.find((s) => s.module_id === t.id)?.alerts.length || 0
        return (
          <button
            key={t.id}
            type="button"
            onClick={() => setModule(t.id)}
            aria-current={active ? 'page' : undefined}
            className={`relative flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] transition-colors active:scale-[0.95] ${
              active ? 'font-medium text-primary' : 'text-muted'
            }`}
          >
            <span className="relative flex h-6 w-6 items-center justify-center">
              <Icon className="h-[20px] w-[20px]" strokeWidth={active ? 2.2 : 1.8} />
              {alerts > 0 && (
                <span className="absolute -right-1.5 -top-0.5 min-w-[14px] rounded-full bg-tone-warn-bright px-1 text-center font-mono text-[9.5px] font-semibold leading-[14px] text-white">
                  {alerts > 9 ? '9+' : alerts}
                </span>
              )}
            </span>
            <span className="max-w-full truncate px-1">{t.label}</span>
          </button>
        )
      })}
      <button
        type="button"
        onClick={toggleSidebar}
        aria-expanded={!sidebarCollapsed}
        aria-label="更多模块与侧栏"
        className={`relative flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] transition-colors active:scale-[0.95] ${
          !sidebarCollapsed || !inQuick ? 'font-medium text-primary' : 'text-muted'
        }`}
      >
        <span className="relative flex h-6 w-6 items-center justify-center">
          <Menu className="h-[20px] w-[20px]" strokeWidth={!sidebarCollapsed || !inQuick ? 2.2 : 1.8} />
          {moreAlerts > 0 && (
            <span className="absolute -right-1.5 -top-0.5 min-w-[14px] rounded-full bg-tone-warn-bright px-1 text-center font-mono text-[9.5px] font-semibold leading-[14px] text-white">
              {moreAlerts > 9 ? '9+' : moreAlerts}
            </span>
          )}
        </span>
        <span className="max-w-full truncate px-1">更多</span>
      </button>
    </nav>
  )
}

// ---------------------------------------------------------------- shell

/** The persistent chrome. Rendered once by App; module elements go in `children`. */
export function AppShell({ children }: { children: ReactNode }) {
  const { module, mobileLayout } = useShell()
  const BottomBar = shellFrame().BottomBar
  const [slots, setSlots] = useState<Slots>({ actions: null, nav: null, footer: null, topbar: null, main: null })
  const setters = useRef<Partial<Record<keyof Slots, (el: HTMLElement | null) => void>>>({})
  const setSlot = useCallback((k: keyof Slots) => {
    if (!setters.current[k]) {
      setters.current[k] = (el) => setSlots((s) => (s[k] === el ? s : { ...s, [k]: el }))
    }
    return setters.current[k]!
  }, [])

  const [pageNav, setPageNavState] = useState<PageNav | null>(null)
  const selectRef = useRef<((id: string) => void) | null>(null)
  const setPageNav = useCallback((nav: PageNav | null, select: ((id: string) => void) | null) => {
    selectRef.current = select
    setPageNavState(nav)
  }, [])
  const [bleed, setBleed] = useState(false)
  const [hideSidebar, setHideSidebar] = useState(false)
  const chrome = useMemo<ChromeApi>(() => ({ slots, setPageNav, setBleed, setHideSidebar }), [slots, setPageNav])

  // Page content swaps in place: replay a short rise and start at the top.
  const scrollRef = useRef<HTMLElement | null>(null)
  const contentRef = useRef<HTMLDivElement | null>(null)
  const pageKey = `${module}/${module === 'home' ? '' : pageNav?.active || ''}`
  useEnterOnChange(contentRef, pageKey, ENTER_Y, 260)
  useEffect(() => {
    scrollRef.current?.scrollTo({ top: 0 })
  }, [pageKey])

  return (
    <ChromeContext.Provider value={chrome}>
      <div className="flex h-[100dvh] w-full flex-col overflow-hidden bg-page text-ink">
        <div className="right-dock-pad relative flex min-h-0 flex-1" style={{ paddingRight: mobileLayout ? undefined : 'var(--right-dock-w, 0px)' }}>
          {!mobileLayout && <Rail hideSidebar={hideSidebar} />}
          <ModulePanel setSlot={setSlot} hideSidebar={hideSidebar} />
          <div className="flex min-w-0 flex-1 flex-col">
            <TopBar pageNav={pageNav} onSelectPage={(id) => selectRef.current?.(id)} setTopbarSlot={setSlot('topbar')} />
            <main ref={scrollRef} className={`ui-page-canvas min-h-0 flex-1 ${bleed ? 'overflow-hidden' : 'overflow-y-auto px-3.5 pb-8 pt-4 sm:px-6 sm:pb-14 sm:pt-8 lg:px-10'}`}>
              <div ref={contentRef} className={bleed ? 'h-full w-full' : 'mx-auto w-full max-w-7xl'}>
                <div ref={setSlot('main')} className={bleed ? 'h-full' : undefined} />
              </div>
            </main>
          </div>
        </div>
        {BottomBar && !mobileLayout && <BottomBar />}
        {mobileLayout && <MobileBottomNav />}
      </div>
      {children}
    </ChromeContext.Provider>
  )
}

interface LayoutProps {
  /** Primary call-to-action of the module, shown under the panel header. */
  actions?: ReactNode
  /** The module's page navigation (<SidebarNav>) or any panel content. */
  nav?: ReactNode
  /** Small print at the bottom of the panel (host name, version). */
  footer?: ReactNode
  /** Extra top bar controls (left of the task tray). */
  topbarExtra?: ReactNode
  /** Full-bleed main area for pages with their own panes (reader). */
  bleed?: boolean
  /** Hide the secondary module sidebar on desktop (for pages without secondary navigation). */
  hideSidebar?: boolean
  children: ReactNode
}

/** Renders the active module into the shell's slots. */
export function FrameLayout({ actions, nav, footer, topbarExtra, bleed, hideSidebar, children }: LayoutProps) {
  const chrome = useContext(ChromeContext)
  const setBleed = chrome?.setBleed
  const setHideSidebar = chrome?.setHideSidebar
  useEffect(() => {
    if (!bleed || !setBleed) return
    setBleed(true)
    return () => setBleed(false)
  }, [bleed, setBleed])
  useEffect(() => {
    if (!hideSidebar || !setHideSidebar) return
    setHideSidebar(true)
    return () => setHideSidebar(false)
  }, [hideSidebar, setHideSidebar])
  if (!chrome) return null
  const { slots } = chrome
  return (
    <>
      {slots.actions && actions ? createPortal(actions, slots.actions) : null}
      {slots.nav && nav ? createPortal(nav, slots.nav) : null}
      {slots.footer && footer ? createPortal(footer, slots.footer) : null}
      {slots.topbar && topbarExtra ? createPortal(topbarExtra, slots.topbar) : null}
      {slots.main ? createPortal(children, slots.main) : null}
    </>
  )
}

/**
 * Module sidebar footer: a status line that opens a small popover with that module's own settings
 * (rendered by the module), instead of the global settings dialog.
 */
export function FrameFooterSettings({
  label,
  extra,
  title,
  children,
}: {
  label: ReactNode
  extra?: ReactNode
  /** Popover heading. */
  title: string
  children: (close: () => void) => ReactNode
}) {
  const [open, setOpen] = useState(false)
  const btn = useRef<HTMLButtonElement | null>(null)
  const pop = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState({ left: 0, bottom: 0, width: 300 })
  const { mounted, state } = usePresence(open, 120)
  const close = useCallback(() => setOpen(false), [])
  useEscape(open, close)

  useEffect(() => {
    if (!open || !btn.current) return
    const place = () => {
      const r = btn.current!.getBoundingClientRect()
      const width = Math.min(320, window.innerWidth - 16)
      setPos({ left: Math.max(8, Math.min(r.left, window.innerWidth - width - 8)), bottom: window.innerHeight - r.top + 6, width })
    }
    place()
    const onDown = (e: Event) => {
      const t = e.target as Node
      if (pop.current?.contains(t) || btn.current?.contains(t)) return
      setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    window.addEventListener('resize', place)
    return () => {
      document.removeEventListener('mousedown', onDown)
      window.removeEventListener('resize', place)
    }
  }, [open])

  return (
    <>
      <button
        ref={btn}
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-haspopup="dialog"
        aria-expanded={open}
        title={title}
        className={`-mx-1.5 flex w-[calc(100%+0.75rem)] items-center justify-between gap-2 rounded-md px-1.5 py-1 text-left hover:bg-surface-strong hover:text-body ${open ? 'bg-surface-strong text-body' : ''}`}
      >
        <span className="min-w-0 truncate">{label}</span>
        <span className="flex shrink-0 items-center gap-1.5">
          {extra}
          <Settings className="h-3.5 w-3.5" />
        </span>
      </button>
      {mounted &&
        createPortal(
          <div
            ref={pop}
            role="dialog"
            aria-label={title}
            data-state={state}
            style={{ left: pos.left, bottom: pos.bottom, width: pos.width, transformOrigin: 'bottom left' }}
            className="ui-pop ui-glass-menu fixed z-[70] max-h-[70dvh] overflow-y-auto rounded-xl border p-3 text-[12.5px] text-body shadow-xl"
          >
            <div className="mb-2 text-[13px] font-semibold text-ink">{title}</div>
            {children(close)}
          </div>,
          document.body,
        )}
    </>
  )
}
