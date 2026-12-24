import { Component, Suspense, useEffect, useReducer, useRef, useState, type ReactNode } from 'react'
import { Bookmark, FileText, Loader2, NotebookPen, Puzzle, Sparkles } from 'lucide-react'
import type { ActionSlotContribution, CardSlotContribution, CleanupFn, PanelSlotContribution, WorkbenchModuleContext } from '@workbench/sdk'
import { useSlotPanels } from './slotHooks'
import { getSlotHostBroker } from './slotBroker'
import { hostToast } from './services/hostUI'
import { PluginMount } from './plugins/PluginMount'
import { usePlugins, type MountFn } from './plugins/store'

/*
 * Slot hosts: typed cross-module / plugin actions (Level 1) and cards (Level 2) contributed to a
 * slot. Inside a workbench shell they read the shell's broker (and wake `onSlot:<slot>` plugins);
 * outside one, the `ctx` a host passes (ctx.slots). Both render nothing when no enabled module
 * contributes to the slot.
 */

export { setSlotHostBroker } from './slotBroker'

/** An action entry as the broker holds it: SDK contributions (run gets the contributor's ctx) or a host's own. */
type ActionEntry<T> = Omit<ActionSlotContribution<T>, 'run'> & { title?: string; run: (payload: T, ctx?: WorkbenchModuleContext) => unknown }

/** A plugin card the plugin runtime contributes (mounted through PluginMount), or an SDK ShadowRoot card. */
type PluginCardEntry = { id: string; contributorId: string; title: string; pluginId: string; mount: MountFn<any> }
type CardEntry<T> = PluginCardEntry | CardSlotContribution<T>

const noop = () => {}

function useSlotEntries<T>(kind: 'actions' | 'cards', slot: string, payload: unknown, ctx?: WorkbenchModuleContext): T[] {
  const rt = getSlotHostBroker()
  const [, bump] = useReducer((n: number) => n + 1, 0)
  useEffect(() => (rt ? rt.subscribe(bump) : ctx ? ctx.slots.subscribe(bump) : noop), [rt, ctx])
  useEffect(() => rt?.touchSlot(slot), [rt, slot])
  if (rt) return kind === 'actions' ? rt.getActions<T>(slot, payload) : rt.getCards<T>(slot, payload)
  if (ctx) return (kind === 'actions' ? ctx.slots.getActions(slot, payload) : ctx.slots.getCards(slot, payload)) as T[]
  return []
}

function slotIcon(name?: string) {
  switch ((name || '').toLowerCase()) {
    case 'notebook-pen':
    case 'notes':
      return NotebookPen
    case 'bookmark':
    case 'collect':
      return Bookmark
    case 'sparkles':
    case 'ai':
      return Sparkles
    case 'file-text':
      return FileText
    default:
      return Puzzle
  }
}

export interface SlotActionBarProps<TPayload> {
  slot: string
  payload?: TPayload
  /** The host's module context (needed only outside a workbench shell). */
  ctx?: WorkbenchModuleContext
  /** Icon buttons (`ui-icon-btn`) instead of small labelled buttons. */
  iconOnly?: boolean
  className?: string
}

/**
 * Typed cross-module & plugin actions of `slot`, as the shell's own `ui-btn` / `ui-icon-btn`
 * buttons (no foreign DOM in toolbars).
 */
export function SlotActionBar<TPayload = Record<string, unknown>>({ slot, payload, ctx, iconOnly = false, className = '' }: SlotActionBarProps<TPayload>) {
  const actions = useSlotEntries<ActionEntry<TPayload>>('actions', slot, payload, ctx)
  const [busyKey, setBusyKey] = useState<string | null>(null)
  if (actions.length === 0) return null

  return (
    <span className={`inline-flex items-center gap-1 ${className}`}>
      {actions.map((act) => {
        const key = `${act.contributorId}:${act.id}`
        const Icon = slotIcon(act.icon)
        const busy = busyKey === key
        const run = async () => {
          if (busy) return
          setBusyKey(key)
          try {
            await act.run(payload as TPayload, ctx)
          } catch (e: any) {
            hostToast({ message: `执行扩展动作「${act.label}」失败：${e?.message || String(e)}`, tone: 'error' })
          } finally {
            setBusyKey((cur) => (cur === key ? null : cur))
          }
        }
        if (iconOnly) {
          return (
            <button
              key={key}
              type="button"
              disabled={busy}
              onClick={run}
              title={act.title || `${act.label}（由 ${act.contributorId} 注入）`}
              aria-label={act.label}
              className="ui-icon-btn"
            >
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Icon className="h-4 w-4" />}
            </button>
          )
        }
        return (
          <button key={key} type="button" disabled={busy} onClick={run} title={act.title || `由 ${act.contributorId} 注入到 ${slot}`} className="ui-btn ui-btn-sm">
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Icon className="h-3.5 w-3.5" />}
            <span>{act.label}</span>
          </button>
        )
      })}
    </span>
  )
}

