import { lazy } from 'react'
import React from 'react'
import { createRoot } from 'react-dom/client'
import '@workbench/ui/styles.css'
import type { BrandPayload, WorkbenchModuleUI } from '@workbench/sdk'
import { WorkbenchRoot, type SettingsTab } from './ShellApp'
import { configureRouting } from './services/routing'

export { WorkbenchRoot, type SettingsTab } from './ShellApp'
export { APITokensPane, tokenApi, type APIToken, type APITokenScope, type APITokensPaneProps } from './APITokensPane'
export { ModuleDataPane, type ModuleCollectionStat } from './ModuleDataPane'
export { MediaProvider, useMedia } from './media'
export {
  ConfirmModal,
  HostUIProvider,
  configureHostUI,
  hostConfirm,
  hostOpenPluginDrawer,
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
export { SlotActionBar, SlotCardHost } from './SlotHost'
export { CapabilityBusPanel } from './CapabilityBusPanel'
export { ModuleSidebarLayout, SidebarNav, type SidebarNavItem } from './ModuleSidebarLayout'
export { SyncSettingsPane, type SyncSettingsPaneProps, type SyncModuleMeta } from './SyncSettingsPane'
export {
  AISettingsPane,
  aiApi,
  streamSSE,
  streamEvents,
  MODEL_PRESETS,
  TTS_PRESETS,
  type AISettingsPaneProps,
  type AIVoicePreviewer,
  type AISettings,
  type AIProvider,
  type AIMessage,
} from './AISettingsPane'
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
  NoteRefHandler,
  NoteRefItem,
  NoteSnapshotPayload,
} from './plugins/types'

export { isMac, modKey } from './platform'

export interface CreateWorkbenchOptions {
  modules?: WorkbenchModuleUI[]
  brandOverride?: Partial<BrandPayload>
  /** Host-specific settings pages appended to the settings center (e.g. desktop, SSH keys). */
  extraSettingsTabs?: SettingsTab[]
}

export function createWorkbenchApp(options: CreateWorkbenchOptions = {}) {
  const modules = options.modules || []
  // The modules' pages are the shell's routes ("#<id>/<tab>"); "workspace" is the overview.
  configureRouting({ modules: () => ['workspace', ...modules.map((m) => m.id)] })
  return {
    mount(selectorOrEl: string | HTMLElement = '#root') {
      const target =
        typeof selectorOrEl === 'string' ? document.querySelector<HTMLElement>(selectorOrEl) : selectorOrEl
      if (!target) {
        throw new Error(`Workbench mount target not found: ${String(selectorOrEl)}`)
      }
      const root = createRoot(target)
      root.render(<WorkbenchRoot modules={modules} brandOverride={options.brandOverride} extraSettingsTabs={options.extraSettingsTabs} />)
      return root
    },
  }
}

// ---------------------------------------------------------------- shell services (kernel v0.4)
export { authLostEvent, configureShellHost, isDesktop, pageNotificationsEnabled, shellApi, wsUrl, type ApiFetch, type ApiInit as ShellApiInit, type ShellHostConfig } from './services/host'
export {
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
