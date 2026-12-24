import React, { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, Loader2, MoreHorizontal, Search, X, type LucideIcon } from 'lucide-react'
import type { Tone as SdkTone } from '@workbench/sdk'
import { usePresence } from './motion'
import { useEscape, useFormGuard } from './guard'
import { useFocusTrap } from './modal'

export {
  ENTER_X,
  ENTER_Y,
  EXIT_MS,
  SPRING_EASE,
  SPRING_SNAPPY_EASE,
  useEnterOnChange,
  useFlip,
  useLatest,
  usePresence,
  useSlidingIndicator,
} from './motion'

export type UIKitTone = SdkTone | 'neutral'

function normTone(t?: UIKitTone): 'ok' | 'warn' | 'error' | 'info' | 'neutral' {
  if (t === 'ok' || t === 'warn' || t === 'error' || t === 'info') return t
  return 'neutral'
}

const TONE_TEXT: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'text-tone-ok',
  warn: 'text-tone-warn',
  error: 'text-tone-error',
  info: 'text-tone-info',
  neutral: 'text-body',
}
const TONE_PILL: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'bg-tone-ok-soft text-tone-ok ring-1 ring-inset ring-tone-ok-line/80',
  warn: 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80',
  error: 'bg-tone-error-soft text-tone-error ring-1 ring-inset ring-tone-error-line/80',
  info: 'bg-tone-info-soft text-tone-info ring-1 ring-inset ring-tone-info-line/80',
  neutral: 'bg-surface-sunken text-muted ring-1 ring-inset ring-hairline',
}
const TONE_DOT: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'bg-tone-ok-bright',
  warn: 'bg-tone-warn-bright',
  error: 'bg-tone-error-bright',
  info: 'bg-tone-info-bright',
  neutral: 'bg-tone-muted',
}
const TONE_STROKE: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'var(--color-tone-ok-bright)',
  warn: 'var(--color-tone-warn-bright)',
  error: 'var(--color-tone-error-bright)',
  info: 'var(--color-primary)',
  neutral: 'var(--color-muted)',
}
const CARD_EDGE: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'border-t-tone-ok-bright',
  warn: 'border-t-tone-warn-bright',
  error: 'border-t-tone-error-bright',
  info: 'border-t-tone-info-bright',
  neutral: '',
}
const CARD_HEAD: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
  ok: 'border-tone-ok-line bg-tone-ok-soft/50',
  warn: 'border-tone-warn-line bg-tone-warn-soft/50',
  error: 'border-tone-error-line bg-tone-error-soft/50',
  info: 'border-tone-info-line bg-tone-info-soft/50',
  neutral: 'border-hairline-soft',
}

// ---------------- Escape stack, form guard, focus trap, helpers ----------------

export { useEscape, useFormGuard, UIConfirmProvider, type DiscardConfirm, type DiscardConfirmOptions } from './guard'
export { useFocusTrap, ModalShell, type ModalShellProps } from './modal'
export * from './utils'

// ---------------- Page & Card Kit ----------------

export function PageHeader({
  title,
  description,
  actions,
  meta,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  meta?: ReactNode
}) {
  return (
    <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3 sm:gap-x-6">
      <div className="min-w-0">
        <h1 className="text-[20px] font-semibold leading-tight tracking-[-0.01em] text-ink sm:text-[22px]">{title}</h1>
        {description && <p className="mt-1.5 max-w-3xl text-[13px] leading-relaxed text-muted">{description}</p>}
        {meta && <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">{meta}</div>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2 pt-0.5">{actions}</div>}
    </header>
  )
}

export function Page({ children }: { children: ReactNode }) {
  return <div className="space-y-4 sm:space-y-6">{children}</div>
}

