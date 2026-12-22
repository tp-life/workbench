import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, Plus } from 'lucide-react'
import type { HostUIApi, MediaServiceApi, RouteTarget, WorkbenchLiveEvent } from '@workbench/sdk'
import type { WorkbenchBrokerRuntime } from '../broker'
import { kernelBrokerPort } from './brokerPort'
import { configurePluginHost, type CommandItem, type ShellApi } from './host'
import { pluginIcon } from './icons'
import { currentTheme } from './runtime'
import { PluginWidget } from './PluginWidget'
import { extKey, getPluginContext, pagePlugins, usePlugins } from './store'

/*
 * Runs the plugin / connector runtime inside the kernel shell: configures the host seam from the
 * shell's own services (router, toasts, confirm dialogs, media, live events, command palette,
 * broker) and offers the rail entries, home widgets and the extension center settings pane.
 */

export interface KernelPluginHostOptions {
  keyPrefix: string
  broker: WorkbenchBrokerRuntime
  ui: HostUIApi
  media: MediaServiceApi
  route: RouteTarget
  navigate: (t: RouteTarget) => void
  subscribeLive: (cb: (ev: WorkbenchLiveEvent) => void) => () => void
  registerCommands: (group: string, items: CommandItem[]) => () => void
  openSettings: (tab?: string, ref?: string) => void
}

let extensionsFocus: string | undefined
const focusListeners = new Set<() => void>()

function setExtensionsFocus(f?: string) {
  extensionsFocus = f
  focusListeners.forEach((l) => l())
}

