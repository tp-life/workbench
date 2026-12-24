import { lazy, StrictMode, Suspense } from 'react'
import React from 'react'
import { createRoot } from 'react-dom/client'
import { LayoutGrid } from 'lucide-react'
import '@workbench/ui/styles.css'
import type { BrandPayload, WorkbenchModuleUI } from '@workbench/sdk'
import { addRouteAliases, configureRouting, routingHasModules } from './services/routing'
import { configureShellHost } from './services/host'
import { configureShellModules, shellModulesConfigured } from './layout/modules'
import { registerHomeBlock, type ColumnSpan } from './home/registry'
import { WorkbenchShell, type WorkbenchShellOptions } from './shell/WorkbenchShell'
import type { SettingsTab } from './settings/types'
import { contextResolver, iconByName } from './shell/moduleContext'
import { kernelBrokerPort } from './plugins/brokerPort'

export { WorkbenchShell, openTerminalEvent, type ConnectorsCenterProps, type OpenTerminalRequest, type WorkbenchShellOptions } from './shell/WorkbenchShell'
// The settings center is the shell's lazy default (SettingsCenterLazy; its code stays in its own chunk).
export type {
  KernelSettingsEnv,
  ModuleSettingsDef,
  PanelPasswordApi,
  SettingsBadge,
  SettingsCenterConfig,
  SettingsCenterProps,
  SettingsPaneProps,
  SettingsTab,
  SettingsVisibilityEnv,
} from './settings/types'
export { readSettingsRoute, settingsHref, SETTINGS_ROUTE } from './services/routing'
export { CornerDock } from './shell/CornerDock'
export { LockScreen } from './shell/LockScreen'
export { createModuleContext, moduleContextFor } from './shell/moduleContext'
// The settings panes themselves are in the "@workbench/shell/settings" entry (kept out of main bundles).
export { tokenApi, type APIToken, type APITokenScope } from './services/apiTokens'
export type { APITokensPaneProps } from './APITokensPane'
export type { CapabilityBusPanelProps, CapabilityProbe } from './CapabilityBusPanel'
export type { ModuleCollectionStat } from './ModuleDataPane'
export {
  ConfirmModal,
  HostModalOutlet,
  HostUIProvider,
  configureHostUI,
  hostConfirm,
  hostOpenPluginDrawer,
  hostOpenModal,
  hostOpenReactDrawer,
  hostToast,
  hostUI,
  listSceneWarnings,
  useHostNotify,
  useHostUI,
  type ConfirmOption,
  type ConfirmState,
  type HostConfirmOptions,
  type HostConfirmResult,
  type HostDrawerOptions,
  type HostDrawerState,
  type HostToastOptions,
  type HostUIConfig,
  type NotifyOptions,
  type SceneWarning,
  type ShellHostUIApi,
} from './services/hostUI'
export { WorkbenchBrokerRuntime, type BrokerCallAsOptions, type BrokerSnapshot, type SlotEntry } from './broker'
export { useBrokerSnapshot, useSlotActionEntries, useSlotCardEntries } from './brokerHooks'
export { SlotActionBar, SlotCardHost, SlotPanels, type SlotActionBarProps, type SlotCardHostProps, type SlotPanelsProps } from './SlotHost'
export { useCapabilityAvailable, useDeclaredSlot, useSlotActions, useSlotBlocks, useSlotPanels, useSlotSlashItems } from './slotHooks'
export { ModuleSidebarLayout, SidebarNav, type SidebarNavItem } from './ModuleSidebarLayout'
export type { SyncSettingsPaneProps, SyncModuleMeta, SyncModuleCopy, SyncPaneCopy, SyncSettings, SyncConflictView } from './SyncSettingsPane'
export { aiApi, streamSSE, streamEvents, MODEL_PRESETS, TTS_PRESETS, type AIVoicePreviewer, type AISettings, type AIProvider, type AIMessage } from './ai'
export type { AISettingsPaneProps } from './AISettingsPane'
export {
  applyThemeToDom,
  getSystemTheme,
  resolveTheme,
  useThemeController,
  type ResolvedTheme,
  type ThemePreference,
} from './theme'
export { isPageHidden, setDesktopHidden, subscribePageVisibility, usePageVisible } from './visibility'
// Runtime extensions: the frontend plugin / external connector runtime and its host seam.
export {
  configurePluginHost,
  hostKey,
  type PluginHostServices,
  type PluginBrokerPort,
  type PluginPageLayoutProps,
  type PluginNavItem,
  type ShellApi as PluginShellApi,
  type CommandItem as PluginCommandItem,
  type ConfirmState as PluginConfirmState,
  type UiLink as PluginUiLink,
} from './plugins/host'
export { kernelBrokerPort } from './plugins/brokerPort'
export { PluginPages, PluginRuntimeBridge, RightDockHost, setRightDockMode } from './plugins/PluginHost'
export { PluginWidget } from './plugins/PluginWidget'
export { PluginMount } from './plugins/PluginMount'
/** The plugin management panel as a lazy component (its own chunk; render it inside <Suspense>). */
export const PluginsPanelLazy = /* @__PURE__ */ lazy(() => import('./plugins/PluginsPanel').then((m) => ({ default: m.PluginsPanel })))
export { ExtensionsPane, ExtensionHomeWidget, isExtensionBlock } from './plugins/kernelBridge'
/** Managed connector UI (workbench-managed-v1) as lazy components (one chunk; render inside <Suspense>). */
export const ManagedInstallWizardLazy = /* @__PURE__ */ lazy(() => import('./plugins/ManagedConnectors').then((m) => ({ default: m.ManagedInstallWizard })))
export const ManagedRuntimePanelLazy = /* @__PURE__ */ lazy(() => import('./plugins/ManagedConnectors').then((m) => ({ default: m.ManagedRuntimePanel })))
export const ManagedPendingPanelLazy = /* @__PURE__ */ lazy(() => import('./plugins/ManagedConnectors').then((m) => ({ default: m.ManagedPendingPanel })))
export const ConnectorSourceTabsLazy = /* @__PURE__ */ lazy(() => import('./plugins/ManagedConnectors').then((m) => ({ default: m.ConnectorSourceTabs })))
export type { ConnectorAddSource } from './plugins/ManagedConnectors'
// Dynamic connector list / detail / add wizard, for distributions with their own connectors center
// (the kernel's extension center uses the same chunk).
export const AddConnectorWizardLazy = /* @__PURE__ */ lazy(() => import('./plugins/DynamicConnectors').then((m) => ({ default: m.AddConnectorWizard })))
export const DynamicConnectorDetailLazy = /* @__PURE__ */ lazy(() => import('./plugins/DynamicConnectors').then((m) => ({ default: m.DynamicConnectorDetail })))
export const DynamicConnectorListItemLazy = /* @__PURE__ */ lazy(() => import('./plugins/DynamicConnectors').then((m) => ({ default: m.DynamicConnectorListItem })))
export {
  usePlugins,
  refreshPlugins,
  refreshConnectors,
  getPluginsState,
  subscribePlugins,
  pagePlugins,
  extKey,
  isConnector,
  putConnector,
  type MountFn,
  type PluginRuntime,
  type PluginsState,
} from './plugins/store'
export { ensurePluginActivated, restartPlugin, currentTheme, assetURL, openConnectorsEvent } from './plugins/runtime'
export { pluginIcon } from './plugins/icons'
export { addSnapshotRefresher, refreshPluginSnapshots } from './plugins/snapshots'
export { SnapshotCard, decodeSnapshot, encodeSnapshot } from './plugins/SnapshotCard'
export type {
  PluginInfo,
  DynamicConnectorInfo,
  MountProps,
  SettingField,
  ConnectorInstallHints,
  ConnectorInstallMethod,
  ConnectorServiceRefInfo,
  ConnectorServiceSpec,
  ManagedConnectorInfo,
  ManagedProcessInfo,
  NoteRefHandler,
  NoteRefItem,
  NoteSnapshotPayload,
} from './plugins/types'

