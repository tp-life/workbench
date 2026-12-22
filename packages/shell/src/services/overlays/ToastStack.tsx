import { AlertCircle, ArrowUpRight, CheckCircle2, X } from 'lucide-react'
import type { UiLink } from '../live'

/*
 * The corner toast stack (moved from the flagship, kernel v0.4 C3): clickable toasts with a link
 * or handler, extra buttons, a progress bar for the remaining time, and hover to pause.
 */

export interface ToastItem {
  id: number
  msg: string
  detail?: string
  isError?: boolean
  leaving?: boolean
  duration: number
  link?: UiLink
  actionLabel?: string
  onClick?: () => void
  buttons?: { label: string; onClick: () => void }[]
}

export function ToastStack({
  toasts,
  onDismiss,
  onOpenLink,
  onPause,
  onResume,
}: {
  toasts: ToastItem[]
  onDismiss: (id: number) => void
  onOpenLink: (l: UiLink) => void
  onPause: () => void
  onResume: () => void
}) {
  if (toasts.length === 0) return null
  return (
    <div
      className="ui-toast-stack pointer-events-none fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+var(--corner-dock-h,0px)+var(--video-dock-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[80] flex w-[388px] max-w-[calc(100vw-1.5rem)] flex-col items-end gap-2.5 sm:bottom-[calc(var(--ticker-h,0px)+var(--corner-dock-h,0px)+var(--video-dock-h,0px)+1.25rem)] sm:right-[calc(var(--right-dock-w,0px)+1.25rem)] sm:max-w-[calc(100vw-2.5rem)]"
      role="status"
      aria-live="polite"
      onMouseEnter={onPause}
      onMouseLeave={onResume}
    >
      {toasts.map((t) => {
        const clickable = Boolean(t.link || t.onClick)
        const activate = () => {
          if (!clickable) return
          onDismiss(t.id)
          if (t.onClick) t.onClick()
          else if (t.link) onOpenLink(t.link)
        }
        return (
          <div
            key={t.id}
            data-state={t.leaving ? 'closed' : 'open'}
            style={{ ['--toast-ms' as any]: `${t.duration}ms` }}
            role={clickable ? 'button' : undefined}
            tabIndex={clickable ? 0 : undefined}
            onClick={clickable ? activate : undefined}
            onKeyDown={
              clickable
                ? (e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      activate()
                    }
                  }
                : undefined
            }
            className={`ui-toast ui-glass-menu pointer-events-auto relative flex w-full items-start gap-2.5 overflow-hidden rounded-xl border border-hairline py-3 pl-3.5 pr-2.5 text-[13px] text-ink shadow-xl ${
              clickable ? 'group cursor-pointer transition-colors hover:border-hairline-strong hover:bg-canvas' : ''
            }`}
          >
            <span className={`mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full ${t.isError ? 'bg-tone-error-soft text-tone-error' : 'bg-tone-ok-soft text-tone-ok'}`}>
              {t.isError ? <AlertCircle className="h-3.5 w-3.5" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
            </span>
            <div className="min-w-0 flex-1">
              <span className="block break-words leading-[1.45]">{t.msg}</span>
              {t.detail && <span className="mt-0.5 block break-words text-[12px] leading-[1.45] text-muted">{t.detail}</span>}
              {clickable && (
                <span className="mt-1 inline-flex items-center gap-0.5 text-[11.5px] font-medium text-primary group-hover:underline">
                  {t.actionLabel || '前往查看'}
                  <ArrowUpRight className="h-3 w-3" />
                </span>
              )}
              {t.buttons && (
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {t.buttons.map((b) => (
                    <button
                      key={b.label}
                      type="button"
                      className="ui-btn ui-btn-sm"
                      onClick={(e) => {
                        e.stopPropagation()
                        onDismiss(t.id)
                        b.onClick()
                      }}
                      onKeyDown={(e) => e.stopPropagation()}
                    >
                      {b.label}
                    </button>
                  ))}
                </div>
              )}
            </div>
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onDismiss(t.id)
              }}
              aria-label="关闭提示"
              className="ui-icon-btn -my-1 h-6 w-6 shrink-0"
            >
              <X className="h-3.5 w-3.5" />
            </button>
            <span
              aria-hidden
              className={`ui-toast-bar pointer-events-none absolute inset-x-0 bottom-0 h-[2px] opacity-65 ${t.isError ? 'bg-tone-error-bright' : 'bg-tone-ok-bright'}`}
            />
          </div>
        )
      })}
    </div>
  )
}
