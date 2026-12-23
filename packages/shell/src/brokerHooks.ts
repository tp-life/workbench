import { useEffect, useSyncExternalStore } from 'react'
import type { BrokerSnapshot, WorkbenchBrokerRuntime } from './broker'

/** The merged broker topology; loads the backend part on first use. */
export function useBrokerSnapshot(rt: WorkbenchBrokerRuntime): BrokerSnapshot {
  useEffect(() => {
    if (!rt.getSnapshot().loaded) void rt.refreshTopology()
  }, [rt])
  return useSyncExternalStore(rt.subscribe, rt.getSnapshot, rt.getSnapshot)
}

/** Enabled action contributions of a slot (as contributed); wakes `onSlot:<slot>` plugins. */
export function useSlotActionEntries<T = any>(rt: WorkbenchBrokerRuntime, slotId: string, payload?: unknown): T[] {
  useEffect(() => rt.touchSlot(slotId), [rt, slotId])
  useSyncExternalStore(rt.subscribe, rt.getSnapshot, rt.getSnapshot)
  return rt.getActions<T>(slotId, payload)
}

/** Enabled card contributions of a slot (as contributed); wakes `onSlot:<slot>` plugins. */
export function useSlotCardEntries<T = any>(rt: WorkbenchBrokerRuntime, slotId: string, payload?: unknown): T[] {
  useEffect(() => rt.touchSlot(slotId), [rt, slotId])
  useSyncExternalStore(rt.subscribe, rt.getSnapshot, rt.getSnapshot)
  return rt.getCards<T>(slotId, payload)
}