export { isMac, modKey } from './platform'

export interface CreateWorkbenchOptions extends Partial<WorkbenchShellOptions> {
  /** Prefix of local keys, Web Lock names and window events (default: the brand's storage prefix). */
  keyPrefix?: string
  /** @deprecated Use `brand`. */
  brandOverride?: Partial<BrandPayload>
  /** @deprecated Use `settingsTabs`. */
  extraSettingsTabs?: SettingsTab[]
  /** Sidebar group order (default: the modules' groups in declaration order). */
  sidebarGroups?: string[]
  /** Render inside React StrictMode. */
  strictMode?: boolean
}

const BRAND_DEFAULTS: BrandPayload = {
  app_id: 'workbench',
  app_name: '',
  version: '',
  session_cookie: 'workbench_session',
  storage_prefix: 'workbench',
  sync_prefix: 'workbench-sync',
  default_theme: 'system',
  profile: 'desktop',
  allow_exec: false,
  require_auth: false,
} as BrandPayload

/** Derives the shell's module table from the module declarations (unless the distribution set one). */
function deriveShellModules(modules: WorkbenchModuleUI[], groups?: string[]) {
  if (shellModulesConfigured()) return
  const derivedGroups = groups || Array.from(new Set(modules.map((m) => m.group).filter((g): g is string => !!g)))
  configureShellModules({
    home: { id: 'home', label: '工作台', sub: '所有模块的状态总览', icon: LayoutGrid, locked: true },
    modules: modules.map((m) => ({
      id: m.id,
      label: m.title,
      sub: m.subtitle || '',
      icon: m.iconComponent || iconByName(m.icon),
      group: m.group,
      mergedInto: m.mergedInto,
      isNew: m.isNew,
    })),
    groups: derivedGroups,
  })
}

