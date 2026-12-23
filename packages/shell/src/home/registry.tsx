import type { ReactNode } from 'react'
import type { ModuleSummary, WorkspaceBlockSpec } from '../services/live'
import { shellHome } from './config'

/*
 * Home block registry: modules and distributions register their home widgets once (registerHomeBlock)
 * instead of hardcoding branches and ordering arrays in the home page. Server-declared
 * `summary.blocks` (GET /api/workspace/summary) supply the canonical order and server-side title /
 * default_span overrides when present.
 */

export type ColumnSpan = 3 | 4 | 6 | 8 | 12

export function normalizeColumnSpan(n: number | undefined, fallback: ColumnSpan): ColumnSpan {
  if (n === 3 || n === 4 || n === 6 || n === 8 || n === 12) return n
  return fallback
}

export interface HomeBlockRenderContext {
  active: boolean
  editing: boolean
  index: number
}

export interface HomeBlockRegistration {
  id: string
  title: string
  icon?: any
  defaultSpan: ColumnSpan
  priority: number
  /** Module ID that must appear in `summary.summaries` for this widget to mount. */
  requiresSummary?: string
  /** Feature toggle ID required when the widget is not tied to a `summary.summaries` entry. */
  requiresFeature?: string
  defaultSide?: boolean
  render: (ctx: HomeBlockRenderContext) => ReactNode
}

const registry = new Map<string, HomeBlockRegistration>()

export function registerHomeBlock(entry: HomeBlockRegistration) {
  registry.set(entry.id, entry)
}

export function getRegisteredHomeBlocks(): HomeBlockRegistration[] {
  return [...registry.values()].sort((a, b) => a.priority - b.priority)
}

/** Whether a module's summary is shown by its own blocks instead of a summary card. */
export function isWidgetModule(id: string): boolean {
  return !!shellHome().widgetModules?.includes(id)
}

/**
 * Resolves the canonical default block order from server-aggregated `summary.blocks` (when present)
 * merged with registered client blocks and dynamic module summary cards.
 */
export function buildCanonicalHomeOrder(leadBlockId: string, summaries: ModuleSummary[], serverBlocks?: WorkspaceBlockSpec[]): string[] {
  const cards = summaries.filter((s) => !isWidgetModule(s.module_id)).map((s) => s.module_id)
  if (serverBlocks && serverBlocks.length > 0) {
    const out: string[] = []
    let insertedCards = false
    for (const b of serverBlocks) {
      if ((b.id === 'tasks' || b.id === 'activity') && !insertedCards) {
        out.push(...cards)
        insertedCards = true
      }
      out.push(b.id)
    }
    if (!insertedCards) out.push(...cards)
    return Array.from(new Set(out))
  }

  const reg = getRegisteredHomeBlocks()
  const beforeCards = reg.filter((r) => r.priority < 200).map((r) => r.id)
  const afterCards = reg.filter((r) => r.priority >= 200).map((r) => r.id)
  const lead = leadBlockId ? [leadBlockId] : []
  return Array.from(new Set([...lead, 'alerts', ...beforeCards, ...cards, ...afterCards, 'tasks', 'activity']))
}
