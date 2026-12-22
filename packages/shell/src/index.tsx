import React from 'react'
import { createRoot } from 'react-dom/client'
import '@workbench/ui/styles.css'
import type { BrandPayload, WorkbenchModuleUI } from '@workbench/sdk'
import { WorkbenchRoot, type SettingsTab } from './ShellApp'

export { WorkbenchRoot, type SettingsTab } from './ShellApp'
export { APITokensPane, tokenApi, type APIToken, type APITokenScope, type APITokensPaneProps } from './APITokensPane'
export { ModuleDataPane, type ModuleCollectionStat } from './ModuleDataPane'
export { MediaProvider, useMedia } from './media'
export { HostUIProvider, useHostUI } from './hostUI'
export { WorkbenchBrokerRuntime } from './broker'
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
export { isMac, modKey } from './platform'

export interface CreateWorkbenchOptions {
  modules?: WorkbenchModuleUI[]
  brandOverride?: Partial<BrandPayload>
  /** Host-specific settings pages appended to the settings center (e.g. desktop, SSH keys). */
  extraSettingsTabs?: SettingsTab[]
}

export function createWorkbenchApp(options: CreateWorkbenchOptions = {}) {
  const modules = options.modules || []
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