export function Pill({
  tone = 'muted',
  label,
  dot,
  children,
  title,
}: {
  tone?: UIKitTone
  label?: string
  dot?: boolean
  children?: ReactNode
  title?: string
}) {
  const nt = normTone(tone)
  if (label !== undefined && children === undefined) {
    return (
      <span title={title} className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[12px] font-medium leading-[18px] ${TONE_PILL[nt]}`}>
        <span className={`h-1.5 w-1.5 rounded-full ${TONE_DOT[nt]}`} />
        <span>{label}</span>
      </span>
    )
  }
  return (
    <span title={title} className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[12px] font-medium leading-[18px] ${TONE_PILL[nt]}`}>
      {dot && <span className={`h-1.5 w-1.5 rounded-full ${TONE_DOT[nt]}`} />}
      {children ?? label}
    </span>
  )
}

export function Tag({ children, mono, title }: { children: ReactNode; mono?: boolean; title?: string }) {
  return (
    <span
      title={title}
      className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded border border-hairline bg-canvas px-1.5 text-[11px] leading-[18px] text-muted ${mono ? 'font-mono' : ''}`}
    >
      {children}
    </span>
  )
}

export function StatusDot({ tone, live }: { tone: UIKitTone; live?: boolean }) {
  const nt = normTone(tone)
  return <span className={`relative inline-block h-2 w-2 shrink-0 rounded-full ${TONE_DOT[nt]} ${live ? 'ui-live-dot' : ''}`} />
}

export function Card({
  title,
  subtitle,
  description,
  action,
  actions,
  onClick,
  flush,
  accent,
  className = '',
  style,
  children,
}: {
  title?: ReactNode
  subtitle?: ReactNode
  description?: ReactNode
  action?: ReactNode
  actions?: ReactNode
  onClick?: () => void
  flush?: boolean
  accent?: UIKitTone
  className?: string
  style?: React.CSSProperties
  children: ReactNode
}) {
  const sub = description ?? subtitle
  const act = actions ?? action
  const a = normTone(accent)
  const tinted = accent !== undefined && a !== 'neutral'
  return (
    <section
      onClick={onClick}
      style={style}
      className={`ui-card overflow-hidden ${onClick ? 'ui-card-link cursor-pointer' : ''} ${tinted ? `border-t-2 ${CARD_EDGE[a]}` : ''} ${className}`}
    >
      {(title || sub || act) && (
        <div className={`border-b px-3.5 py-3 sm:px-5 sm:py-3.5 ${tinted ? CARD_HEAD[a] : 'border-hairline-soft'}`}>
          {(title || act) && (
            <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
              {title && (
                <h2 className="flex min-w-0 items-center gap-2 truncate text-sm font-semibold text-ink">
                  {tinted && <span className={`h-2 w-2 shrink-0 rounded-full ${TONE_DOT[a]}`} />}
                  {title}
                </h2>
              )}
              {act && <div className="ml-auto flex max-w-full shrink-0 flex-wrap items-center gap-1.5">{act}</div>}
            </div>
          )}
          {sub && <p className={`${title || act ? (act ? 'mt-1' : 'mt-0.5') : ''} text-[12px] text-muted`}>{sub}</p>}
        </div>
      )}
      <div className={flush ? '' : 'p-3.5 sm:p-5'}>{children}</div>
    </section>
  )
}

export function StatGrid({
  metrics,
  children,
  cols = 4,
}: {
  metrics?: { key: string; label: string; value: string; unit?: string; tone?: UIKitTone }[]
  children?: ReactNode
  cols?: 3 | 4
}) {
  if (children) {
    return <div className={`grid grid-cols-2 gap-3 sm:gap-4 ${cols === 4 ? 'lg:grid-cols-4' : 'lg:grid-cols-3'}`}>{children}</div>
  }
  if (!metrics || !metrics.length) return null
  return (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: `repeat(${Math.min(4, metrics.length)}, minmax(0, 1fr))`,
        gap: 12,
      }}
    >
      {metrics.slice(0, 4).map((m) => {
        const nt = normTone(m.tone)
        return (
          <div key={m.key}>
            <div className="text-[12px] text-muted">{m.label}</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${nt === 'neutral' ? 'text-ink' : TONE_TEXT[nt]}`}>
              {m.value}
              {m.unit && <span className="ml-1 text-[11.5px] font-normal text-muted">{m.unit}</span>}
            </div>
          </div>
        )
      })}
    </div>
  )
}

