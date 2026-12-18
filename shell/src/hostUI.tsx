import React, { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import { Dialog, Drawer, Pill } from '@workbench/ui'
import type { CleanupFn, ConfirmOptions, HostUIApi } from '@workbench/sdk'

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

interface ToastItem {
  id: string
  tone: 'ok' | 'info' | 'warn' | 'error'
  message: string
}

export function HostUIProvider({ children }: { children: ReactNode }) {
  const [confirmState, setConfirmState] = useState<PendingConfirm | null>(null)
  const [drawerState, setDrawerState] = useState<ActiveDrawer | null>(null)
  const [toasts, setToasts] = useState<ToastItem[]>([])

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

  const toast = useCallback((opts: { tone?: 'ok' | 'info' | 'warn' | 'error'; message: string }) => {
    const id = Math.random().toString(36).slice(2)
    const item: ToastItem = { id, tone: opts.tone || 'info', message: opts.message }
    setToasts((prev) => [...prev.slice(-4), item])
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id))
    }, 3200)
  }, [])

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
          <div style={{ fontSize: 13.5, color: 'var(--color-ink)', lineHeight: 1.6 }}>
            {confirmState.opts.description}
          </div>
          {confirmState.opts.impacts && confirmState.opts.impacts.length > 0 && (
            <ul
              style={{
                margin: '12px 0 0',
                padding: '10px 14px 10px 28px',
                borderRadius: 'var(--radius-md)',
                background: 'var(--color-surface)',
                border: '1px solid var(--color-hairline)',
                fontSize: 12.5,
                color: 'var(--color-muted)',
              }}
            >
              {confirmState.opts.impacts.map((imp, idx) => (
                <li key={idx} style={{ marginBottom: 4 }}>
                  {imp}
                </li>
              ))}
            </ul>
          )}
          {confirmState.opts.extraCheck && (
            <label
              style={{
                display: 'flex',
                alignItems: 'flex-start',
                gap: 8,
                marginTop: 14,
                padding: '10px 12px',
                borderRadius: 'var(--radius-md)',
                background: 'var(--color-surface)',
                cursor: 'pointer',
                fontSize: 13,
              }}
            >
              <input
                type="checkbox"
                checked={confirmState.extraChecked}
                onChange={(e) =>
                  setConfirmState((prev) => (prev ? { ...prev, extraChecked: e.target.checked } : null))
                }
                style={{ marginTop: 3 }}
              />
              <span>
                <span style={{ fontWeight: 500 }}>{confirmState.opts.extraCheck.label}</span>
                {confirmState.opts.extraCheck.riskHint && (
                  <span style={{ display: 'block', fontSize: 12, color: 'var(--color-tone-warn)', marginTop: 2 }}>
                    {confirmState.opts.extraCheck.riskHint}
                  </span>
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
          style={{
            position: 'fixed',
            right: 20,
            top: 68,
            zIndex: 70,
            display: 'flex',
            flexDirection: 'column',
            gap: 8,
          }}
        >
          {toasts.map((t) => (
            <div
              key={t.id}
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 10,
                padding: '10px 14px',
                borderRadius: 'var(--radius-lg)',
                background: 'var(--color-elevated)',
                border: '1px solid var(--color-hairline-strong)',
                boxShadow: 'var(--shadow-md)',
                fontSize: 13,
              }}
            >
              <Pill
                tone={t.tone}
                label={t.tone === 'ok' ? '成功' : t.tone === 'warn' ? '提示' : t.tone === 'error' ? '错误' : '消息'}
              />
              <span>{t.message}</span>
            </div>
          ))}
        </div>
      )}
    </HostUICtx.Provider>
  )
}
