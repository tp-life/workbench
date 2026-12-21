import React, { useEffect, useRef, useState } from 'react'
import { Sparkles } from 'lucide-react'
import type { CardSlotContribution, CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'

/**
 * SlotActionBar renders typed cross-module actions contributed to `slot`.
 * When no enabled module contributes a matching action, it returns `null` (zero orphan UI).
 */
export function SlotActionBar<TPayload = any>({
  slot,
  payload,
  ctx,
  compact = false,
}: {
  slot: string
  payload: TPayload
  ctx: WorkbenchModuleContext
  compact?: boolean
}) {
  const [, setTick] = useState(0)
  const [busyId, setBusyId] = useState<string | null>(null)

  useEffect(() => {
    return ctx.slots.subscribe(() => setTick((t) => t + 1))
  }, [ctx.slots])

  const actions = ctx.slots.getActions<TPayload>(slot, payload)
  if (actions.length === 0) return null

  return (
    <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
      {actions.map((act) => {
        const actionKey = `${act.contributorId}:${act.id}`
        const running = busyId === actionKey
        return (
          <button
            key={actionKey}
            type="button"
            className="ui-btn"
            disabled={running}
            style={compact ? { height: 28, fontSize: 12, padding: '0 10px' } : undefined}
            onClick={async () => {
              setBusyId(actionKey)
              try {
                await act.run(payload, ctx)
              } catch (err: any) {
                ctx.ui.toast({ tone: 'error', message: err?.message || '跨模块动作执行失败' })
              } finally {
                setBusyId(null)
              }
            }}
          >
            <Sparkles size={compact ? 12 : 13} />
            <span>{act.label}</span>
          </button>
        )
      })}
    </div>
  )
}

function ShadowCardContainer<TPayload = any>({
  card,
  payload,
  ctx,
}: {
  card: CardSlotContribution<TPayload>
  payload: TPayload
  ctx: WorkbenchModuleContext
}) {
  const hostRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const el = hostRef.current
    if (!el) return
    const shadow = el.shadowRoot || el.attachShadow({ mode: 'open' })
    shadow.innerHTML = ''

    const styleEl = document.createElement('style')
    styleEl.textContent = `
      :host {
        display: block;
        color: var(--color-ink);
        font-family: var(--font-sans, system-ui, -apple-system, sans-serif);
        font-size: 13px;
      }
      *, *::before, *::after { box-sizing: border-box; }
      ${card.shadowCss || ''}
    `
    const bodyEl = document.createElement('div')
    shadow.appendChild(styleEl)
    shadow.appendChild(bodyEl)

    let cleanup: CleanupFn | void
    try {
      cleanup = card.mount(shadow, bodyEl, payload, ctx)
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

  return (
    <div className="ui-card" style={{ padding: '14px 16px' }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          marginBottom: 8,
          fontSize: 13,
          fontWeight: 600,
        }}
      >
        <span>{card.title}</span>
        <span className="font-mono" style={{ fontSize: 11, color: 'var(--color-muted)' }}>
          {card.contributorId}
        </span>
      </div>
      <div ref={hostRef} />
    </div>
  )
}

/**
 * SlotCardHost mounts Level 2 cross-module or ESM plugin cards inside an isolated ShadowRoot.
 * Returns `null` when no enabled contributor targets `slot`.
 */
export function SlotCardHost<TPayload = any>({
  slot,
  payload,
  ctx,
}: {
  slot: string
  payload: TPayload
  ctx: WorkbenchModuleContext
}) {
  const [, setTick] = useState(0)

  useEffect(() => {
    return ctx.slots.subscribe(() => setTick((t) => t + 1))
  }, [ctx.slots])

  const cards = ctx.slots.getCards<TPayload>(slot, payload)
  if (cards.length === 0) return null

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      {cards.map((card) => (
        <ShadowCardContainer
          key={`${card.contributorId}:${card.id}`}
          card={card}
          payload={payload}
          ctx={ctx}
        />
      ))}
    </div>
  )
}