/** Configures the plugin host seam; call once in the shell (re-renders refresh the captured services). */
export function useKernelPluginHost(o: KernelPluginHostOptions) {
  const ref = useRef(o)
  ref.current = o
  const configured = useRef(false)
  if (!configured.current) {
    configured.current = true
    const notify: ShellApi['notify'] = (msg, opts) => {
      const error = opts === true || (typeof opts === 'object' && !!opts?.error)
      const link = typeof opts === 'object' && opts ? opts.link : undefined
      ref.current.ui.toast({
        message: msg,
        tone: error ? 'error' : 'ok',
        link: link?.module ? { module: link.module, tab: link.tab, ref: link.ref } : undefined,
        actionLabel: typeof opts === 'object' && opts ? opts.actionLabel : undefined,
      })
    }
    const openConnectors = (tab?: string) => {
      setExtensionsFocus(tab)
      ref.current.openSettings('extensions')
    }
    configurePluginHost({
      keyPrefix: o.keyPrefix,
      broker: kernelBrokerPort(o.broker),
      confirm: (opts) => ref.current.ui.confirm({ ...opts, extraCheck: opts.extraCheck }),
      toast: (input) => {
        const t = typeof input === 'string' ? { message: input } : input
        ref.current.ui.toast({
          message: t.message,
          tone: 'tone' in t ? t.tone : undefined,
          link: 'link' in t && t.link?.module ? { module: t.link.module, tab: t.link.tab, ref: t.link.ref } : undefined,
          actionLabel: 'actionLabel' in t ? t.actionLabel : undefined,
          durationMs: 'duration' in t ? t.duration : undefined,
        })
      },
      openPluginDrawer: (plugin, opts) => {
        let host: HTMLDivElement | null = null
        let cleanup: void | (() => void)
        const close = ref.current.ui.openDrawer({
          title: opts.title,
          subtitle: opts.subtitle || plugin.name,
          width: opts.width,
          render: ({ close }) => (
            <div
              ref={(el) => {
                if (el && el !== host) {
                  host = el
                  // The drawer content is the plugin's: mounted into a plain container it owns.
                  const ctx = getPluginContext(plugin.id)
                  if (ctx) cleanup = opts.mount({ container: el, ctx, theme: currentTheme(), data: { close } })
                } else if (!el && host) {
                  if (typeof cleanup === 'function') cleanup()
                  host = null
                  opts.onClose?.()
                }
              }}
            />
          ),
        })
        return close
      },
      openLink: (l) => {
        if (!l?.module) return
        ref.current.navigate({ module: l.module, tab: l.tab, ref: l.ref })
      },
      route: {
        read: () => ({ module: ref.current.route.module || null, tab: ref.current.route.tab || '' }),
        write: (module, tab) => ref.current.navigate({ module, tab }),
      },
      media: {
        api: () => {
          const m = ref.current.media
          return {
            playMain: (t: any, opts?: { startAt?: number }) => m.playMain(t, opts),
            toggle: () => m.toggleMain(),
            pause: () => m.pauseMain(),
            close: () => m.closeMain(),
            playAmbient: (t: any) => m.playAmbient(t),
            toggleAmbient: () => (m.ambientPlaying ? m.stopAmbient() : m.ambientTrack && m.playAmbient(m.ambientTrack)),
            stopAmbient: () => m.stopAmbient(),
            setAmbientVolume: (v: number) => m.setAmbientVolume(v),
            setAutoDuck: (on: boolean) => m.setAutoDuck(on),
            playSfx: (input?: any) => m.playSfx(typeof input === 'string' ? (input as 'chime' | 'done') : input?.preset),
          }
        },
        snapshot: () => {
          const m = ref.current.media
          return {
            available: true,
            mainTrack: m.mainTrack,
            mainStatus: m.mainStatus,
            playing: m.mainStatus === 'playing',
            ambientTrack: m.ambientTrack,
            ambientPlaying: m.ambientPlaying,
            ambientVolume: m.ambientVolume,
            autoDuck: m.autoDuck,
            ducked: m.ducked,
            volume: m.volume,
          }
        },
        subscribe: () => () => {},
      },
      useLiveEvent: (handler) => {
        const h = useRef(handler)
        h.current = handler
        useEffect(() => ref.current.subscribeLive((ev) => h.current(ev)), [])
      },
      useRegisterCommands: (group, items) => {
        useEffect(() => ref.current.registerCommands(group, items), [group, items])
      },
      useShell: () => ({
        notify,
        confirm: (state) => {
          void ref.current.ui
            .confirm({
              title: state.title,
              description: state.description,
              impacts: state.impactItems,
              impactTitle: state.impactTitle,
              confirmLabel: state.confirmLabel,
              tone: state.danger ? 'danger' : 'primary',
              extraCheck: state.options?.[0] ? { label: state.options[0].label, riskHint: state.options[0].hint, defaultChecked: state.options[0].defaultChecked } : undefined,
            })
            .then((r) => {
              if (!r.confirmed) return state.onCancel?.()
              return state.onConfirm(state.options?.[0] ? { [state.options[0].id]: r.extraChecked } : {})
            })
        },
        module: ref.current.route.module,
        openConnectors,
        openPanelSettings: (tab) => ref.current.openSettings(tab),
      }),
    })
  }
}

/** Rail entries of enabled plugins / connectors with a page. */
export function usePluginRail(): { id: string; title: string; Icon: any }[] {
  const state = usePlugins()
  return useMemo(() => pagePlugins(state).map((p) => ({ id: p.id, title: p.manifest.contributes?.page?.title || p.name, Icon: pluginIcon(p) })), [state])
}

/** IDs of plugin / connector pages (route modules that belong to the plugin runtime). */
export function usePluginPageIds(): Set<string> {
  const state = usePlugins()
  return useMemo(() => new Set(pagePlugins(state).map((p) => p.id)), [state])
}

/** Home block "plugin:<id>:<widget>" / "connector:<id>:<widget>". */
export function isExtensionBlock(id: string): boolean {
  return /^(plugin|connector):[^:]+:.+$/.test(id)
}

export function ExtensionHomeWidget({ blockId, editing, span, inSide }: { blockId: string; editing: boolean; span: number; inSide: boolean }) {
  const state = usePlugins()
  for (const p of state.plugins) {
    const prefix = `${extKey(p)}:`
    if (!blockId.startsWith(prefix)) continue
    const w = p.manifest.contributes?.widgets?.find((x) => x.id === blockId.slice(prefix.length))
    if (w) return <PluginWidget plugin={p} widget={w} runtime={state.runtime[p.id]} editing={editing} span={span} inSide={inSide} />
  }
  return null
}