export function MeterBar({ value, muted, progress }: { value: number; muted?: boolean; progress?: boolean }) {
  const p = Math.max(0, Math.min(100, value || 0))
  const color = muted
    ? 'bg-hairline-strong'
    : progress
      ? 'bg-primary'
      : p >= 90
        ? 'bg-tone-error'
        : p >= 70
          ? 'bg-tone-warn'
          : 'bg-primary'
  return (
    <div className="h-1.5 overflow-hidden rounded-full bg-surface-sunken">
      <div className={`h-full rounded-full ${color} transition-[width] duration-[var(--duration-slower)] ease-[var(--ease-out)]`} style={{ width: `${p}%` }} />
    </div>
  )
}

export function MeterStat({ label, value, probed = true }: { label: string; value: number; probed?: boolean }) {
  const p = Math.round(Math.max(0, Math.min(100, value || 0)))
  return (
    <div className="min-w-0">
      <div className="mb-1.5 flex items-baseline justify-between gap-2 text-[12px]">
        <span className="text-muted">{label}</span>
        <span className="font-mono tabular-nums text-ink">{probed ? `${p}%` : '—'}</span>
      </div>
      <MeterBar value={probed ? p : 0} muted={!probed} />
    </div>
  )
}

export function Sparkline({
  values,
  max,
  tone = 'info',
  className = 'h-10 w-full',
}: {
  values: number[]
  max?: number
  tone?: UIKitTone
  className?: string
}) {
  const id = useRef(`sp${Math.random().toString(36).slice(2, 8)}`).current
  if (values.length < 2) return <div className={className} />
  const w = 100
  const h = 32
  const top = max ?? Math.max(5, Math.max(...values) * 1.35)
  const pts = values.map((v, i) => [(i / (values.length - 1)) * w, h - (v / top) * (h - 4) - 2])
  const line = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(2)},${y.toFixed(2)}`).join(' ')
  const c = TONE_STROKE[normTone(tone)]
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className={className} aria-hidden>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={c} stopOpacity="0.16" />
          <stop offset="1" stopColor={c} stopOpacity="0" />
        </linearGradient>
      </defs>
      <path d={`${line} L${w},${h} L0,${h} Z`} fill={`url(#${id})`} />
      <path d={line} fill="none" stroke={c} strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
    </svg>
  )
}

export function useSamples(value: number | undefined, stamp: unknown, size = 40): number[] {
  const [buf, setBuf] = useState<number[]>([])
  useEffect(() => {
    if (value === undefined || Number.isNaN(value)) return
    setBuf((b) => [...b.slice(-(size - 1)), value])
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stamp])
  return buf
}

