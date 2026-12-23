import type { ComponentType, ReactNode } from 'react'
import type { ActivityItem } from '../services/live'

/*
 * Distribution pieces of the home page and the notification center (docs/plans/shell-convergence.md
 * C5). Home blocks themselves come from registerHomeBlock (modules' homeBlocks in createWorkbenchApp).
 */

/** A first block shown while it applies (onboarding); 「不再显示」 hides it through the saved layout. */
export interface HomeLeadBlock {
  id: string
  title: string
  icon: ComponentType<any>
  /** Called by the home page on every render (a hook). */
  useLead(active: boolean): { visible: boolean; render(editing: boolean, dismiss?: () => void): ReactNode }
}

export interface ShellHomeConfig {
  /** Module IDs whose summaries are shown by their own home blocks (no summary card). */
  widgetModules?: string[]
  /** Tint classes of summary card icons by module ID. */
  iconTints?: Record<string, string>
  /** Shown above the home grid (e.g. critical warnings). */
  Banner?: ComponentType
  leadBlock?: HomeLeadBlock
  /** Extra controls under an item of the notification center (e.g. snooze a reminder). */
  ActivityActions?: ComponentType<{ item: ActivityItem; markRead: () => void }>
}

let config: ShellHomeConfig = {}

export function configureShellHome(c: ShellHomeConfig) {
  config = { ...config, ...c }
}

export function shellHome(): ShellHomeConfig {
  return config
}