/** Registers the declared modules' home blocks (contract v2 homeBlocks, v1 HomeWidgets). */
function registerDeclaredHomeBlocks(modules: WorkbenchModuleUI[], ctxFor: (id: string) => any) {
  let priority = 300
  for (const m of modules) {
    for (const b of m.homeBlocks || []) {
      const Comp = b.lazyComponent ? lazy(b.lazyComponent) : b.Component
      if (!Comp) continue
      registerHomeBlock({
        id: b.id,
        title: b.title,
        icon: b.icon,
        defaultSpan: (b.defaultSpan || 6) as ColumnSpan,
        priority: b.priority ?? priority++,
        requiresFeature: b.feature || m.id,
        defaultSide: b.side,
        render: ({ active, editing }) => (
          <Suspense fallback={null}>
            <Comp ctx={ctxFor(m.id)} span={(b.defaultSpan || 6) as any} active={active} editing={editing} />
          </Suspense>
        ),
      })
    }
    if (m.homeBlocks?.length) continue
    for (const [id, W] of Object.entries(m.HomeWidgets || {})) {
      registerHomeBlock({
        id,
        title: m.title,
        icon: m.iconComponent,
        defaultSpan: 6,
        priority: priority++,
        requiresFeature: m.id,
        render: () => <W ctx={ctxFor(m.id)} span={6} />,
      })
    }
  }
}

/** The settings center as a lazy component (its own chunk; the shell renders it inside Suspense). */
export const SettingsCenterLazy = /*#__PURE__*/ lazy(() => import('./settings/SettingsCenter').then((m) => ({ default: m.SettingsCenter })))

/**
 * A workbench app with the kernel's plugin slot cards: give it module declarations (and optionally
 * brand, settings tabs, overlays…) and mount it. Backend modules outside the feature catalog get a
 * switch in the settings center.
 */
export function createWorkbenchApp(options: CreateWorkbenchOptions = {}) {
  return createApp({ pluginBrokerPort: kernelBrokerPort, ...options, settings: { manifestSwitches: true, ...options.settings } })
}

/**
 * A workbench app whose plugin cards mount through PluginMount (the plugin runtime talks to the
 * broker directly), for a distribution that configures its own services first: the kernel's slot
 * card port is left out of its bundle.
 */
export function createWorkbenchHost(options: CreateWorkbenchOptions) {
  return createApp(options)
}