export function StatTile({
  label,
  value,
  unit,
  hint,
  tone = 'neutral',
  icon: Icon,
  spark,
  meter,
  onClick,
}: {
  label: string
  value: ReactNode
  unit?: string
  hint?: ReactNode
  tone?: UIKitTone
  icon?: LucideIcon
  spark?: number[]
  meter?: number
  onClick?: () => void
}) {
  const nt = normTone(tone)
  const TagEl = onClick ? 'button' : 'div'
  return (
    <TagEl
      type={onClick ? 'button' : undefined}
      onClick={onClick}
      className={`ui-card group relative flex min-w-0 flex-col overflow-hidden p-3.5 text-left sm:p-5 ${onClick ? 'ui-card-link cursor-pointer' : ''}`}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-[13px] font-medium text-muted">{label}</span>
        {Icon && (
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-hairline-soft bg-surface text-muted transition-[color,background-color,transform] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:scale-105 group-hover:text-primary">
            <Icon className="h-3.5 w-3.5" strokeWidth={1.9} />
          </span>
        )}
      </div>
      <div className="mt-2.5 flex items-baseline gap-1 sm:mt-3">
        <span className={`ui-figure ${nt === 'neutral' ? '' : TONE_TEXT[nt]}`}>{value}</span>
        {unit && <span className="text-[13px] font-medium text-muted">{unit}</span>}
      </div>
      {hint && <div className="mt-1.5 truncate text-[12px] text-muted">{hint}</div>}
      {spark && (
        <div className="-mx-3.5 -mb-3.5 mt-3 sm:-mx-5 sm:-mb-5">
          <Sparkline values={spark} tone={nt === 'neutral' ? 'info' : nt} className="h-11 w-full" />
        </div>
      )}
      {meter !== undefined && (
        <div className="mt-4">
          <MeterBar value={meter} />
        </div>
      )}
    </TagEl>
  )
}

export function Toolbar({ children, end }: { children: ReactNode; end?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      {children}
      {end && <div className="ml-auto flex flex-wrap items-center gap-2">{end}</div>}
    </div>
  )
}

export function SearchField({
  value,
  onChange,
  placeholder,
  className = 'w-full sm:w-72',
}: {
  value: string
  onChange: (v: string) => void
  placeholder: string
  className?: string
}) {
  return (
    <label className={`relative block max-w-full ${className}`}>
      <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-soft" />
      <input value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} className="ui-input h-9 bg-canvas pl-8" />
    </label>
  )
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
}: {
  options: { value: T; label: string; count?: number }[]
  value: T
  onChange: (v: T) => void
}) {
  const wrap = useRef<HTMLDivElement | null>(null)
  const ind = useRef<HTMLDivElement | null>(null)
  const placed = useRef(false)
  useLayoutEffect(() => {
    const c = wrap.current
    const i = ind.current
    const el = c?.querySelector<HTMLElement>('[data-active="true"]')
    if (!c || !i || !el) return
    if (!placed.current) i.style.transition = 'none'
    i.style.transform = `translateX(${el.offsetLeft}px)`
    i.style.width = `${el.offsetWidth}px`
    i.style.opacity = '1'
    if (!placed.current) {
      void i.offsetWidth
      i.style.transition = ''
      placed.current = true
    }
  }, [value, options.length, options.map((o) => o.count).join()])
  return (
    <div
      ref={wrap}
      role="tablist"
      className="no-scrollbar relative inline-flex h-9 max-w-full items-center overflow-x-auto rounded-lg border border-hairline bg-surface-sunken p-0.5 shadow-[inset_0_1px_2px_rgb(15_23_42/0.05)]"
    >
      <div
        ref={ind}
        aria-hidden
        style={{ boxShadow: 'var(--shadow-indicator)' }}
        className="absolute bottom-0.5 left-0 top-0.5 rounded-[6px] border border-hairline-soft bg-canvas opacity-0 transition-[transform,width] duration-[var(--duration-slow)] ease-[var(--ease-spring)]"
      />
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            role="tab"
            aria-selected={on}
            data-active={on}
            onClick={() => onChange(o.value)}
            className={`relative z-10 inline-flex h-full items-center gap-1.5 whitespace-nowrap rounded-[6px] px-3 text-[13px] active:scale-[0.97] ${on ? 'font-medium text-ink' : 'text-muted hover:text-ink'}`}
          >
            {o.label}
            {o.count !== undefined && <span className={`font-mono text-[11px] tabular-nums ${on ? 'text-muted' : 'text-muted-soft'}`}>{o.count}</span>}
          </button>
        )
      })}
    </div>
  )
}

