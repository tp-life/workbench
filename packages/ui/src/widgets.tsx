import type { ReactNode } from 'react'
import { ArrowUpRight, Loader2 } from 'lucide-react'

/** Sticky save row at the bottom of a settings pane whose fields are saved together. */
export function PaneSaveBar({ saving, onSave, disabled, label = '保存设置' }: { saving: boolean; onSave: () => void; disabled?: boolean; label?: string }) {
  return (
    <div className="sticky bottom-0 z-10 -mx-4 -mb-4 flex justify-end border-t border-hairline-soft bg-canvas/95 px-4 py-3 backdrop-blur sm:-mx-5 sm:-mb-5 sm:px-5">
      <button type="button" className="ui-btn ui-btn-primary" onClick={onSave} disabled={saving || disabled}>
        {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
        {label}
      </button>
    </div>
  )
}

/** A home-page widget card: icon + title header with an optional "全部" link, meta and actions. */
export function Widget({
  title,
  icon: Icon,
  iconTone = 'text-muted bg-surface border-hairline-soft',
  href,
  external,
  linkLabel = '全部',
  meta,
  actions,
  children,
}: {
  title: string
  icon: any
  iconTone?: string
  href?: string
  external?: boolean
  linkLabel?: string
  meta?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="ui-card @container flex h-full min-w-0 flex-col overflow-hidden">
      <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/50 px-4 py-1.5">
        <h3 className="flex min-w-0 items-center gap-2 text-[13px]">
          <span className={`flex h-6 w-6 shrink-0 items-center justify-center rounded-md border ${iconTone}`}>
            <Icon className="h-3.5 w-3.5" strokeWidth={1.9} />
          </span>
          <span className="truncate">{title}</span>
          {meta}
        </h3>
        <div className="flex shrink-0 items-center gap-1.5">
          {actions}
          {href && (
            <a
              href={href}
              target={external ? '_blank' : undefined}
              rel={external ? 'noopener noreferrer' : undefined}
              className="group inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/75 hover:text-ink"
            >
              {linkLabel}{' '}
              <ArrowUpRight className="h-3 w-3 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:-translate-y-px group-hover:translate-x-px" />
            </a>
          )}
        </div>
      </div>
      {children}
    </section>
  )
}
