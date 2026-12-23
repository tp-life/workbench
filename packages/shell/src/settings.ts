/*
 * "@workbench/shell/settings": the settings center and its panes. A separate entry so that a
 * distribution's main bundle only holds the lazy SettingsCenterLazy wrapper from "@workbench/shell";
 * import from here inside lazily loaded code (a settings tab of your own, for instance).
 */
export { SettingsCenter, KERNEL_SETTINGS_TABS, resolveSettingsTabs } from './settings/SettingsCenter'
export { GeneralPane, kernelPasswordApi } from './settings/GeneralPane'
export { FeaturesPane } from './settings/FeaturesPane'
export { ModuleSchemaPane, type BackendManifest, type BackendSettingField } from './settings/ModuleSchemaPane'
export { ExtensionSettingsPane } from './settings/ExtensionSettingsPane'
export {
  SyncSettingsPane,
  type SyncSettingsPaneProps,
  type SyncModuleMeta,
  type SyncModuleCopy,
  type SyncPaneCopy,
  type SyncSettings,
  type SyncConflictView,
} from './SyncSettingsPane'
export { SyncConflictDialog } from './SyncConflictDialog'
export { AISettingsPane, type AISettingsPaneProps } from './AISettingsPane'
export { APITokensPane, tokenApi, type APIToken, type APITokenScope, type APITokensPaneProps } from './APITokensPane'
export { ModuleDataExplorer, ModuleDataPane, type ModuleCollectionStat } from './ModuleDataPane'
export { CapabilityBusPanel, type CapabilityBusPanelProps, type CapabilityProbe } from './CapabilityBusPanel'
export type * from './settings/types'