export function EmptyState({
  icon: Icon,
  title,
  hint,
  description,
  action,
}: {
  icon?: LucideIcon
  title: string
  hint?: ReactNode
  description?: ReactNode
  action?: ReactNode
}) {
  const desc = description ?? hint
  return (
    <div className="ui-card flex flex-col items-center px-6 py-12 text-center">
      {Icon && (
        <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-hairline bg-surface text-muted shadow-sm">
          <Icon className="h-5 w-5" strokeWidth={1.8} />
        </div>
      )}
      <div className={`${Icon ? 'mt-4' : ''} text-sm font-semibold text-ink`}>{title}</div>
      {desc && <div className="mt-1.5 max-w-md text-[13px] leading-relaxed text-muted">{desc}</div>}
      {action && <div className="mt-5">{action}</div>}
    </div>
  )
}

export function Notice({
  tone = 'warn',
  icon: Icon,
  children,
  action,
}: {
  tone?: UIKitTone
  icon?: LucideIcon
  children: ReactNode
  action?: ReactNode
}) {
  const nt = normTone(tone)
  const bar: Record<'ok' | 'warn' | 'error' | 'info' | 'neutral', string> = {
    ok: 'before:bg-tone-ok-bright',
    warn: 'before:bg-tone-warn-bright',
    error: 'before:bg-tone-error-bright',
    info: 'before:bg-tone-info-bright',
    neutral: 'before:bg-hairline-strong',
  }
  return (
    <div
      className={`ui-card relative flex flex-wrap items-center justify-between gap-3 overflow-hidden py-3 pl-5 pr-3 text-[13px] text-body before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${bar[nt]}`}
    >
      <div className="flex min-w-0 flex-1 items-center gap-2.5">
        {Icon && <Icon className={`h-4 w-4 shrink-0 ${TONE_TEXT[nt]}`} />}
        <span className="leading-relaxed">{children}</span>
      </div>
      {action}
    </div>
  )
}

export interface MenuEntry {
  label: string
  icon?: LucideIcon
  onClick: () => void
  danger?: boolean
  disabled?: boolean
  hidden?: boolean
  separator?: boolean
  checked?: boolean
}

export function RowMenu({
  items,
  label = '更多操作',
  size = 'md',
  icon: TriggerIcon = MoreHorizontal,
}: {
  items: MenuEntry[]
  label?: string
  size?: 'sm' | 'md'
  icon?: LucideIcon
}) {
  const [open, setOpen] = useState(false)
  const btn = useRef<HTMLButtonElement | null>(null)
  const menu = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ top: number; left: number; up: boolean }>({ top: 0, left: 0, up: false })
  const { mounted, state } = usePresence(open, 120)
  useEscape(open, () => setOpen(false))

  useLayoutEffect(() => {
    if (!open || !btn.current) return
    const r = btn.current.getBoundingClientRect()
    const width = 200
    const est = items.filter((i) => !i.hidden).length * 34 + 12
    const up = r.bottom + est + 8 > window.innerHeight
    setPos({
      top: up ? r.top - 6 : r.bottom + 6,
      left: Math.max(8, Math.min(r.right - width, window.innerWidth - width - 8)),
      up,
    })
  }, [open, items])

  useEffect(() => {
    if (!open) return
    const close = (e: Event) => {
      const t = e.target as Node
      if (menu.current?.contains(t) || btn.current?.contains(t)) return
      setOpen(false)
    }
    const onScroll = () => setOpen(false)
    document.addEventListener('mousedown', close)
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      document.removeEventListener('mousedown', close)
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
  }, [open])

  const visible = items.filter((i) => !i.hidden)
  return (
    <>
      <button
        ref={btn}
        type="button"
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={(e) => {
          e.stopPropagation()
          setOpen((v) => !v)
        }}
        className={`ui-icon-btn ${size === 'sm' ? 'h-7 w-7' : ''} ${open ? 'bg-surface-strong text-ink' : ''}`}
      >
        <TriggerIcon className={size === 'sm' ? 'h-3.5 w-3.5' : 'h-4 w-4'} />
      </button>
      {mounted &&
        createPortal(
          <div
            ref={menu}
            role="menu"
            data-state={state}
            onClick={(e) => e.stopPropagation()}
            style={{
              top: pos.top,
              left: pos.left,
              transformOrigin: pos.up ? 'bottom right' : 'top right',
              translate: pos.up ? '0 -100%' : undefined,
            }}
            className="ui-pop ui-glass-menu fixed z-[70] max-h-[70dvh] w-[204px] overflow-y-auto rounded-xl border p-1.5 shadow-xl"
          >
            {visible.map((it, i) => {
              const Icon = it.icon
              return (
                <div key={it.label + i}>
                  {it.separator && i > 0 && <div className="my-1 h-px bg-hairline-soft" />}
                  <button
                    type="button"
                    role="menuitem"
                    disabled={it.disabled}
                    onClick={() => {
                      setOpen(false)
                      it.onClick()
                    }}
                    className={`flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] active:scale-[0.98] disabled:pointer-events-none disabled:opacity-40 ${
                      it.danger ? 'text-tone-error hover:bg-tone-error-soft' : 'text-body hover:bg-surface-strong/75 hover:text-ink'
                    }`}
                  >
                    {Icon ? <Icon className="h-4 w-4 shrink-0 opacity-80" strokeWidth={1.8} /> : <span className="w-4" />}
                    <span className="flex-1 truncate">{it.label}</span>
                    {it.checked && <Check className="h-3.5 w-3.5 shrink-0 text-primary" strokeWidth={2.2} />}
                  </button>
                </div>
              )
            })}
          </div>,
          document.body,
        )}
    </>
  )
}

