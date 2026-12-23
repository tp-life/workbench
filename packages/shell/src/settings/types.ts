import type { ComponentType, ReactNode } from 'react'
import type { BrandPayload, LiveEventClient, WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import type { WorkbenchBrokerRuntime } from '../broker'

/*
 * The settings center's contract (docs/plans/shell-convergence.md C6). The center is one dialog with
 * a grouped tab list; the kernel brings the common tabs (general, module switches, sync, AI, access
 * tokens, module data, module and extension settings) and a distribution adds or replaces tabs.
 * Addresses: "#settings/<tab>" opens a tab, "#settings/<tab>/<focus>" also hands the tab a focus.
 */

/** The scope chip in a pane's header (what syncs, what stays on this device). */
export interface SettingsBadge {
  label: string
  tone: 'neutral' | 'info'
}

/** What every settings pane receives. */
export interface SettingsPaneProps {
  /** The settings center is open and this pane is the one on screen. */
  open: boolean
  /** A section / action to focus (e.g. a sync conflict, the panel password), from the address or a link. */
  focusAction?: string
  onFocusHandled: () => void
  onNotify: (msg: string, isError?: boolean) => void
  /** Closes the settings center. */
  onClose: () => void
  /** Switches the settings center to another tab. */
  setTab: (id: string) => void
  /** The shell's auth status (/api/auth/status, normalized). */
  authStatus: any | null
  /** Settings that affect the session changed (re-check authentication). */
  onUpdated: () => void
}

/** What a tab's visibility check can look at. */
export interface SettingsVisibilityEnv {
  /** Backend module manifests (GET /api/modules); empty until loaded. */
  manifests: { id: string; kind: string; enabled: boolean }[]
  /** Whether a feature / module is enabled on this device. */
  enabled: (id: string) => boolean
  /** The shell has an extensions center of its own (WorkbenchShellOptions.ConnectorsCenter). */
  hasConnectorsCenter: boolean
  /** The host serves plugins / external connectors. */
  extensions: boolean
}

/** A page in the settings center: one of the kernel's, or contributed by the distribution. */
export interface SettingsTab {
  id: string
  label: string
  /** Group heading in the tab list (default 「面板」). */
  group?: string
  icon?: ComponentType<{ className?: string }>
  /** Pane header (default: label). */
  title?: string
  description?: string
  syncBadge?: SettingsBadge
  /** Position within the group (kernel tabs use 10, 20, …). */
  order?: number
  /** Listed only when this returns true. */
  visible?: (env: SettingsVisibilityEnv) => boolean
  /** The pane (a lazy component is fine: it renders inside Suspense). */
  Pane?: ComponentType<SettingsPaneProps>
  /** Older form of Pane (kept for distributions written against v0.3). */
  render?: (ctx: { close: () => void; notify: (msg: string, isError?: boolean) => void }) => ReactNode
  /** Ignored since v0.4 (the center has one size and can be maximized). */
  maxWidth?: number
}

/** A module's own settings, listed in the 「模块设置」 group while the module is enabled. */
export interface ModuleSettingsDef {
  id: string
  description: string
  syncBadge?: SettingsBadge
  /** Self-contained pane: loads and saves its own data (lazy is fine). */
  Pane: ComponentType
}

/** How the general tab changes the panel password (backends differ). */
export interface PanelPasswordApi {
  save: (password: string) => Promise<void>
  /** Turns password protection off; omitted when the backend cannot. */
  clear?: () => Promise<void>
  /** Name of the environment variable whose token protects the panel (status env_token_enabled). */
  envTokenName?: string
}

/** The distribution's part of the settings center (WorkbenchShellOptions.settings). */
export interface SettingsCenterConfig {
  /** Top bar title (default 「面板设置」). */
  title?: string
  /** Order of the tab groups; groups not listed follow, then 「模块设置」 and 「扩展与连接器设置」. */
  groups?: string[]
  /** Tabs to add; a tab with a kernel tab's ID replaces the fields it sets. */
  tabs?: SettingsTab[]
  /** Kernel tab IDs to leave out. */
  hide?: string[]
  /** Extra cards at the end of the general tab (in order). */
  generalSections?: ComponentType<SettingsPaneProps>[]
  /** Module settings panes (besides the declarations' SettingsPane and backend settings schemas). */
  moduleSettings?: ModuleSettingsDef[]
  /** Panel password endpoint (default: PUT /api/settings { new_password }). */
  password?: PanelPasswordApi
  /** Line under the module switches (default: where plugins are managed). */
  featuresFootnote?: ReactNode
  /**
   * Also offer switches for backend modules outside the feature catalog (PUT /api/modules/<id>/toggle).
   * createWorkbenchApp turns this on.
   */
  manifestSwitches?: boolean
}

/** What the shell passes to its settings center. */
export interface SettingsCenterProps {
  open: boolean
  initialTab: string
  /** A section / action to focus (e.g. a sync conflict, the panel password). */
  focusAction?: string
  onFocusHandled?: () => void
  authStatus: any | null
  onClose: () => void
  /** Settings that affect the session changed (re-check authentication). */
  onUpdated: () => void
  onNotify: (msg: string, opts?: any) => void
  /** The tab on screen changed (the shell keeps "#settings/<tab>" in step). */
  onTabChange?: (id: string) => void
}

/** The shell's environment for the settings center. */
export interface KernelSettingsEnv {
  brand: BrandPayload
  modules: WorkbenchModuleUI[]
  broker: WorkbenchBrokerRuntime
  /** WorkbenchShellOptions.settingsTabs (same as config.tabs). */
  extraTabs: SettingsTab[]
  extensions: boolean
  events: LiveEventClient
  makeContext: (moduleId: string) => WorkbenchModuleContext
  config: SettingsCenterConfig
  hasConnectorsCenter: boolean
}