function createApp(options: CreateWorkbenchOptions) {
  const modules = options.modules || []
  if (options.keyPrefix) configureShellHost({ keyPrefix: options.keyPrefix })
  // The modules' pages are the shell's routes ("#<id>/<tab>").
  if (!routingHasModules()) configureRouting({ modules: () => ['home', ...modules.map((m) => m.id)] })
  // Declared merges (mergedInto) and the distribution's aliases.
  const merged = Object.fromEntries(modules.filter((m) => m.mergedInto).map((m) => [m.id, m.mergedInto as string]))
  if (Object.keys(merged).length || options.routeAliases) addRouteAliases({ ...merged, ...options.routeAliases })
  deriveShellModules(modules, options.sidebarGroups)
  const shellOptions: WorkbenchShellOptions = {
    SettingsCenter: SettingsCenterLazy,
    ...options,
    modules,
    settingsTabs: options.settingsTabs || options.extraSettingsTabs,
  }
  return {
    mount(selectorOrEl: string | HTMLElement = '#root') {
      const target =
        typeof selectorOrEl === 'string' ? document.querySelector<HTMLElement>(selectorOrEl) : selectorOrEl
      if (!target) {
        throw new Error(`Workbench mount target not found: ${String(selectorOrEl)}`)
      }
      const root = createRoot(target)
      const given = { ...options.brandOverride, ...options.brand }
      const start = (brand: BrandPayload) => {
        // Shell services key their local storage, locks and events by the brand's storage prefix.
        if (!options.keyPrefix) configureShellHost({ keyPrefix: brand.storage_prefix || brand.app_id || 'workbench' })
        if (brand.primary_color) {
          document.documentElement.style.setProperty('--color-primary', brand.primary_color)
          document.documentElement.style.setProperty('--color-primary-soft', `color-mix(in srgb, ${brand.primary_color} 14%, transparent)`)
        }
        if (!given.app_id && brand.app_name) document.title = brand.tagline ? `${brand.app_name} — ${brand.tagline}` : brand.app_name
        registerDeclaredHomeBlocks(modules, (id) => contextResolver(id))
        const shell = <WorkbenchShell options={shellOptions} brand={brand} />
        root.render(options.strictMode ? <StrictMode>{shell}</StrictMode> : shell)
      }
      if (given.app_id) start({ ...BRAND_DEFAULTS, ...given })
      else
        fetch('/api/brand')
          .then((r) => (r.ok ? r.json() : {}))
          .catch(() => ({}))
          .then((b) => start({ ...BRAND_DEFAULTS, ...b, ...given }))
      return root
    },
  }
}

// ---------------------------------------------------------------- shell services (kernel v0.4)
export { authLostEvent, configureShellHost, isDesktop, pageNotificationsEnabled, shellApi, wsUrl, type ApiFetch, type ApiInit as ShellApiInit, type ShellHostConfig } from './services/host'
export {
  addRouteAliases,
  canonicalModule,
  configureRouting,
  initialTab,
  installLegacyRedirects,
  isKnownModule,
  isPluginModule,
  linkHref,
  locationEvent,
  readHash,
  setKnownPluginPages,
  writeHash,
  type RouteAlias,
  type RouteParts,
  type RoutingConfig,
} from './services/routing'
export { startPolling, usePolling, type PollingOptions } from './services/polling'
export {
  LiveProvider,
  dispatchToModule,
  notifyModuleMounted,
  openLink,
  openPanelEvent,
  openRefEvent,
  openTask,
  openTaskEvent,
  resolveActivityLink,
  useLive,
  useLiveEvent,
  useModuleSummary,
  type ActivityItem,
  type Alert as LiveAlert,
  type ConnectorState,
  type LiveMessage,
  type LiveTask,
  type Metric as LiveMetric,
  type ModuleSummary,
  type OpenPanelRequest,
  type RuntimeState,
  type ServiceRuntime,
  type Tone as LiveTone,
  type UiLink,
  type WorkspaceBlockSpec,
  type WorkspaceLayout,
  type WorkspaceSummary,
} from './services/live'
export {
  FeaturesProvider,
  configureFeatures,
  useCapability,
  useFeatures,
  useHostInfo,
  useHostLabel,
  type Capability,
  type FeatureState,
  type FeaturesConfig,
  type HostInfo,
} from './services/features'
export { emitSettingsChanged, extensionSettingsTab, moduleSettingsTab, useSettingsChanged } from './services/settingsBus'
export {
  setCommandSearch,
  setCommands,
  useCommandRegistry,
  useRegisterCommands as useRegisterShellCommands,
  useRegisterSearch as useRegisterShellSearch,
  type CommandRegistrySnapshot,
  type ShellCommand,
  type ShellCommandSearch,
} from './services/commands'
export {
  AUTO_DUCK_RATIO,
  AudioPlayerProvider,
  PLAYBACK_RATES,
  canOpenAudioTrackSource,
  configureMedia,
  formatAudioTime,
  getSavedAudioPosition,
  getShellMediaApi as getAudioMediaApi,
  getShellMediaSnapshot as getAudioMediaSnapshot,
  openArticleSource,
  openAudioTrackSource,
  subscribeShellMedia as subscribeAudioMedia,
  useAudioPlayer,
  useAudioProgress,
  type AudioPlayerApi,
  type AudioProgress,
  type AudioStatus,
  type AudioTrack,
  type MediaTrack as AudioMediaTrack,
  type SavedAudioPosition,
  type SfxPreset,
  type ShellMediaSnapshot,
  type SynthPreset,
} from './services/media/audio'
export { VideoPlayerProvider, useVideoPlayer, type VideoDisplayMode, type VideoPlatform, type VideoPlayerApi, type VideoSlotRegistration, type VideoTrack } from './services/media/video'
export { AudioFloatingDock, VideoFloatingDock, configureMediaDocks, useHostLater, type DockLaterApi, type MediaDocksConfig } from './services/media/docks'
export {
  CoverThumb as MediaCoverThumb,
  InlineActiveProgress as AudioActiveProgress,
  ProgressScrubber as AudioProgressScrubber,
  VolumeControl as AudioVolumeControl,
} from './services/media/audioParts'
export { claimMediaPlayback, isAnyVoiceActive, onOtherMediaPlay, onVoiceActivityChange, reportVoiceActive, type MediaOwner } from './services/media/mediaBus'
export { ShellChromeProvider, openPaletteEvent, useModuleSettingsTab, useShellChrome, useShellLayout, type ShellChromeApi } from './services/chrome'
export {
  AlertsBar,
  CodeEditor,
  Markdown,
  ModuleDisabled,
  ModuleFooterSettings,
  PathPickButton,
  ShellLayout,
  ShellSidebarNav,
  ShellSlotActionBar,
  ShellSlotCardHost,
  chooseDirectory,
  configureShellComponents,
  useModuleLabel,
  type ChooseDirectoryOptions,
  type CodeEditorProps,
  type CodeLineMark,
  type MarkdownProps,
  type ModuleDisabledProps,
  type ModuleFooterSettingsProps,
  type PathPickButtonProps,
  type ShellComponents,
  type ShellLayoutProps,
} from './services/components'
export { AIStatusCard } from './AIStatusCard'
export { CapabilityNotice, CapabilityUnavailable } from './CapabilityUnavailable'

