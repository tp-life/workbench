import { useEffect, useRef } from 'react'
import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { useEscape, useFocusTrap, useLatest, usePresence } from '@workbench/ui'
import { PluginMount } from '../../plugins/PluginMount'
import type { MountFn } from '../../plugins/store'
import type { PluginInfo } from '../../plugins/types'

export interface HostDrawerState {
  id: string
  title: string
  subtitle?: string
  width: number
  render?: (props: { close: () => void }) => ReactNode
  pluginMount?: {
    plugin: PluginInfo
    mount: MountFn<{ close: () => void }>
  }
  onClose?: () => void
}

interface Props {
  state: HostDrawerState | null
  onClose: () => void
}

/**
 * Root-level right slide-over drawer (`ctx.ui.openDrawer`).
 * Rendered by HostUIProvider at the root, outside the shell layout and outside any plugin ShadowRoot so neither
 * `overflow: hidden` nor local widget transforms clip or trap the drawer.
 */
export function HostDrawer({ state: live, onClose }: Props) {
  const state = useLatest(live)
  const { mounted, state: phase } = usePresence(Boolean(live), 160)
  const layerRef = useRef<HTMLDivElement | null>(null)
  const closeBtnRef = useRef<HTMLButtonElement | null>(null)

  const handleClose = () => {
    live?.onClose?.()
    onClose()
  }

  useEscape(Boolean(live), handleClose)
  useFocusTrap(layerRef, Boolean(live))

  useEffect(() => {
    if (!live) return
    const prev = document.activeElement as HTMLElement | null
    const t = window.setTimeout(() => closeBtnRef.current?.focus(), 30)
    return () => {
      window.clearTimeout(t)
      prev?.focus?.()
    }
  }, [live?.id])

  if (!mounted || !state) return null

  return (
    <div
      ref={layerRef}
      data-state={phase}
      className="ui-overlay fixed inset-0 z-[68] flex justify-end"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) handleClose()
      }}
    >
      <section
        role="dialog"
        aria-modal="true"
        aria-labelledby="host-drawer-title"
        style={{ width: `min(${state.width}px, 100vw)` }}
        className="ui-drawer-right flex h-[100dvh] max-w-full flex-col border-l border-hairline bg-canvas shadow-2xl"
      >
        <header className="flex shrink-0 items-start justify-between gap-3 border-b border-hairline bg-surface/60 px-5 py-3.5">
          <div className="min-w-0 flex-1">
            <h2 id="host-drawer-title" className="truncate text-[15px] font-semibold leading-6 text-ink">
              {state.title}
            </h2>
            {state.subtitle && <p className="mt-0.5 truncate text-[12px] text-muted">{state.subtitle}</p>}
          </div>
          <button
            ref={closeBtnRef}
            type="button"
            onClick={handleClose}
            aria-label="关闭抽屉"
            className="ui-icon-btn -mr-1 h-7 w-7 shrink-0"
          >
            <X className="h-4 w-4" />
          </button>
        </header>

        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          {state.pluginMount ? (
            <PluginMount
              plugin={state.pluginMount.plugin}
              mount={state.pluginMount.mount}
              data={{ close: handleClose }}
              fill
              label={state.title}
            />
          ) : (
            state.render?.({ close: handleClose })
          )}
        </div>
      </section>
    </div>
  )
}
