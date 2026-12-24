import { useEffect, useMemo, useReducer } from 'react'
import type { ActionSlotContribution, BlockSlotContribution, DeclaredSlotSpec, PanelSlotContribution, SlashSlotContribution, WorkbenchModuleContext } from '@workbench/sdk'
import { getSlotHostBroker } from './slotBroker'

/*
 * Declarative slot & capability hooks (v0.5). Inside a workbench shell they read the shell's broker
 * (and wake `onSlot:<slot>` plugins); outside one, the `ctx` a host passes. They re-render when the
 * broker changes (contributions, feature switches, topology), so a container shows exactly what the
 * enabled modules contribute right now.
 */

const noop = () => {}

function useBrokerTick(ctx?: WorkbenchModuleContext): number {
  const rt = getSlotHostBroker()
  const [tick, bump] = useReducer((n: number) => n + 1, 0)
  useEffect(() => (rt ? rt.subscribe(bump) : ctx ? ctx.slots.subscribe(bump) : noop), [rt, ctx])
  return tick
}

/** Enabled slash commands of a slash-command slot whose `when(meta)` matches. */
export function useSlotSlashItems(slotId: string, meta?: Record<string, any>, ctx?: WorkbenchModuleContext): SlashSlotContribution[] {
  const rt = getSlotHostBroker()
  const tick = useBrokerTick(ctx)
  useEffect(() => rt?.touchSlot(slotId), [rt, slotId])
  // meta is usually a fresh object per render: key the memo on its JSON-able content.
  const metaKey = safeKey(meta)
  return useMemo(
    () => (rt ? rt.getSlash<SlashSlotContribution>(slotId, meta) : ctx ? ctx.slots.getSlash(slotId, meta) : []),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [rt, ctx, slotId, metaKey, tick],
  )
}

/**
 * Enabled actions of an action / selection-action slot whose `when(payload)` matches, for containers
 * that render the buttons themselves (SlotActionBar renders a plain bar). `run(payload)` gets the
 * contributor's context.
 */
export function useSlotActions<TPayload = any>(slotId: string, payload?: TPayload, ctx?: WorkbenchModuleContext): ActionSlotContribution<TPayload>[] {
  const rt = getSlotHostBroker()
  const tick = useBrokerTick(ctx)
  useEffect(() => rt?.touchSlot(slotId), [rt, slotId])
  const payloadKey = safeKey(payload)
  return useMemo(
    () => (rt ? rt.getActions<ActionSlotContribution<TPayload>>(slotId, payload) : ctx ? (ctx.slots.getActions(slotId, payload) as ActionSlotContribution<TPayload>[]) : []),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [rt, ctx, slotId, payloadKey, tick],
  )
}

/** Enabled block types of a block slot. */
export function useSlotBlocks(slotId: string, ctx?: WorkbenchModuleContext): BlockSlotContribution[] {
  const rt = getSlotHostBroker()
  const tick = useBrokerTick(ctx)
  useEffect(() => rt?.touchSlot(slotId), [rt, slotId])
  return useMemo(
    () => (rt ? rt.getBlocks<BlockSlotContribution>(slotId) : ctx ? ctx.slots.getBlocks(slotId) : []),
    [rt, ctx, slotId, tick],
  )
}

/** Enabled panels of a panel slot whose `when(payload)` matches, in order. */
export function useSlotPanels<TPayload = any>(slotId: string, payload?: TPayload, ctx?: WorkbenchModuleContext): PanelSlotContribution<TPayload>[] {
  const rt = getSlotHostBroker()
  const tick = useBrokerTick(ctx)
  useEffect(() => rt?.touchSlot(slotId), [rt, slotId])
  const payloadKey = safeKey(payload)
  return useMemo(
    () => (rt ? rt.getPanels<PanelSlotContribution<TPayload>>(slotId, payload) : ctx ? (ctx.slots.getPanels(slotId, payload) as PanelSlotContribution<TPayload>[]) : []),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [rt, ctx, slotId, payloadKey, tick],
  )
}

/** The declared spec of a slot (null until its owner declared it). */
export function useDeclaredSlot(slotId: string, ctx?: WorkbenchModuleContext): DeclaredSlotSpec | null {
  const rt = getSlotHostBroker()
  useBrokerTick(ctx)
  return rt ? rt.getSlot(slotId) : ctx ? ctx.slots.getSlot(slotId) : null
}

/**
 * Whether a capability can be called right now (registered, provider enabled, backend gates met).
 * Pass the calling module's ctx to also require the caller to be enabled. Loads the backend
 * topology on first use.
 */
export function useCapabilityAvailable(capabilityId: string, ctx?: WorkbenchModuleContext): boolean {
  const rt = getSlotHostBroker()
  useBrokerTick(ctx)
  useEffect(() => {
    if (rt && !rt.getSnapshot().loaded) void rt.refreshTopology()
  }, [rt])
  if (ctx) return ctx.capabilities.isAvailable(capabilityId)
  return rt ? rt.isAvailable(capabilityId) : false
}

function safeKey(v: unknown): string {
  if (v == null) return ''
  try {
    return JSON.stringify(v)
  } catch {
    return String(Math.random())
  }
}
