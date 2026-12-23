import { useEffect, useSyncExternalStore } from 'react'
import { shellApi as api } from '../services/host'
import { useLiveEvent } from '../services/live'
import { isPluginModule } from '../services/routing'
import { getPluginsState } from '../plugins/store'

/*
 * Plugin pages are saved as "plugin:<id>" (the backend workspace keeps such IDs even when the plugin is
 * disabled or not installed on this device); in the UI their module ID is the plain plugin ID.
 */
const PLUGIN_PREFIX = 'plugin:'
// Dynamic external connector pages are saved as "connector:<id>" (same module-ID namespace as plugins).
const CONNECTOR_PREFIX = 'connector:'
const fromSaved = (id: string) =>
  id.startsWith(PLUGIN_PREFIX) ? id.slice(PLUGIN_PREFIX.length) : id.startsWith(CONNECTOR_PREFIX) ? id.slice(CONNECTOR_PREFIX.length) : id
const toSaved = (id: string) =>
  isPluginModule(id) ? (getPluginsState().connectors.some((c) => c.id === id) ? CONNECTOR_PREFIX : PLUGIN_PREFIX) + id : id

/**
 * Default auto-pin capacity of the left module rail (excluding home).
 * Once the rail already holds at least this many modules, newly installed plugins or dynamic
 * external connectors land in the "更多" popover by default instead of stretching the rail.
 * Explicitly pinned items are always kept on the rail regardless of this limit.
 */
export const SIDEBAR_AUTO_PIN_LIMIT = 8

export interface SidebarPrefs {
  loaded: boolean
  /** Saved display order across all visible modules (flat, cross-group). */
  order: string[]
  /** Modules explicitly tucked into the "更多" popover. */
  hidden: string[]
  /** Visible module IDs explicitly present in the saved layout (empty when never customised / reset). */
  explicit: string[]
}

interface SidebarApiResponse {
  order?: string[]
  hidden?: string[]
  explicit?: string[]
}

const EMPTY_PREFS: SidebarPrefs = { loaded: false, order: [], hidden: [], explicit: [] }

let prefs: SidebarPrefs = EMPTY_PREFS
let loading = false
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((l) => l())
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

function fromApi(r: SidebarApiResponse): SidebarPrefs {
  return {
    loaded: true,
    order: (r.order || []).map(fromSaved),
    hidden: (r.hidden || []).map(fromSaved),
    explicit: (r.explicit || []).map(fromSaved),
  }
}

function fetchPrefs(force = false) {
  if ((!force && prefs.loaded) || loading) return
  loading = true
  api<SidebarApiResponse>('/api/workspace/sidebar')
    .then((r) => {
      prefs = fromApi(r)
      emit()
    })
    .catch(() => {
      // Locked panel or offline: keep the default state and retry on the next mount.
    })
    .finally(() => {
      loading = false
    })
}

export function reloadSidebarOrder() {
  fetchPrefs(true)
}

export function useSidebarPrefs(): SidebarPrefs {
  useEffect(() => {
    fetchPrefs(false)
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'preferences.changed' || m.type === 'reset' || m.type === 'plugins.changed' || m.type === 'connectors.changed') {
      fetchPrefs(true)
    }
  })
  return useSyncExternalStore(subscribe, () => prefs)
}

export function useSidebarOrder(): string[] | null {
  const p = useSidebarPrefs()
  return p.order.length ? p.order : null
}

/** Sorts items by the saved order; items it does not mention keep their default place at the end. */
export function applyOrder<T extends { id: string }>(items: T[], saved: string[] | null): T[] {
  if (!saved?.length) return items
  const rank = new Map(saved.map((id, i) => [id, i]))
  return items
    .map((it, i) => ({ it, r: rank.get(it.id) ?? saved.length + i }))
    .sort((a, b) => a.r - b.r)
    .map((x) => x.it)
}

/**
 * Splits ordered visible modules into pinned (shown directly on the left rail) and overflow
 * (tucked into the "更多" popover). Newly installed plugins/connectors beyond SIDEBAR_AUTO_PIN_LIMIT
 * automatically enter overflow without writing to the database (preserving 0-byte sync convergence).
 */
export function partitionSidebarModules<T extends { id: string; isExtension?: boolean }>(
  items: T[],
  state: SidebarPrefs,
): {
  pinned: T[]
  overflow: T[]
  autoOverflowIds: Set<string>
  customized: boolean
} {
  const hiddenSet = new Set(state.hidden)
  const explicitSet = new Set(state.explicit)

  // First count modules guaranteed to stay pinned (builtins, builtin connectors, and explicitly
  // recorded extensions not in hidden) so newly installed extensions only take remaining slots.
  let basePinned = 0
  for (const m of items) {
    if (hiddenSet.has(m.id)) continue
    if (!m.isExtension || explicitSet.has(m.id)) basePinned++
  }

  let autoPinned = 0
  const pinned: T[] = []
  const overflow: T[] = []
  const autoOverflowIds = new Set<string>()

  for (const m of items) {
    if (hiddenSet.has(m.id)) {
      overflow.push(m)
      continue
    }
    if (!m.isExtension || explicitSet.has(m.id)) {
      pinned.push(m)
      continue
    }
    if (basePinned + autoPinned < SIDEBAR_AUTO_PIN_LIMIT) {
      pinned.push(m)
      autoPinned++
    } else {
      overflow.push(m)
      autoOverflowIds.add(m.id)
    }
  }

  return {
    pinned,
    overflow,
    autoOverflowIds,
    customized: state.explicit.length > 0 || state.hidden.length > 0,
  }
}

/** Saves a new rail order and hidden set (optimistically); empty order & hidden restores default. */
export async function saveSidebarPrefs(nextOrder: string[], nextHidden: string[]): Promise<void> {
  const prev = prefs
  const isReset = nextOrder.length === 0 && nextHidden.length === 0
  prefs = isReset
    ? { loaded: true, order: [], hidden: [], explicit: [] }
    : { loaded: true, order: nextOrder, hidden: nextHidden, explicit: nextOrder }
  emit()
  try {
    const r = await api<SidebarApiResponse>('/api/workspace/sidebar', {
      method: 'PUT',
      body: JSON.stringify({
        order: nextOrder.map(toSaved),
        hidden: nextHidden.map(toSaved),
      }),
    })
    prefs = fromApi(r)
    emit()
  } catch (e) {
    prefs = prev
    emit()
    throw e
  }
}

/** Backward-compatible helper that updates order while preserving the current hidden set (empty resets both). */
export async function saveSidebarOrder(next: string[]): Promise<void> {
  return saveSidebarPrefs(next, next.length ? prefs.hidden : [])
}

/** Moves id to position `to` (an index into list after removal). */
export function moveTo(list: string[], id: string, to: number): string[] {
  const rest = list.filter((x) => x !== id)
  const i = Math.max(0, Math.min(rest.length, to))
  return [...rest.slice(0, i), id, ...rest.slice(i)]
}