// ---------------- Forms, Dialog, Drawer & FullscreenComposer ----------------

export function Switch({
  checked,
  onChange,
  busy,
  disabled,
  label,
}: {
  checked: boolean
  onChange: (next: boolean) => void
  busy?: boolean
  disabled?: boolean
  label?: string
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={busy || disabled}
      onClick={() => onChange(!checked)}
      className={`group relative inline-flex h-[22px] w-10 shrink-0 items-center rounded-full shadow-[inset_0_1px_2px_rgb(15_23_42/0.14)] transition-[background-color,box-shadow,transform] duration-[var(--duration-base)] active:scale-[0.95] disabled:opacity-50 ${
        checked ? 'bg-primary' : 'bg-hairline-strong'
      }`}
    >
      {busy ? (
        <Loader2 className="absolute left-1/2 h-3 w-3 -translate-x-1/2 animate-spin text-white" />
      ) : (
        <span
          className={`inline-block h-[18px] w-[18px] rounded-full bg-white shadow-sm transition-[transform,width] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-active:w-[20px] ${
            checked ? 'translate-x-[20px] group-active:translate-x-[18px]' : 'translate-x-0.5'
          }`}
        />
      )}
    </button>
  )
}

export function SettingRow({
  title,
  description,
  children,
}: {
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
}) {
  return (
    <div className="flex flex-col gap-3 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-6">
      <div className="min-w-0">
        <div className="text-[13px] font-medium text-ink">{title}</div>
        {description && <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{description}</div>}
      </div>
      {children && <div className="flex shrink-0 flex-wrap items-center gap-2">{children}</div>}
    </div>
  )
}

export function Field({
  label,
  hint,
  children,
  className = '',
}: {
  label: string
  hint?: ReactNode
  children: ReactNode
  className?: string
}) {
  return (
    <label className={`block ${className}`}>
      <span className="ui-label">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-[12px] leading-relaxed text-muted">{hint}</span>}
    </label>
  )
}

