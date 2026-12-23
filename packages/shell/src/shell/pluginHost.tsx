import { formatTime } from '@workbench/ui'
import type { WorkbenchBrokerRuntime } from '../broker'
import { FrameLayout, FrameSidebarNav, type NavItem } from '../layout/AppShell'
import { useShellChrome } from '../services/chrome'
import { useRegisterCommands } from '../services/commands'
import { shellApi } from '../services/host'
import { hostConfirm, hostOpenPluginDrawer, hostToast, type HostToastOptions } from '../services/hostUI'
import { openLink, useLiveEvent, type UiLink } from '../services/live'
import { getShellMediaApi, getShellMediaSnapshot, subscribeShellMedia } from '../services/media/audio'
import { locationEvent, readHash, setKnownPluginPages, writeHash } from '../services/routing'
import { configurePluginHost, type PluginBrokerPort, type PluginPageLayoutProps, type ShellApi as PluginShellApi } from '../plugins/host'

/** A plugin page inside the shell frame: the module panel carries the page's own sub-views. */
function PluginPageLayout({ nav, meta, children }: PluginPageLayoutProps) {
  return (
    <FrameLayout
      bleed
      hideSidebar={!nav}
      nav={nav ? <FrameSidebarNav items={nav.items as NavItem[]} active={nav.active} onSelect={(id) => nav.onSelect(id)} /> : undefined}
      footer={nav ? meta : undefined}
      topbarExtra={!nav ? meta : undefined}
    >
      {children}
    </FrameLayout>
  )
}

let configuredFor: WorkbenchBrokerRuntime | null = null

/**
 * Wires the frontend plugin / external connector runtime to the shell services (API client, host UI,
 * media, routing, live stream, command registry, broker). The key prefix is the shell's
 * (configureShellHost), so local keys, Web Lock names and window events stay the distribution's.
 */
export function configureShellPluginHost(broker: WorkbenchBrokerRuntime, port: (b: WorkbenchBrokerRuntime) => PluginBrokerPort) {
  if (configuredFor === broker) return
  configuredFor = broker
  configurePluginHost({
    PageLayout: PluginPageLayout,
    api: shellApi,
    formatTime,
    broker: port(broker),
    media: { api: getShellMediaApi, snapshot: getShellMediaSnapshot, subscribe: subscribeShellMedia },
    confirm: hostConfirm,
    // Plugin-supplied links are passed through as before (the shell resolves a missing module).
    toast: (input) => hostToast(input as string | HostToastOptions),
    openPluginDrawer: hostOpenPluginDrawer,
    openLink: (l) => openLink(l as UiLink | undefined),
    route: { read: readHash, write: writeHash, event: locationEvent(), setKnownPluginPages },
    useLiveEvent,
    useRegisterCommands,
    // The shell chrome is a superset of the plugin shell API; its UiLink only types `module` as required.
    useShell: useShellChrome as unknown as () => PluginShellApi,
  })
}
