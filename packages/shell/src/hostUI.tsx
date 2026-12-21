import React, { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { Dialog, Drawer, Pill } from '@workbench/ui'
import type { CleanupFn, ConfirmOptions, HostUIApi, RouteTarget, ToastOptions } from '@workbench/sdk'

const HostUICtx = createContext<HostUIApi | null>(null)

export function useHostUI(): HostUIApi {
  const v = useContext(HostUICtx)
  if (!v) throw new Error('useHostUI must be used inside HostUIProvider')
  return v
}

interface PendingConfirm {
  opts: ConfirmOptions
  extraChecked: boolean
  resolve: (res: { confirmed: boolean; extraChecked: boolean }) => void
}

interface ActiveDrawer {
  id: string
  title: string
  subtitle?: string
  render: (props: { close: () => void }) => ReactNode
}

interface ToastItem extends ToastOptions {
  id: string
  tone: 'ok' | 'info' | 'warn' | 'error'
}

export function HostUIProvider({
  children,
  onNavigate,
}: {
  children: ReactNode
  onNavigate?: (target: RouteTarget) => void
}) {
  const [confirmState, setConfirmState] = useState<PendingConfirm | null>(null)
  const [drawerState, setDrawerState] = useState<ActiveDrawer | null>(null)
  const [toasts, setToasts] = useState<ToastItem[]>([])

  const dismissToast = useCallback((id: string) => {
    setToasts((prev) => prev.filter((t) => t.id !== id))
  }, [])

  const confirm = useCallback((opts: ConfirmOptions) => {
    return new Promise<{ confirmed: boolean; extraChecked: boolean }>((resolve) => {
      setConfirmState({
        opts,
        extraChecked: Boolean(opts.extraCheck?.defaultChecked),
        resolve,
      })
    })
  }, [])

  const openDrawer = useCallback(
    (opts: { title: string; subtitle?: string; render: (props: { close: () => void }) => ReactNode }): CleanupFn => {
      const id = Math.random().toString(36).slice(2)
      setDrawerState({ id, ...opts })
      return () => {
        setDrawerState((cur) => (cur?.id === id ? null : cur))
      }
    },
    [],
  )

  const toast = useCallback(
    (opts: ToastOptions) => {
      const id = Math.random().toString(36).slice(2)
      const item: ToastItem = {
        ...opts,
        id,
        tone: opts.tone || 'info',
      }
      setToasts((prev) => [...prev.slice(-4), item])
      const dur = opts.durationMs ?? (opts.actionLabel || opts.buttons?.length ? 8000 : 3500)
      if (dur > 0) {
        window.setTimeout(() => {
          setToasts((prev) => prev.filter((t) => t.id !== id))
        }, dur)
      }
    },
    [],
  )

  const api = useMemo<HostUIApi>(() => ({ confirm, openDrawer, toast }), [confirm, openDrawer, toast])

  const closeConfirm = (confirmed: boolean) => {
    if (!confirmState) return
    const { resolve, extraChecked } = confirmState
    setConfirmState(null)
    resolve({ confirmed, extraChecked })
  }

  return (
    <HostUICtx.Provider value={api}>
      {children}

      {confirmState && (
        <Dialog
          open
          title={confirmState.opts.title}
          onClose={() => closeConfirm(false)}
          maxWidth={460}
          footer={
            <>
              <button type="button" className="ui-btn" onClick={() => closeConfirm(false)}>
                取消
              </button>
              <button
                type="button"
                className={`ui-btn ${confirmState.opts.tone === 'danger' ? 'ui-btn-danger' : 'ui-btn-primary'}`}
                onClick={() => closeConfirm(true)}
              >
                {confirmState.opts.confirmLabel || '确认执行'}
              </button>
            </>
          }
        >
          <div className="text-[13.5px] leading-relaxed text-ink">{confirmState.opts.description}</div>
          {confirmState.opts.impacts && confirmState.opts.impacts.length > 0 && (
            <ul className="mt-3 list-disc rounded-lg border border-hairline bg-surface py-2.5 pl-7 pr-3.5 text-[12.5px] text-muted">
              {confirmState.opts.impacts.map((imp, idx) => (
                <li key={idx} className="mb-1 last:mb-0">
                  {imp}
                </li>
              ))}
            </ul>
          )}
          {confirmState.opts.extraCheck && (
            <label className="mt-3.5 flex cursor-pointer items-start gap-2 rounded-lg bg-surface p-2.5 text-[13px]">
              <input
                type="checkbox"
                checked={confirmState.extraChecked}
                onChange={(e) =>
                  setConfirmState((prev) => (prev ? { ...prev, extraChecked: e.target.checked } : null))
                }
                className="mt-0.5"
              />
              <span>
                <span className="font-medium text-ink">{confirmState.opts.extraCheck.label}</span>
                {confirmState.opts.extraCheck.riskHint && (
                  <span className="mt-0.5 block text-[12px] text-tone-warn">{confirmState.opts.extraCheck.riskHint}</span>
                )}
              </span>
            </label>
          )}
        </Dialog>
      )}

      {drawerState && (
        <Drawer
          open
          title={drawerState.title}
          subtitle={drawerState.subtitle}
          onClose={() => setDrawerState(null)}
        >
          {drawerState.render({ close: () => setDrawerState(null) })}
        </Drawer>
      )}

      {toasts.length > 0 && (
        <div
          aria-live="polite"
          className="fixed right-4 top-16 z-[75] flex max-w-[min(420px,calc(100vw-32px))] flex-col gap-2"
        >
          {toasts.map((t) => (
            <div
              key={t.id}
              className="ui-toast flex flex-col gap-2 rounded-xl border border-hairline-strong bg-canvas px-3.5 py-2.5 text-[13px] shadow-xl"
            >
              <div className="flex items-start justify-between gap-2.5">
                <div className="flex min-w-0 flex-1 items-start gap-2">
                  <div className="mt-0.5 shrink-0">
                    <Pill
                      tone={t.tone}
                      label={t.tone === 'ok' ? '成功' : t.tone === 'warn' ? '提醒' : t.tone === 'error' ? '错误' : '消息'}
                    />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="font-medium leading-snug text-ink">{t.message}</div>
                    {t.detail && <div className="mt-0.5 text-[12px] text-muted">{t.detail}</div>}
                  </div>
                </div>
                <button
                  type="button"
                  aria-label="关闭通知"
                  onClick={() => dismissToast(t.id)}
                  className="ui-icon-btn -mr-1 -mt-0.5 h-6 w-6 shrink-0 text-muted hover:text-ink"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              {(t.actionLabel || t.link || (t.buttons && t.buttons.length > 0)) && (
                <div className="flex flex-wrap items-center justify-end gap-1.5 border-t border-hairline-soft pt-2">
                  {(t.actionLabel || t.link) && (
                    <button
                      type="button"
                      className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
                      onClick={() => {
                        dismissToast(t.id)
                        if (t.onAction) t.onAction()
                        else if (t.link && onNavigate) onNavigate(t.link)
                      }}
                    >
                      {t.actionLabel || '查看'}
                    </button>
                  )}
                  {t.buttons?.map((b, bi) => (
                    <button
                      key={bi}
                      type="button"
                      className="ui-btn h-7 px-2 text-[12px]"
                      onClick={() => {
                        dismissToast(t.id)
                        b.onClick()
                      }}
                    >
                      {b.label}
                    </button>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </HostUICtx.Provider>
  )
}
