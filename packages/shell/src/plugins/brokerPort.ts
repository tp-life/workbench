import type { WorkbenchBrokerRuntime } from '../broker'
import type { PluginBrokerPort } from './host'
import { assetURL, currentTheme } from './runtime'
import { getPluginContext, getPluginsState } from './store'

/**
 * The plugin runtime's broker port on the kernel capability broker: plugin capabilities, guarded
 * calls and lazy activation go through WorkbenchBrokerRuntime; plugin slot cards are mounted into
 * the ShadowRoot the kernel slot host creates (with the plugin's style.css attached).
 */
export function kernelBrokerPort(rt: WorkbenchBrokerRuntime): PluginBrokerPort {
  return {
    provide: (providerId, spec, handler) => rt.provideAs(providerId, spec, handler),
    isAvailable: (id) => rt.isAvailable(id),
    onAvailabilityChange: (id, cb) => rt.onAvailabilityChange(id, cb),
    call: (id, input, opts) => rt.callAs(id, input, opts),
    contributeAction: (c) =>
      rt.slotsFor(c.contributorId).contributeAction({
        id: c.id,
        contributorId: c.contributorId,
        target: c.target,
        label: c.label,
        icon: c.icon,
        when: c.when,
        run: (payload) => c.run(payload),
      }),
    contributeCard: (c) =>
      rt.slotsFor(c.contributorId).contributeCard({
        id: c.id,
        contributorId: c.contributorId,
        target: c.target,
        title: c.title,
        when: c.when,
        mount: (shadowRoot, container, payload) => {
          const p = getPluginsState().plugins.find((x) => x.id === c.pluginId)
          const ctx = getPluginContext(c.pluginId)
          if (!p || !ctx) {
            container.textContent = '插件尚未就绪'
            return
          }
          if (p.manifest.style) {
            const link = document.createElement('link')
            link.rel = 'stylesheet'
            link.href = assetURL(p, p.manifest.style)
            shadowRoot.prepend(link)
          }
          return c.mount({ container, ctx, theme: currentTheme(), data: payload as any }) || undefined
        },
      }),
    setLazyWakeHooks: (hooks) => rt.setLazyWakeHooks(hooks),
  }
}
