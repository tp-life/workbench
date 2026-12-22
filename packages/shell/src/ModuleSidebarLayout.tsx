import React, { useState, type ReactNode } from 'react'
import { PanelLeftClose, PanelLeftOpen, X, type LucideIcon } from 'lucide-react'

export interface SidebarNavItem<T extends string = string> {
  id: T
  label: string
  icon?: LucideIcon
  badge?: string | number
  /** Show the badge in an alert colour when > 0. */
  alert?: boolean
  pulse?: boolean
  dot?: boolean
  /** Optional group heading; shown above the first item of each section. */
  section?: string
}

export function SidebarNav<T extends string = string>({
  items,
  active,
  onSelect,
}: {
  items: SidebarNavItem<T>[]
  active: T
  onSelect: (id: T) => void
}) {
  return (
    <nav className="space-y-0.5" aria-label="视图切换">
      {items.map((it) => {
        const Icon = it.icon
        const isSel = it.id === active
        return (
          <button
            key={it.id}
            type="button"
            onClick={() => onSelect(it.id)}
            className={`flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-[13px] transition-colors ${
              isSel
                ? 'bg-primary-soft font-semibold text-primary'
                : 'font-medium text-body hover:bg-surface-strong/70 hover:text-ink'
            }`}
          >
            {Icon && <Icon className={`h-4 w-4 shrink-0 ${isSel ? 'text-primary' : 'text-muted'}`} />}
            <span className="min-w-0 flex-1 truncate">{it.label}</span>
            {it.badge !== undefined && (
              <span
                className={`rounded-full px-1.5 font-mono text-[11px] tabular-nums ${
                  it.alert ? 'bg-tone-error-soft font-semibold text-tone-error' : 'text-muted'
                }`}
              >
                {it.badge}
              </span>
            )}
          </button>
        )
      })}
    </nav>
  )
}

/**
 * ModuleSidebarLayout provides a rich, collapsible 240px secondary sidebar + mobile drawer +
 * scrollable stage for complex multi-view Workbench modules (such as Schedule, Notes, RSS, Collect).
 */
export function ModuleSidebarLayout({
  actions,
  nav,
  footer,
  children,
}: {
  actions?: ReactNode
  nav: ReactNode
  footer?: ReactNode
  children: ReactNode
}) {
  const [collapsed, setCollapsed] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)

  return (
    <div className="relative flex h-full min-h-0 w-full flex-1 overflow-hidden">
      {/* Desktop Secondary Sidebar */}
      {!collapsed && (
        <aside
          aria-label="模块导航栏"
          className="hidden h-full w-[240px] shrink-0 flex-col border-r border-hairline bg-surface md:flex"
        >
          {actions && <div className="shrink-0 p-3 pb-2">{actions}</div>}
          <div className="min-h-0 flex-1 overflow-y-auto px-2.5 py-2">{nav}</div>
          {footer && <div className="shrink-0 border-t border-hairline-soft p-2.5">{footer}</div>}
        </aside>
      )}

      {/* Mobile Slide-Over Sidebar */}
      {mobileOpen && (
        <div
          className="ui-overlay fixed inset-0 z-40 flex justify-start md:hidden"
          onMouseDown={(e) => e.target === e.currentTarget && setMobileOpen(false)}
        >
          <aside className="flex h-full w-[268px] max-w-[84vw] flex-col border-r border-hairline bg-surface shadow-2xl">
            <div className="flex items-center justify-between border-b border-hairline-soft px-3 py-2.5">
              <span className="text-[13px] font-semibold text-ink">模块视图与筛选</span>
              <button type="button" className="ui-icon-btn h-7 w-7" onClick={() => setMobileOpen(false)} aria-label="关闭侧栏">
                <X className="h-4 w-4" />
              </button>
            </div>
            {actions && <div className="shrink-0 p-3 pb-2">{actions}</div>}
            <div
              className="min-h-0 flex-1 overflow-y-auto px-2.5 py-2"
              onClick={(e) => {
                if ((e.target as HTMLElement).closest('button')) {
                  // Keep dialogs working while closing drawer on nav selection when needed
                }
              }}
            >
              {nav}
            </div>
            {footer && <div className="shrink-0 border-t border-hairline-soft p-2.5">{footer}</div>}
          </aside>
        </div>
      )}

      {/* Main Scrollable Module Stage */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto bg-page">
        <div className="mx-auto w-full max-w-[1360px] flex-1 px-4 py-5 pb-20 sm:px-7 sm:py-6">
          <div className="mb-3 flex items-center gap-2">
            <button
              type="button"
              onClick={() => setCollapsed((v) => !v)}
              className="ui-icon-btn hidden h-7 w-7 text-muted hover:text-ink md:inline-flex"
              title={collapsed ? '展开模块侧栏' : '收起模块侧栏'}
              aria-label={collapsed ? '展开模块侧栏' : '收起模块侧栏'}
            >
              {collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
            </button>
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              className="ui-btn h-8 px-2.5 text-[12.5px] md:hidden"
            >
              <PanelLeftOpen className="h-3.5 w-3.5" />
              <span>视图与清单</span>
            </button>
          </div>
          {children}
        </div>
      </div>
    </div>
  )
}
