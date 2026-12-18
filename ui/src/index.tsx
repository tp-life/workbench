import React, { useEffect, useRef, type ReactNode } from 'react'
import { X } from 'lucide-react'
import type { Tone } from '@workbench/sdk'

export function Pill({ tone = 'muted', label }: { tone?: Tone; label: string }) {
  return (
    <span className="ui-pill" data-tone={tone}>
      <span className="ui-dot" data-tone={tone} />
      <span>{label}</span>
    </span>
  )
}

export function Card({
  title,
  subtitle,
  action,
  onClick,
  children,
  style,
}: {
  title?: ReactNode
  subtitle?: ReactNode
  action?: ReactNode
  onClick?: () => void
  children: ReactNode
  style?: React.CSSProperties
}) {
  return (
    <div className={`ui-card${onClick ? ' ui-card-link' : ''}`} onClick={onClick} style={style}>
      {(title || action) && (
        <div style={{ display: 'flex', alignItems: 'flex-start', justifyContent: 'space-between', gap: 12, marginBottom: 12 }}>
          <div>
            {title && <div style={{ fontSize: 15, fontWeight: 600, color: 'var(--color-ink)' }}>{title}</div>}
            {subtitle && <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 2 }}>{subtitle}</div>}
          </div>
          {action}
        </div>
      )}
      {children}
    </div>
  )
}

export function StatGrid({ metrics }: { metrics: { key: string; label: string; value: string; unit?: string; tone?: Tone }[] }) {
  if (!metrics.length) return null
  return (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: `repeat(${Math.min(4, metrics.length)}, minmax(0, 1fr))`,
        borderTop: '1px solid var(--color-hairline-soft)',
        marginTop: 14,
        paddingTop: 12,
        gap: 12,
      }}
    >
      {metrics.slice(0, 4).map((m) => (
        <div key={m.key}>
          <div style={{ fontSize: 12, color: 'var(--color-muted)' }}>{m.label}</div>
          <div
            className="font-mono"
            style={{
              fontSize: 16,
              fontWeight: 600,
              marginTop: 2,
              color:
                m.tone === 'error'
                  ? 'var(--color-tone-error)'
                  : m.tone === 'warn'
                    ? 'var(--color-tone-warn)'
                    : m.tone === 'ok'
                      ? 'var(--color-tone-ok)'
                      : 'var(--color-ink)',
            }}
          >
            {m.value}
            {m.unit && <span style={{ fontSize: 11.5, color: 'var(--color-muted)', marginLeft: 3 }}>{m.unit}</span>}
          </div>
        </div>
      ))}
    </div>
  )
}

export function EmptyState({ title, hint, action }: { title: string; hint?: string; action?: ReactNode }) {
  return (
    <div
      style={{
        padding: '36px 20px',
        textAlign: 'center',
        border: '1px dashed var(--color-hairline-strong)',
        borderRadius: 'var(--radius-xl)',
        background: 'var(--color-surface)',
      }}
    >
      <div style={{ fontSize: 14, fontWeight: 600, color: 'var(--color-ink)' }}>{title}</div>
      {hint && <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 4 }}>{hint}</div>}
      {action && <div style={{ marginTop: 14 }}>{action}</div>}
    </div>
  )
}

export function Switch({ checked, onChange, label }: { checked: boolean; onChange: (next: boolean) => void; label?: string }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      onClick={() => onChange(!checked)}
      style={{
        width: 38,
        height: 22,
        borderRadius: 999,
        border: 'none',
        padding: 2,
        background: checked ? 'var(--color-primary)' : 'var(--color-hairline-strong)',
        display: 'inline-flex',
        alignItems: 'center',
        cursor: 'pointer',
        transition: 'background var(--duration-fast) var(--ease-standard)',
      }}
    >
      <span
        style={{
          width: 18,
          height: 18,
          borderRadius: 999,
          background: '#fff',
          transform: checked ? 'translateX(16px)' : 'translateX(0)',
          transition: 'transform var(--duration-base) var(--ease-spring-snappy)',
          boxShadow: '0 1px 2px rgb(0 0 0 / 0.2)',
        }}
      />
    </button>
  )
}

export function Dialog({
  open,
  title,
  subtitle,
  onClose,
  footer,
  maxWidth = 520,
  children,
}: {
  open: boolean
  title: string
  subtitle?: string
  onClose: () => void
  footer?: ReactNode
  maxWidth?: number
  children: ReactNode
}) {
  const panelRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!open) return
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        ev.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])

  if (!open) return null
  return (
    <div className="ui-overlay" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div ref={panelRef} className="ui-dialog" role="dialog" aria-modal="true" aria-label={title} style={{ maxWidth }}>
        <div
          style={{
            padding: '16px 20px',
            borderBottom: '1px solid var(--color-hairline)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
          }}
        >
          <div>
            <div style={{ fontSize: 16, fontWeight: 600 }}>{title}</div>
            {subtitle && <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 2 }}>{subtitle}</div>}
          </div>
          <button type="button" className="ui-btn ui-btn-ghost" aria-label="关闭" onClick={onClose} style={{ width: 32, padding: 0 }}>
            <X size={16} />
          </button>
        </div>
        <div style={{ padding: 20, overflowY: 'auto', flex: 1 }}>{children}</div>
        {footer && (
          <div
            style={{
              padding: '12px 20px',
              borderTop: '1px solid var(--color-hairline)',
              background: 'var(--color-surface)',
              display: 'flex',
              justifyContent: 'flex-end',
              gap: 8,
            }}
          >
            {footer}
          </div>
        )}
      </div>
    </div>
  )
}

export function Drawer({
  open,
  title,
  subtitle,
  onClose,
  children,
}: {
  open: boolean
  title: string
  subtitle?: string
  onClose: () => void
  children: ReactNode
}) {
  useEffect(() => {
    if (!open) return
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])

  if (!open) return null
  return (
    <div className="ui-drawer-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="ui-drawer" role="dialog" aria-modal="true" aria-label={title}>
        <div
          style={{
            padding: '16px 20px',
            borderBottom: '1px solid var(--color-hairline)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
          }}
        >
          <div>
            <div style={{ fontSize: 15, fontWeight: 600 }}>{title}</div>
            {subtitle && <div style={{ fontSize: 12, color: 'var(--color-muted)', marginTop: 2 }}>{subtitle}</div>}
          </div>
          <button type="button" className="ui-btn ui-btn-ghost" aria-label="关闭" onClick={onClose} style={{ width: 32, padding: 0 }}>
            <X size={16} />
          </button>
        </div>
        <div style={{ padding: 20, overflowY: 'auto', flex: 1 }}>{children}</div>
      </div>
    </div>
  )
}
