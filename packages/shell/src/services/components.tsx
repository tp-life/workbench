import { useState, type ComponentType, type ReactNode } from 'react'
import { ChevronUp } from 'lucide-react'
import { ModuleSidebarLayout, SidebarNav, type SidebarNavItem } from '../ModuleSidebarLayout'

/*
 * Shell components a module page renders into (contract v2): the page layout (module nav, footer,
 * actions, topbar extra), the module nav, the sidebar-footer settings popover and the slot hosts.
 * The shell supplies its own (configureShellComponents: the flagship portals them into its chrome);
 * these defaults work in any host. They become the kernel's own implementations in C5.
 */

export interface ShellLayoutProps {
  actions?: ReactNode
  nav?: ReactNode
  footer?: ReactNode
  topbarExtra?: ReactNode
  /** Full-bleed content (no padding). */
  bleed?: boolean
  hideSidebar?: boolean
  children?: ReactNode
}

export interface ModuleFooterSettingsProps {
  label: ReactNode
  extra?: ReactNode
  title: string
  children: (close: () => void) => ReactNode
}

export interface ShellComponents {
  // Loosely typed: a host's components may take a superset of the props (e.g. a required icon).
  ShellLayout?: ComponentType<any>
  SidebarNav?: ComponentType<any>
  ModuleFooterSettings?: ComponentType<any>
  SlotActionBar?: ComponentType<any>
  SlotCardHost?: ComponentType<any>
  /** Native file / folder picker next to a path input (desktop hosts only). */
  PathPickButton?: ComponentType<any>
}

let comps: ShellComponents = {}

export function configureShellComponents(c: ShellComponents) {
  comps = { ...comps, ...c }
}

export function ShellLayout(props: ShellLayoutProps) {
  const C = comps.ShellLayout
  if (C) return <C {...props} />
  return (
    <ModuleSidebarLayout actions={props.actions} nav={props.nav} footer={props.footer}>
      {props.children}
    </ModuleSidebarLayout>
  )
}

export function ShellSidebarNav<T extends string = string>(props: { items: SidebarNavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const C = comps.SidebarNav
  if (C) return <C {...props} />
  return <SidebarNav {...props} />
}

export function ModuleFooterSettings(props: ModuleFooterSettingsProps) {
  const C = comps.ModuleFooterSettings
  if (C) return <C {...props} />
  return <DefaultFooterSettings {...props} />
}

function DefaultFooterSettings({ label, extra, title, children }: ModuleFooterSettingsProps) {
  const [open, setOpen] = useState(false)
  return (
    <div className="relative">
      {open && (
        <div className="mb-2 rounded-lg border border-hairline bg-elevated p-3 shadow-lg">
          <div className="mb-1.5 flex items-center justify-between">
            <span className="text-[12.5px] font-semibold text-ink">{title}</span>
            <button type="button" className="text-[11.5px] text-muted hover:text-ink" onClick={() => setOpen(false)}>
              收起
            </button>
          </div>
          {children(() => setOpen(false))}
        </div>
      )}
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] text-muted transition-colors hover:bg-surface-strong/70 hover:text-ink"
      >
        <span className="truncate">{label}</span>
        {extra}
        <ChevronUp className={`h-3.5 w-3.5 shrink-0 transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
    </div>
  )
}

/** Typed cross-module / plugin actions of a slot (renders nothing without a shell slot host). */
export function ShellSlotActionBar(props: any) {
  const C = comps.SlotActionBar
  return C ? <C {...props} /> : null
}

/** Plugin cards of a slot (renders nothing without a shell slot host). */
export function ShellSlotCardHost(props: any) {
  const C = comps.SlotCardHost
  return C ? <C {...props} /> : null
}

export interface PathPickButtonProps {
  directory?: boolean
  current?: string
  title?: string
  onPick: (path: string) => void
  className?: string
}

/** A native file / folder picker button; renders nothing unless the host provides one (desktop). */
export function PathPickButton(props: PathPickButtonProps) {
  const C = comps.PathPickButton
  return C ? <C {...props} /> : null
}