export interface SlotCardHostProps<TPayload> {
  slot: string
  payload?: TPayload
  /** The host's module context (needed only outside a workbench shell). */
  ctx?: WorkbenchModuleContext
  className?: string
}

/** Cards contributed to `slot`, each isolated (plugin cards in their plugin's mount, SDK cards in a ShadowRoot). */
export function SlotCardHost<TPayload = Record<string, unknown>>({ slot, payload, ctx, className = '' }: SlotCardHostProps<TPayload>) {
  const cards = useSlotEntries<CardEntry<TPayload>>('cards', slot, payload, ctx)
  const { plugins } = usePlugins()
  if (cards.length === 0) return null

  return (
    <div className={`space-y-3 ${className}`}>
      {cards.map((card) => {
        const key = `${card.contributorId}:${card.id}`
        if ('pluginId' in card) {
          const p = plugins.find((x) => x.id === card.pluginId)
          if (!p || !p.enabled) return null
          return (
            <CardFrame key={key} title={card.title} badge={p.name}>
              <PluginMount plugin={p} mount={card.mount} data={payload} label={card.title} />
            </CardFrame>
          )
        }
        return (
          <CardFrame key={key} title={card.title} badge={card.contributorId}>
            <ShadowCard card={card} payload={payload as TPayload} ctx={ctx} />
          </CardFrame>
        )
      })}
    </div>
  )
}

function CardFrame({ title, badge, children }: { title: string; badge: string; children: ReactNode }) {
  return (
    <section className="overflow-hidden rounded-xl border border-hairline bg-canvas p-3 shadow-xs [contain:layout_paint]">
      <div className="mb-2 flex items-center justify-between gap-2">
        <span className="truncate text-[12px] font-semibold text-ink">{title}</span>
        <span className="shrink-0 rounded bg-surface-sunken px-1.5 py-px text-[10.5px] text-muted">{badge}</span>
      </div>
      {children}
    </section>
  )
}

/** An SDK card (CardSlotContribution) mounted into its own ShadowRoot. */
function ShadowCard<TPayload>({ card, payload, ctx }: { card: CardSlotContribution<TPayload>; payload: TPayload; ctx?: WorkbenchModuleContext }) {
  const hostRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const el = hostRef.current
    if (!el) return
    const shadow = el.shadowRoot || el.attachShadow({ mode: 'open' })
    shadow.innerHTML = ''
    const styleEl = document.createElement('style')
    styleEl.textContent = `
      :host { display: block; color: var(--color-ink); font-family: var(--font-sans, system-ui, -apple-system, sans-serif); font-size: 13px; }
      *, *::before, *::after { box-sizing: border-box; }
      ${card.shadowCss || ''}
    `
    const bodyEl = document.createElement('div')
    shadow.appendChild(styleEl)
    shadow.appendChild(bodyEl)

    let cleanup: CleanupFn | void
    try {
      // The broker binds the contributing module's context; `ctx` is only the fallback outside a shell.
      cleanup = card.mount(shadow, bodyEl, payload, ctx as WorkbenchModuleContext)
    } catch (err: any) {
      bodyEl.textContent = err?.message || '卡片渲染异常'
    }
    return () => {
      if (typeof cleanup === 'function') {
        try {
          cleanup()
        } catch {
          // ignore cleanup errors
        }
      }
      shadow.innerHTML = ''
    }
  }, [card, ctx, payload])

  return <div ref={hostRef} />
}

// ---------------------------------------------------------------- panels (v0.5)

class PanelBoundary extends Component<{ title: string; children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    if (this.state.failed) return <div className="ui-card px-3 py-2 text-[12px] text-muted">「{this.props.title}」加载失败</div>
    return this.props.children
  }
}

export interface SlotPanelsProps<TPayload> {
  slot: string
  payload: TPayload
  /** The host's module context (needed only outside a workbench shell). */
  ctx?: WorkbenchModuleContext
  /** Wraps each panel (e.g. in the container's section card); default: as is. */
  wrap?: (panel: PanelSlotContribution<TPayload>, body: ReactNode) => ReactNode
}

/** Renders the enabled panels of a panel slot in order, each behind an error boundary. */
export function SlotPanels<TPayload = Record<string, unknown>>({ slot, payload, ctx, wrap }: SlotPanelsProps<TPayload>) {
  const panels = useSlotPanels<TPayload>(slot, payload, ctx)
  return (
    <>
      {panels.map((p) => {
        const Render = p.render
        const body = (
          <PanelBoundary title={p.title}>
            <Suspense fallback={<div className="ui-skeleton h-16 rounded-xl" />}>
              <Render payload={payload} ctx={ctx as WorkbenchModuleContext} />
            </Suspense>
          </PanelBoundary>
        )
        return <span key={`${p.contributorId}:${p.id}`} className="contents">{wrap ? wrap(p, body) : body}</span>
      })}
    </>
  )
}