/** Widget title for a home block (the backend only knows the ID). */
export function useExtensionBlockTitle(): (blockId: string) => string | undefined {
  const state = usePlugins()
  return useCallback(
    (blockId: string) => {
      for (const p of state.plugins) {
        const prefix = `${extKey(p)}:`
        if (blockId.startsWith(prefix)) return p.manifest.contributes?.widgets?.find((x) => x.id === blockId.slice(prefix.length))?.title
      }
      return undefined
    },
    [state.plugins],
  )
}

const PluginsPanel = lazy(() => import('./PluginsPanel').then((m) => ({ default: m.PluginsPanel })))
const AddConnectorWizard = lazy(() => import('./DynamicConnectors').then((m) => ({ default: m.AddConnectorWizard })))
const DynamicConnectorDetail = lazy(() => import('./DynamicConnectors').then((m) => ({ default: m.DynamicConnectorDetail })))
const DynamicConnectorListItem = lazy(() => import('./DynamicConnectors').then((m) => ({ default: m.DynamicConnectorListItem })))

const spinner = <Loader2 className="m-5 h-4 w-4 animate-spin text-muted" />

/** Extension center (settings tab): frontend plugins and dynamic external connectors. */
export function ExtensionsPane({ notify }: { notify: (msg: string, isError?: boolean) => void }) {
  const [, tick] = useState(0)
  useEffect(() => {
    const l = () => tick((n) => n + 1)
    focusListeners.add(l)
    return () => {
      focusListeners.delete(l)
    }
  }, [])
  const focus = extensionsFocus
  const [section, setSection] = useState<'plugins' | 'connectors'>(focus?.startsWith('connector:') ? 'connectors' : 'plugins')
  const [selected, setSelected] = useState<string>(focus === 'connector:new' ? 'add' : focus?.startsWith('connector:') ? focus.slice(10) : '')
  useEffect(() => {
    if (focus?.startsWith('connector:')) {
      setSection('connectors')
      setSelected(focus === 'connector:new' ? 'add' : focus.slice(10))
    } else if (focus) setSection('plugins')
  }, [focus])
  const { connectors } = usePlugins()
  const current = connectors.find((c) => c.id === selected)
  return (
    <div className="flex min-h-[420px] flex-col gap-3">
      <div className="flex gap-1">
        {(
          [
            ['plugins', '前端插件'],
            ['connectors', '外部连接器'],
          ] as const
        ).map(([id, label]) => (
          <button key={id} type="button" className={`ui-btn ${section === id ? 'ui-btn-primary' : ''}`} onClick={() => setSection(id)}>
            {label}
          </button>
        ))}
      </div>
      <Suspense fallback={spinner}>
        {section === 'plugins' ? (
          <PluginsPanel focus={focus?.startsWith('plugin:') ? focus.slice(7) : undefined} />
        ) : (
          <div className="flex min-h-0 flex-1 flex-col gap-3 md:flex-row">
            <div className="flex shrink-0 flex-col gap-1 md:w-52">
              {connectors.map((c) => (
                <DynamicConnectorListItem key={c.id} c={c} active={selected === c.id} onSelect={() => setSelected(c.id)} />
              ))}
              <button
                type="button"
                onClick={() => setSelected('add')}
                className={`flex items-center gap-1.5 rounded-lg border border-dashed px-3 py-2 text-left text-xs ${selected === 'add' ? 'border-primary text-primary' : 'border-hairline text-muted'}`}
              >
                <Plus className="h-3.5 w-3.5" /> 添加外部连接器
              </button>
            </div>
            <div className="min-w-0 flex-1">
              {selected === 'add' || !current ? (
                <AddConnectorWizard onDone={(id) => setSelected(id)} onCancel={() => setSelected(connectors[0]?.id || '')} onNotify={notify} />
              ) : (
                <DynamicConnectorDetail key={current.id} c={current} onRemoved={() => setSelected('')} onNotify={notify} />
              )}
            </div>
          </div>
        )}
      </Suspense>
    </div>
  )
}