/** Form dialog in the page-kit style: Esc / backdrop ask before discarding edits made inside, focus stays trapped. */
export function Dialog({
  open = true,
  title,
  subtitle,
  description,
  onClose,
  footer,
  maxWidth,
  wide,
  mobileFullscreen,
  children,
}: {
  open?: boolean
  title: string
  /** Same as `description` (kept for v0.3 callers). */
  subtitle?: string
  description?: ReactNode
  onClose: () => void
  footer?: ReactNode
  /** Fixed max width in px (overrides `wide`). */
  maxWidth?: number
  /** true: medium width; 'xl': extra wide (multi-column pickers). */
  wide?: boolean | 'xl'
  /** On phone viewports (< 640px), expand into a full-screen editor sheet for comfortable form editing. */
  mobileFullscreen?: boolean
  children: ReactNode
}) {
  const { mounted, state } = usePresence(open, 140)
  const form = useFormGuard(open, onClose)
  const overlayRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(overlayRef, open)
  if (!mounted) return null
  const desc = description ?? subtitle
  const widthCls = maxWidth ? '' : wide === 'xl' ? 'max-w-4xl' : wide ? 'max-w-2xl' : 'max-w-lg'
  const smWidthCls = maxWidth ? '' : wide === 'xl' ? 'sm:max-w-4xl' : wide ? 'sm:max-w-2xl' : 'sm:max-w-lg'
  return createPortal(
    <div
      ref={overlayRef}
      data-state={state}
      className={`ui-overlay fixed inset-0 z-50 flex items-center justify-center ${mobileFullscreen ? 'p-0 sm:p-4' : 'p-2.5 sm:p-4'}`}
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        style={maxWidth ? { maxWidth } : undefined}
        className={`flex w-full flex-col overflow-hidden bg-canvas shadow-2xl ${
          mobileFullscreen
            ? `h-[100dvh] max-h-none rounded-none border-0 sm:h-auto sm:max-h-[88dvh] sm:rounded-2xl sm:border sm:border-hairline ${smWidthCls}`
            : `max-h-[92dvh] rounded-2xl border border-hairline sm:max-h-[88dvh] ${widthCls}`
        }`}
      >
        <div
          className={`flex items-start justify-between gap-3 px-4 pb-2 sm:gap-4 sm:px-6 sm:pt-5 ${
            mobileFullscreen ? 'border-b border-hairline-soft pb-3 pt-[calc(0.875rem+env(safe-area-inset-top))] sm:border-b-0 sm:pb-2' : 'pt-4'
          }`}
        >
          <div className="min-w-0">
            <h2 className="text-base font-semibold text-ink">{title}</h2>
            {desc && <p className="mt-1 text-[13px] leading-relaxed text-muted">{desc}</p>}
          </div>
          <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn -mr-1.5 -mt-1 shrink-0 sm:-mr-2">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-3.5 sm:px-6 sm:py-4">{children}</div>
        {footer && (
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-hairline-soft bg-surface px-4 py-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:px-6 sm:pb-3">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}

const DRAWER_WIDTH = {
  md: 'max-w-xl',
  lg: 'max-w-2xl',
  xl: 'max-w-4xl',
} as const

/** Right-side slide-over drawer: ui-overlay-drawer motion, Esc stack, form guard and focus trap. */
export function Drawer({
  open = true,
  title,
  subtitle,
  description,
  headerExtra,
  onClose,
  children,
  footer,
  width = 'md',
  flush,
}: {
  open?: boolean
  title: ReactNode
  /** Secondary text under the title. */
  subtitle?: ReactNode
  /** A row above the title (status pills, breadcrumbs). */
  description?: ReactNode
  headerExtra?: ReactNode
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  width?: keyof typeof DRAWER_WIDTH
  flush?: boolean
}) {
  const { mounted, state } = usePresence(open, 180)
  // Same rule as Dialog: Esc / backdrop ask before discarding edits made inside; × closes at once.
  const form = useFormGuard(open, onClose)
  const overlayRef = useRef<HTMLDivElement | null>(null)
  const titleId = useId()
  useFocusTrap(overlayRef, open, 'container')
  if (!mounted) return null
  return createPortal(
    <div
      ref={overlayRef}
      data-state={state}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end"
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className={`flex h-full w-full flex-col border-l border-hairline bg-canvas shadow-2xl ${DRAWER_WIDTH[width]}`}
      >
        <div className="flex items-start justify-between gap-3 border-b border-hairline px-4 py-3.5 pt-[calc(0.875rem+env(safe-area-inset-top))] sm:px-5 sm:py-4">
          <div className="min-w-0 flex-1">
            {description && <div className="mb-1.5 flex flex-wrap items-center gap-1.5">{description}</div>}
            <h2 id={titleId} className="text-[15px] font-semibold leading-snug text-ink">
              {title}
            </h2>
            {subtitle && <div className="mt-1 text-[12.5px] text-muted">{subtitle}</div>}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {headerExtra}
            <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn h-8 w-8 sm:h-7 sm:w-7">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        <div className={flush ? 'flex min-h-0 flex-1 flex-col overflow-hidden' : 'min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-[13px] sm:p-5'}>{children}</div>
        {footer && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft bg-surface px-4 py-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:px-5 sm:pb-3">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}

export function FullscreenComposer({
  open,
  onClose,
  title,
  ariaLabel,
  headerRight,
  footer,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  ariaLabel: string
  headerRight?: ReactNode
  footer?: ReactNode
  children: ReactNode
}) {
  useEscape(open, onClose)
  const [vp, setVp] = useState<{ height: number; offsetTop: number } | null>(null)

  useEffect(() => {
    if (!open) {
      setVp(null)
      return
    }
    const vv = window.visualViewport
    if (!vv) return
    const update = () => setVp({ height: Math.round(vv.height), offsetTop: Math.round(vv.offsetTop) })
    update()
    vv.addEventListener('resize', update)
    vv.addEventListener('scroll', update)
    return () => {
      vv.removeEventListener('resize', update)
      vv.removeEventListener('scroll', update)
    }
  }, [open])

  if (!open) return null
  const style = vp ? { top: `${vp.offsetTop}px`, height: `${vp.height}px` } : undefined

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={ariaLabel}
      style={style}
      className="ui-enter fixed inset-x-0 top-0 z-[60] flex h-[100dvh] flex-col bg-canvas text-ink"
    >
      <header className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline bg-canvas/95 px-3 py-2 pt-[calc(0.5rem+env(safe-area-inset-top))] backdrop-blur sm:px-5 sm:py-3">
        <button
          type="button"
          onClick={onClose}
          className="ui-btn ui-btn-ghost h-9 shrink-0 gap-1 px-2 text-[13px] text-muted hover:text-ink"
          aria-label="收起全屏输入"
        >
          <ChevronDown className="h-4 w-4" />
          <span>收起</span>
        </button>
        <div className="flex min-w-0 flex-1 items-center justify-center">{title}</div>
        <div className="flex shrink-0 items-center justify-end gap-1.5">{headerRight}</div>
      </header>
      <div className="mx-auto flex min-h-0 w-full max-w-3xl flex-1 flex-col overflow-y-auto px-4 py-3 sm:px-6 sm:py-5">
        {children}
      </div>
      {footer && (
        <footer className="shrink-0 border-t border-hairline bg-surface/90 backdrop-blur">
          <div className="mx-auto w-full max-w-3xl px-3 py-2.5 pb-[calc(0.625rem+env(safe-area-inset-bottom))] sm:px-6 sm:py-3">
            {footer}
          </div>
        </footer>
      )}
    </div>,
    document.body,
  )
}
export { PaneSaveBar, Widget } from './widgets'
export { EnvVarsEditor, formatEnvText, parseEnvText, type EnvVar } from './envVars'
export { SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from './selection'
