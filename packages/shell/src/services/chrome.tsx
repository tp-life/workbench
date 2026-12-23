import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { COMPACT_QUERY, MOBILE_QUERY, useMediaQuery } from '@workbench/ui'
import { hostKey } from './host'
import { useOptionalHostNotify, type ShellHostUIApi, hostUI, type ConfirmState, type NotifyOptions } from './hostUI'
import { locationEvent, readHash } from './routing'
import { openPanelEvent, type OpenPanelRequest } from './live'
import { moduleSettingsTab, useSettingsChanged } from './settingsBus'
import type { ThemePreference } from '../theme'

/*
 * The shell chrome a module page talks to (contract v2): toasts and confirms, the settings center
 * and palette, the layout mode (phone / compact / collapsed sidebar), the active module, the theme,
 * the session and the connector list. The shell provides it (ShellChromeProvider); without one,
 * modules get a working default (media queries, host UI, settings by event).
 */

export interface ShellChromeApi {
  module: string
  setModule(m: string): void
  notify(msg: string, opts?: boolean | NotifyOptions): void
  /** Raw confirm dialog (onConfirm receives the checked options). */
  confirm(state: ConfirmState): void
  ui: ShellHostUIApi
  openPalette: () => void
  /** Opens the settings center on a tab ('general', 'ai', `module:<id>`, …). */
  openPanelSettings(tab?: string): void
  /** Phone viewport (< 768px). */
  mobileLayout: boolean
  /** Narrow window (< 1024px): the module panel floats over the content. */
  compactLayout: boolean
  sidebarCollapsed: boolean
  toggleSidebar: () => void
  closeSidebar: () => void
  resolvedTheme: 'light' | 'dark'
  /** Theme preference ('system' follows the OS). */
  theme: ThemePreference
  setTheme(t: ThemePreference): void
  cycleTheme(): void
  authStatus: any | null
  refreshAuth: () => void
  /** Connector modules from the backend manifest (all, including disabled ones). */
  connectors: any[]
  refreshModules: () => void
  openConnectors(id?: string): void
  /** Opens an SSH terminal on a host in the shell's terminal dock (distributions with one). */
  openTerminal(host: any, opts?: { cwd?: string; label?: string; command?: string }): void
}

const ChromeCtx = createContext<ShellChromeApi | null>(null)

/** Provided by the shell; `value` may be a superset (the flagship passes its ShellApi). */
export function ShellChromeProvider({ value, children }: { value: ShellChromeApi; children: ReactNode }) {
  return <ChromeCtx.Provider value={value}>{children}</ChromeCtx.Provider>
}

/** Window event asking the shell to open the ⌘K palette. */
export function openPaletteEvent(): string {
  return hostKey(':open-palette')
}

function openSettingsByEvent(tab?: string) {
  const detail: OpenPanelRequest = { kind: 'settings', tab: tab || 'general' }
  window.dispatchEvent(new CustomEvent<OpenPanelRequest>(openPanelEvent(), { detail }))
}

function useHashModule(): string {
  const [m, setM] = useState(() => readHash().module || '')
  useEffect(() => {
    const on = () => setM(readHash().module || '')
    window.addEventListener('hashchange', on)
    window.addEventListener(locationEvent(), on)
    return () => {
      window.removeEventListener('hashchange', on)
      window.removeEventListener(locationEvent(), on)
    }
  }, [])
  return m
}

function useResolvedTheme(): 'light' | 'dark' {
  const [t, setT] = useState<'light' | 'dark'>(() => (document.documentElement.classList.contains('dark') ? 'dark' : 'light'))
  useEffect(() => {
    const mo = new MutationObserver(() => setT(document.documentElement.classList.contains('dark') ? 'dark' : 'light'))
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
    return () => mo.disconnect()
  }, [])
  return t
}

const noop = () => {}

/** The shell chrome (or the default when the shell provides none). */
export function useShellChrome(): ShellChromeApi {
  const provided = useContext(ChromeCtx)
  const host = useOptionalHostNotify()
  const mobileLayout = useMediaQuery(MOBILE_QUERY)
  const compactLayout = useMediaQuery(COMPACT_QUERY)
  const module = useHashModule()
  const resolvedTheme = useResolvedTheme()
  const fallback = useMemo<ShellChromeApi>(
    () => ({
      module,
      setModule: (m) => {
        window.location.hash = `#${m}`
      },
      notify: host?.notify || ((msg, opts) => console[opts === true || (typeof opts === 'object' && opts?.isError) ? 'error' : 'info'](msg)),
      confirm: host?.confirm || ((state) => window.confirm(`${state.title}\n\n${state.description}`) && void state.onConfirm({})),
      ui: hostUI,
      openPalette: () => window.dispatchEvent(new Event(openPaletteEvent())),
      openPanelSettings: openSettingsByEvent,
      mobileLayout,
      compactLayout,
      sidebarCollapsed: false,
      toggleSidebar: noop,
      closeSidebar: noop,
      resolvedTheme,
      theme: 'system',
      setTheme: noop,
      cycleTheme: noop,
      authStatus: null,
      refreshAuth: noop,
      connectors: [],
      refreshModules: noop,
      openConnectors: () => openSettingsByEvent('extensions'),
      openTerminal: () => (host?.notify || console.info)('当前宿主没有终端', true),
    }),
    [host, mobileLayout, compactLayout, module, resolvedTheme],
  )
  return provided || fallback
}

/** The layout part of the chrome (phone / compact / collapsed sidebar). */
export function useShellLayout(): Pick<ShellChromeApi, 'mobileLayout' | 'compactLayout' | 'sidebarCollapsed' | 'toggleSidebar' | 'closeSidebar'> {
  return useShellChrome()
}

/**
 * For modules whose 「设置」 nav item opens the settings center: when the module lands on its
 * `settings` tab (nav click, deep link, command palette) open 设置 › <module> and go back to
 * `fallback`. `onSaved` runs when that pane saves, so the module can reload.
 */
export function useModuleSettingsTab<T extends string>(moduleId: string, tab: T, setTab: (t: T) => void, fallback: T, onSaved?: () => void) {
  const { openPanelSettings } = useShellChrome()
  useEffect(() => {
    if (tab !== 'settings') return
    openPanelSettings(moduleSettingsTab(moduleId))
    setTab(fallback)
  }, [tab, moduleId, fallback, setTab, openPanelSettings])
  useSettingsChanged(moduleSettingsTab(moduleId), () => onSaved?.())
}