// ---------------------------------------------------------------- shell frame (kernel v0.4, C5)
export {
  AppShell,
  FrameFooterSettings,
  FrameLayout,
  FrameSidebarNav,
  homeSwitcherMeta,
  mergedSwitcherMeta,
  useInShellFrame,
  useSwitcherModules,
  type NavItem as ShellNavItem,
  type SwitcherMeta,
} from './layout/AppShell'
export { configureShellFrame, type ShellFrame } from './layout/frame'
export {
  builtinModuleIds,
  configureShellModules,
  connectorMeta,
  fallbackConnectorMeta,
  moduleKeywords,
  modulePageEnabled,
  paletteTags,
  shellHomeModule,
  shellModuleById,
  shellModuleGroups,
  shellModules,
  summaryOnlyModules,
  type ShellConnectorMeta,
  type ShellModuleMeta,
  type ShellModulesConfig,
} from './layout/modules'
export { CommandPalette } from './layout/CommandPalette'
export { RailMorePopover } from './layout/RailMorePopover'
export { NotificationBell, TaskTray } from './layout/TaskTray'
export { ActivityRow, SeverityIcon, TaskRow, TaskStatusIcon, useShellModuleLabel } from './layout/shared'
export {
  SIDEBAR_AUTO_PIN_LIMIT,
  applyOrder,
  moveTo,
  partitionSidebarModules,
  saveSidebarPrefs,
  useSidebarPrefs,
  type SidebarPrefs,
} from './layout/sidebarOrder'
export {
  AttachRuntimeLabel,
  RUNTIME_LABEL,
  ServicesPanel,
  attachChangeConfirm,
  controlService,
  fetchRuntime,
  runServiceActions,
  useConnectorStates,
  type RuntimeInfo,
  type ServiceAction,
} from './layout/ConnectorRuntime'
export { HomeModule, ModuleCard, StateChip } from './home/HomeModule'
export { ErrorToasts, NotificationCenter, SyncAlerts } from './home/NotificationCenter'
export { configureShellHome, shellHome, type HomeLeadBlock, type ShellHomeConfig } from './home/config'
export {
  buildCanonicalHomeOrder,
  getRegisteredHomeBlocks,
  isWidgetModule,
  normalizeColumnSpan,
  registerHomeBlock,
  type ColumnSpan,
  type HomeBlockRegistration,
  type HomeBlockRenderContext,
} from './home/registry'
