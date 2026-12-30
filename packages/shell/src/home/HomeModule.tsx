import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ArrowUpRight,
  ArrowUpToLine,
  Bell,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  Eye,
  EyeOff,
  GripVertical,
  LayoutGrid,
  ListChecks,
  Loader2,
  Maximize2,
  Minimize2,
  PanelLeft,
  PanelRight,
  RotateCcw,
  ShieldAlert,
  Sparkles,
} from 'lucide-react'
import { fmtAgo, useFlip } from '@workbench/ui'
import { shellApi as api } from '../services/host'
import { homeSwitcherMeta, mergedSwitcherMeta, FrameLayout as ShellLayout, useSwitcherModules } from '../layout/AppShell'
import { useShellChrome as useShell } from '../services/chrome'
import { useFeatures } from '../services/features'
import { openLink, openTask, resolveActivityLink, useLive, useLiveEvent, type ActivityItem, type Alert, type ModuleSummary, type Tone } from '../services/live'
import { ActivityRow, TaskRow, useShellModuleLabel as useModuleLabel } from '../layout/shared'
import { RUNTIME_LABEL } from '../layout/ConnectorRuntime'
import { extKey, usePlugins } from '../plugins/store'
import { PluginWidget } from '../plugins/PluginWidget'
import { pluginIcon } from '../plugins/icons'
import { shellHome } from './config'
import { buildCanonicalHomeOrder, getRegisteredHomeBlocks, isWidgetModule, normalizeColumnSpan, type ColumnSpan } from './registry'

export const TONE_DOT: Record<Tone, string> = {
  ok: 'bg-tone-ok',
  warn: 'bg-tone-warn',
  error: 'bg-tone-error',
  info: 'bg-tone-info',
  muted: 'bg-tone-muted',
  unknown: 'bg-tone-muted',
}

export const TONE_TEXT: Partial<Record<Tone, string>> = {
  ok: 'text-tone-ok',
  warn: 'text-tone-warn',
  error: 'text-tone-error',
  info: 'text-tone-info',
}

const STATE_LABEL: Record<Tone, string> = {
  ok: '正常',
  warn: '需要关注',
  error: '异常',
  info: '进行中',
  muted: '',
  unknown: '状态未知',
}

const STATE_CHIP: Partial<Record<Tone, string>> = {
  ok: 'bg-tone-ok-soft text-tone-ok ring-1 ring-inset ring-tone-ok-line/80',
  warn: 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80',
  error: 'bg-tone-error-soft text-tone-error ring-1 ring-inset ring-tone-error-line/80',
  info: 'bg-tone-info-soft text-tone-info ring-1 ring-inset ring-tone-info-line/80',
  unknown: 'bg-surface-sunken text-muted ring-1 ring-inset ring-hairline',
}

/** Subtle per-module identity tint for workbench card icons (works in both light & dark). */
const NO_LEAD = { visible: false, render: () => null }
const noLead = () => NO_LEAD

export function StateChip({ tone }: { tone: Tone }) {
  if (!STATE_LABEL[tone]) return null
  return (
    <span className={`inline-flex h-5 shrink-0 items-center gap-1.5 rounded-full px-2 text-[11px] font-medium ${STATE_CHIP[tone] || 'bg-surface-sunken text-muted'}`}>
      <span className={`h-1.5 w-1.5 rounded-full ${TONE_DOT[tone]}`} />
      {STATE_LABEL[tone]}
    </span>
  )
}

// ---------- module card ----------

function CardBody({ s, icon: Icon, editing }: { s: ModuleSummary; icon?: any; editing?: boolean }) {
  const { summary } = useLive()
  // External tools show both dimensions: the card state is 接入 (health + summary), this is 运行.
  const runtime = s.kind === 'connector' ? summary?.connectors.find((c) => c.id === s.module_id)?.runtime.state : undefined
  const tint = shellHome().iconTints?.[s.module_id] || 'border-hairline bg-surface text-body'
  return (
    <>
      <div className="flex items-start gap-3 px-4 pt-4">
        {Icon && (
          <div
            className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:scale-[1.06] ${tint}`}
          >
            <Icon className="h-[18px] w-[18px]" strokeWidth={1.85} />
          </div>
        )}
        <div className="min-w-0 flex-1">
          <div className="flex items-center justify-between gap-2">
            <span className="truncate text-[14px] font-semibold text-ink transition-colors duration-[var(--duration-fast)] group-hover:text-primary">{s.title}</span>
            {!editing && <StateChip tone={s.state} />}
          </div>
          <div className="mt-0.5 flex items-center gap-1.5 text-[12px] text-muted">
            <span className="truncate">{s.headline || '\u00a0'}</span>
            {runtime && runtime !== 'unknown' && (
              <span className={`shrink-0 ${runtime === 'running' ? 'text-muted-soft' : runtime === 'failed' ? 'text-tone-error' : 'text-tone-warn'}`}>
                · 服务{RUNTIME_LABEL[runtime]}
              </span>
            )}
          </div>
        </div>
      </div>
      {s.error && (
        <div className="mx-4 mt-3 truncate rounded-md bg-tone-error-soft px-2.5 py-1 text-[12px] text-tone-error" title={s.error}>
          {s.error}
        </div>
      )}
      <dl className="mt-auto grid grid-cols-2 border-t border-hairline-soft bg-surface/40 pt-px @[340px]:grid-cols-4">
        {s.metrics.slice(0, 4).map((m, i) => (
          <div
            key={m.key}
            className={`min-w-0 px-3 py-2.5 @[400px]:px-4 @[400px]:py-3 ${i % 2 === 1 ? 'border-l border-hairline-soft' : ''} ${
              i >= 2 ? 'border-t border-hairline-soft @[340px]:border-l @[340px]:border-t-0' : ''
            }`}
          >
            <dt className="truncate text-[11px] text-muted">{m.label}</dt>
            <dd className={`mt-0.5 truncate font-mono text-[15px] font-semibold tabular-nums ${TONE_TEXT[m.tone as Tone] || 'text-ink'}`} title={m.value}>
              {m.value}
              {m.unit && <span className="ml-0.5 text-[11px] font-normal text-muted">{m.unit}</span>}
            </dd>
          </div>
        ))}
        {s.metrics.length === 0 && <div className="col-span-2 px-4 py-3 text-[12px] text-muted-soft @[340px]:col-span-4">暂无指标</div>}
      </dl>
    </>
  )
}

const CARD = 'ui-card @container flex h-full min-h-[154px] w-full flex-col overflow-hidden text-left'

/** A module card that opens the module. */
export function ModuleCard({
  s,
  icon,
  editing,
  onOpen,
  style,
}: {
  s: ModuleSummary
  icon?: any
  editing?: boolean
  onOpen: () => void
  style?: React.CSSProperties
}) {
  return (
    <button type="button" onClick={onOpen} style={style} className={`${CARD} ${editing ? '' : 'ui-card-link'} group`}>
      <CardBody s={s} icon={icon} editing={editing} />
    </button>
  )
}

// ---------- alerts ----------

const SEVERITY_RANK: Partial<Record<Tone, number>> = { error: 0, warn: 1 }

export function AlertsBar({ summaries, label }: { summaries: ModuleSummary[]; label: (id: string) => string }) {
  const [expanded, setExpanded] = useState(false)
  const alerts: (Alert & { module: string })[] = summaries
    .flatMap((s) => s.alerts.map((a) => ({ ...a, module: s.module_id })))
    .sort((a, b) => (SEVERITY_RANK[a.severity] ?? 2) - (SEVERITY_RANK[b.severity] ?? 2))

  if (alerts.length === 0) {
    return (
      <div className="ui-card flex h-full min-h-[46px] items-center gap-2.5 px-4 py-3 text-[13px] text-body">
        <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-tone-ok-soft ring-1 ring-inset ring-tone-ok-line">
          <CircleCheck className="h-3.5 w-3.5 text-tone-ok" />
        </span>
        <span className="truncate">一切正常，没有需要处理的告警</span>
      </div>
    )
  }
  const errors = alerts.filter((a) => a.severity === 'error').length
  const head = alerts.slice(0, 4)
  const rest = alerts.slice(4)
  const renderRow = (a: Alert & { module: string }) => (
    <li key={a.module + a.id}>
      <button
        type="button"
        disabled={!a.link}
        onClick={() => openLink(a.link)}
        className="ui-row-hover group flex h-10 w-full items-center gap-3 px-4 text-left"
      >
        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${TONE_DOT[a.severity] || 'bg-tone-muted'}`} />
        <span className="min-w-0 flex-1 truncate">
          <span className="text-[13px] font-medium text-ink">{a.title}</span>
          {a.detail && <span className="ml-2 text-[12px] text-muted">{a.detail}</span>}
        </span>
        <span className="shrink-0 rounded-sm bg-surface-sunken px-1.5 py-px text-[11px] text-muted">{label(a.module)}</span>
        {a.link && <ChevronRight className="h-4 w-4 shrink-0 text-muted-soft transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:translate-x-0.5 group-hover:text-primary" />}
      </button>
    </li>
  )
  return (
    <section aria-label="告警" className="ui-card flex h-full flex-col overflow-hidden">
      <div className="flex h-10 shrink-0 items-center justify-between border-b border-hairline-soft bg-surface/50 px-4">
        <span className="flex items-center gap-2 text-[13px] font-semibold text-ink">
          <span className={`h-2 w-2 rounded-full ${errors ? 'bg-tone-error-bright' : 'bg-tone-warn-bright'}`} />
          需要关注
          <span className="font-mono text-[12px] font-normal text-muted">
            {alerts.length}
            {errors ? ` · ${errors} 项异常` : ''}
          </span>
        </span>
        {rest.length > 0 && (
          <button type="button" onClick={() => setExpanded((v) => !v)} className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/70 hover:text-ink">
            {expanded ? '收起' : `全部 ${alerts.length} 项`}
            <ChevronDown className={`h-3.5 w-3.5 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] ${expanded ? 'rotate-180' : ''}`} />
          </button>
        )}
      </div>
      <ul className="divide-y divide-hairline-soft">{head.map(renderRow)}</ul>
      {rest.length > 0 && (
        <div className="ui-collapse" data-open={expanded}>
          <div>
            <ul className="divide-y divide-hairline-soft border-t border-hairline-soft">{rest.map(renderRow)}</ul>
          </div>
        </div>
      )}
    </section>
  )
}

// ---------- panels ----------

function Panel({ title, count, action, children }: { title: string; count?: number; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="ui-card flex h-full min-h-0 flex-col overflow-hidden">
      <div className="flex h-11 shrink-0 items-center justify-between border-b border-hairline-soft bg-surface/50 px-4">
        <h3 className="flex items-center gap-2 text-[13px]">
          {title}
          {count !== undefined && count > 0 && <span className="font-mono text-[12px] font-normal text-muted">{count}</span>}
        </h3>
        {action}
      </div>
      <div className="flex-1 p-1.5">{children}</div>
    </section>
  )
}

function PanelSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-3 px-3 py-3" aria-busy="true">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex items-start gap-3">
          <div className="ui-skeleton h-4 w-4 rounded-full" />
          <div className="flex-1 space-y-1.5">
            <div className="ui-skeleton h-3 w-3/5" />
            <div className="ui-skeleton h-2.5 w-2/5" />
          </div>
        </div>
      ))}
    </div>
  )
}

function RecentActivity({ label, active }: { label: (id: string) => string; active: boolean }) {
  const { setCenterOpen } = useLive()
  const [items, setItems] = useState<ActivityItem[] | null>(null)
  const lastLoaded = useRef(0)
  const load = useCallback(async (force = false) => {
    if (!force && lastLoaded.current > 0 && Date.now() - lastLoaded.current < 3_000) return
    lastLoaded.current = Date.now()
    try {
      const page = await api<{ items: ActivityItem[] }>('/api/activity?limit=8')
      setItems(page.items)
    } catch {
      setItems((prev) => prev ?? [])
    }
  }, [])
  useEffect(() => {
    if (active) void load(false)
  }, [active, load])
  useLiveEvent((m) => {
    if (m.seq && m.activity) {
      const a = m.activity
      setItems((prev) => [a, ...(prev || []).filter((x) => x.seq !== a.seq)].slice(0, 8))
    } else if (m.type === 'activity.read' || m.type === 'activity.cleared' || m.type === 'reset') {
      lastLoaded.current = 0
      if (active) void load(true)
    }
  })
  return (
    <Panel
      title="最近活动"
      action={
        <button type="button" onClick={() => setCenterOpen(true)} className="inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface hover:text-ink">
          全部 <ArrowUpRight className="h-3 w-3" />
        </button>
      }
    >
      {items === null ? (
        <PanelSkeleton rows={4} />
      ) : items.length === 0 ? (
        <div className="px-3 py-8 text-center text-[13px] text-muted">还没有活动记录</div>
      ) : (
        <div className="max-h-[340px] overflow-y-auto">
          {items.map((a) => {
            const target = resolveActivityLink(a)
            return <ActivityRow key={a.seq} a={a} label={label} clickable onOpen={() => (target ? openLink(target) : setCenterOpen(true))} />
          })}
        </div>
      )}
    </Panel>
  )
}

// ---------- unified home layout & editing ----------

export type { ColumnSpan }

const SPAN_OPTIONS: { value: ColumnSpan; label: string }[] = [
  { value: 3, label: '1/4' },
  { value: 4, label: '1/3' },
  { value: 6, label: '1/2' },
  { value: 8, label: '2/3' },
  { value: 12, label: '整行' },
]

const SPAN_CLASS: Record<ColumnSpan, string> = {
  3: 'col-span-1 @[520px]/main:col-span-3',
  4: 'col-span-1 @[520px]/main:col-span-4',
  6: 'col-span-1 @[520px]/main:col-span-6',
  8: 'col-span-1 @[520px]/main:col-span-8',
  12: 'col-span-1 @[520px]/main:col-span-12',
}

const DEFAULT_SIDE = ['tasks', 'activity']

const normalizeSpan = normalizeColumnSpan

interface HomeBlockDef {
  id: string
  title: string
  icon?: any
  defaultSpan: ColumnSpan
  render: (editing: boolean, index: number) => ReactNode
}

interface Draft {
  order: string[]
  hidden: string[]
  spans: Record<string, number>
  side: string[]
  resetted?: boolean
}

/** Places `id` immediately before (`after = false`) or after (`after = true`) `target` without oscillating on differently-sized items. */
function placeRelative(order: string[], id: string, target: string, after: boolean): string[] {
  if (id === target) return order
  const curIdx = order.indexOf(id)
  const tgtIdx = order.indexOf(target)
  if (curIdx < 0 || tgtIdx < 0) return order
  if (!after && curIdx === tgtIdx - 1) return order
  if (after && curIdx === tgtIdx + 1) return order
  const rest = order.filter((x) => x !== id)
  const at = rest.indexOf(target)
  rest.splice(after ? at + 1 : at, 0, id)
  return rest
}

function moveStep(order: string[], zoneVisible: string[], id: string, dir: -1 | 1): string[] {
  const i = zoneVisible.indexOf(id)
  const target = zoneVisible[i + dir]
  if (!target) return order
  return placeRelative(order, id, target, dir > 0)
}

/** Moves `id` into `zone` at the very start or end of that zone without disturbing the other zone's relative order. */
function moveToZoneEdge(
  order: string[],
  side: string[],
  id: string,
  zone: 'main' | 'side',
  position: 'start' | 'end',
): { order: string[]; side: string[] } {
  const wantSide = zone === 'side'
  const hasSide = side.includes(id)
  const nextSide = wantSide ? (hasSide ? side : [...side, id]) : hasSide ? side.filter((x) => x !== id) : side
  const rest = order.filter((x) => x !== id)
  const nextOrder = position === 'start' ? [id, ...rest] : [...rest, id]
  const orderSame = nextOrder.length === order.length && nextOrder.every((x, i) => x === order[i])
  return {
    order: orderSame ? order : nextOrder,
    side: nextSide,
  }
}

function findScrollContainer(el: HTMLElement | null): HTMLElement | null {
  let cur = el?.parentElement || null
  while (cur) {
    const { overflowY } = window.getComputedStyle(cur)
    if (overflowY === 'auto' || overflowY === 'scroll') return cur
    cur = cur.parentElement
  }
  return (document.scrollingElement as HTMLElement | null) || null
}

/** Lightweight floating drag preview pill so dragging large widgets never obscures drop targets. */
function setCompactDragGhost(e: React.DragEvent, title: string) {
  if (!e.dataTransfer.setDragImage) return
  const ghost = document.createElement('div')
  ghost.textContent = `⠿ ${title}`
  ghost.style.cssText = [
    'position:fixed',
    'top:-9999px',
    'left:-9999px',
    'z-index:9999',
    'padding:6px 12px',
    'border-radius:10px',
    'font-size:13px',
    'font-weight:600',
    'line-height:1.2',
    'white-space:nowrap',
    'pointer-events:none',
    'background:var(--color-canvas)',
    'color:var(--color-ink)',
    'border:1.5px solid var(--color-primary)',
    'box-shadow:0 8px 20px rgba(15,23,42,0.18)',
  ].join(';')
  document.body.appendChild(ghost)
  e.dataTransfer.setDragImage(ghost, 24, 18)
  window.requestAnimationFrame(() => ghost.remove())
}

// ---------- module panel (sidebar) ----------

/** The home module's sidebar panel: every module with its live state, plus workbench shortcuts. */
function HomePanel() {
  const { setModule, openConnectors } = useShell()
  const { summary, tasks, unread, setCenterOpen } = useLive()
  const metas = useSwitcherModules()
  const running = tasks.filter((t) => t.status === 'running').length
  const row = 'flex h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] text-body hover:bg-surface-strong/70 hover:text-ink'
  return (
    <div>
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-1">模块状态</div>
      {metas.map((m) => {
        const s = summary?.summaries.find((x) => x.module_id === m.id)
        const Icon = m.icon
        return (
          <button key={m.id} type="button" onClick={() => setModule(m.id)} className={`${row} h-auto py-1.5`}>
            <Icon className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
            <span className="min-w-0 flex-1">
              <span className="block truncate">{m.label}</span>
              {s?.headline && <span className="block truncate text-[11px] text-muted">{s.headline}</span>}
            </span>
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${s ? TONE_DOT[s.state] : 'bg-tone-muted'}`} title={s ? STATE_LABEL[s.state] : '加载中'} />
          </button>
        )
      })}
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-4">工作台</div>
      <button type="button" onClick={() => openConnectors('bus')} className={row}>
        <Sparkles className="h-4 w-4 shrink-0 text-primary" strokeWidth={1.8} />
        <span className="flex-1">能力与插槽总线</span>
      </button>
      <button type="button" onClick={() => setCenterOpen(true)} className={row}>
        <Bell className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
        <span className="flex-1">通知中心</span>
        {unread > 0 && <span className="rounded-sm bg-tone-error-soft px-1.5 font-mono text-[11px] font-semibold leading-[18px] text-tone-error">{unread}</span>}
      </button>
      <div className={`${row} pointer-events-none`}>
        <ListChecks className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
        <span className="flex-1">后台任务</span>
        <span className={`font-mono text-[11px] ${running ? 'text-tone-info' : 'text-muted'}`}>{running ? `${running} 运行中` : tasks.length || ''}</span>
      </div>
    </div>
  )
}

// ---------- page ----------

function HomeHostMount({ host }: { host: HTMLElement }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.appendChild(host)
    return () => {
      if (host.parentNode === el) el.removeChild(host)
    }
  }, [host])
  return <div ref={ref} />
}

/** Workbench home page: every widget, alert bar, panel and module card participates in free layout positioning across the 12-col main grid and right 1/4 vertical sidebar. */
export function HomeModule({ active }: { active: boolean }) {
  const { setModule, notify, authStatus, openConnectors } = useShell()
  const { enabled: featureEnabled } = useFeatures()
  const { summary, tasks, reloadSummary } = useLive()
  const metas = useSwitcherModules()
  const label = useModuleLabel()
  const [everActive, setEverActive] = useState(active)
  const host = useMemo(() => (typeof document === 'undefined' ? null : document.createElement('div')), [])
  useEffect(() => {
    if (active) setEverActive(true)
  }, [active])
  const [draft, setDraftState] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const [dragId, setDragId] = useState<string | null>(null)
  const [dragZone, setDragZone] = useState<'main' | 'side' | null>(null)
  const [dragEdge, setDragEdge] = useState<'main-top' | 'main-bottom' | 'side-top' | 'side-bottom' | 'dock-main-top' | 'dock-side' | null>(null)
  const [compactEdit, setCompactEdit] = useState(false)
  const [focusId, setFocusId] = useState<string | null>(null)
  const refs = useRef(new Map<string, HTMLDivElement>())
  const layoutRef = useRef<HTMLDivElement | null>(null)
  const dragIdRef = useRef<string | null>(null)
  const lastSwapRef = useRef<{ targetId: string; ts: number; x: number; y: number } | null>(null)

  const setDraft = useCallback((fn: (d: Draft) => Draft) => setDraftState((d) => (d ? fn(d) : d)), [])
  const clearDrag = useCallback(() => {
    dragIdRef.current = null
    lastSwapRef.current = null
    setDragId(null)
    setDragZone(null)
    setDragEdge(null)
  }, [])

  const summaries = summary?.summaries || []
  const alertCount = summaries.reduce((n, s) => n + s.alerts.length, 0)
  const running = tasks.filter((t) => t.status === 'running').length

  const iconOf = useCallback(
    (id: string) => metas.find((m) => m.id === id)?.icon || mergedSwitcherMeta(id)?.icon,
    [metas],
  )

  const plugins = usePlugins()
  const { leadBlock: leadSpec, Banner } = shellHome()
  const leadId = leadSpec?.id || ''
  const leadHidden = Boolean(leadId && summary?.layout.hidden?.includes(leadId))
  const lead = (leadSpec?.useLead || noLead)(active && !!summary && !leadHidden)

  // 「不再显示」: hide the block through the normal layout (synced with the other layout settings).
  const dismissOnboarding = useCallback(async () => {
    const l = summary?.layout
    if (!l) return
    try {
      await api('/api/workspace/layout', {
        method: 'PUT',
        body: JSON.stringify({
          order: l.order.includes(leadId) ? l.order : [leadId, ...l.order],
          hidden: Array.from(new Set([...l.hidden, leadId])),
          spans: l.spans || {},
          side: l.side || [],
        }),
      })
      await reloadSummary()
      notify(`已隐藏「${leadSpec?.title || ''}」，可在「编辑布局」中恢复`)
    } catch (e: any) {
      notify(`隐藏失败：${e.message}`, true)
    }
  }, [summary?.layout, reloadSummary, notify, leadId, leadSpec?.title])

  // Span / side of each block, read by plugin widgets when they render (set once the layout is known).
  const placeRef = useRef<{ spans: Record<string, number>; side: Set<string> }>({ spans: {}, side: new Set() })
  const blocks = useMemo(() => {
    const map = new Map<string, HomeBlockDef>()
    if (leadSpec && lead.visible) {
      map.set(leadId, {
        id: leadId,
        title: leadSpec.title,
        icon: leadSpec.icon,
        defaultSpan: 12,
        render: (editing) => lead.render(editing, editing ? undefined : dismissOnboarding),
      })
    }
    map.set('alerts', {
      id: 'alerts',
      title: '告警状态',
      icon: ShieldAlert,
      defaultSpan: 12,
      render: () => <AlertsBar summaries={summaries} label={label} />,
    })
    const summaryIds = new Set(summaries.map((s) => s.module_id))
    const serverSpecs = new Map((summary?.blocks || []).map((b) => [b.id, b]))
    for (const reg of getRegisteredHomeBlocks()) {
      if (reg.requiresSummary && !summaryIds.has(reg.requiresSummary)) continue
      if (reg.requiresFeature && !featureEnabled(reg.requiresFeature)) continue
      const srv = serverSpecs.get(reg.id)
      map.set(reg.id, {
        id: reg.id,
        title: srv?.title || reg.title,
        icon: reg.icon,
        defaultSpan: normalizeSpan(srv?.default_span, reg.defaultSpan),
        render: (editing, index) => reg.render({ active, editing, index }),
      })
    }
    for (const s of summaries) {
      if (isWidgetModule(s.module_id)) continue
      const Icon = iconOf(s.module_id)
      const srv = serverSpecs.get(s.module_id)
      map.set(s.module_id, {
        id: s.module_id,
        title: srv?.title || s.title,
        icon: Icon,
        defaultSpan: normalizeSpan(srv?.default_span, 4),
        render: (editing, i) => (
          <ModuleCard
            s={s}
            icon={Icon}
            editing={editing}
            onOpen={() => (mergedSwitcherMeta(s.module_id) ? openLink({ module: s.module_id }) : setModule(s.module_id))}
            style={editing ? undefined : { ['--i' as any]: Math.min(i, 8) }}
          />
        ),
      })
    }
    map.set('tasks', {
      id: 'tasks',
      title: '后台任务',
      icon: ListChecks,
      defaultSpan: 6,
      render: () => (
        <Panel title="后台任务" count={running}>
          {tasks.length === 0 ? (
            <div className="px-3 py-7 text-center text-[12px] text-muted">没有运行中或刚结束的任务</div>
          ) : (
            <div className="max-h-[300px] overflow-y-auto">
              {tasks.slice(0, 6).map((t) => (
                <TaskRow key={t.id} t={t} label={label} onOpen={() => openTask(t)} />
              ))}
            </div>
          )}
        </Panel>
      ),
    })
    map.set('activity', {
      id: 'activity',
      title: '最近活动',
      icon: Sparkles,
      defaultSpan: 6,
      render: () => <RecentActivity label={label} active={active} />,
    })
    // Frontend plugin widgets ("plugin:<id>:<widget>"): every enabled plugin's declared widgets.
    for (const p of plugins.plugins) {
      if (!p.enabled) continue
      for (const w of p.manifest.contributes?.widgets || []) {
        const id = `${extKey(p)}:${w.id}`
        const span = ([3, 4, 6, 8, 12].includes(w.default_span || 4) ? w.default_span || 4 : 4) as ColumnSpan
        map.set(id, {
          id,
          title: w.title,
          icon: pluginIcon(p),
          defaultSpan: span,
          render: (editing) => (
            <PluginWidget
              plugin={p}
              widget={w}
              runtime={plugins.runtime[p.id]}
              active={active}
              editing={editing}
              span={placeRef.current.spans[id] || span}
              inSide={placeRef.current.side.has(id)}
            />
          ),
        })
      }
    }
    return map
  }, [summaries, summary?.blocks, label, active, iconOf, setModule, running, tasks, plugins, leadSpec, leadId, lead, dismissOnboarding, featureEnabled])

  const defaultOrder = useMemo(() => buildCanonicalHomeOrder(leadId, summaries, summary?.blocks), [leadId, summaries, summary?.blocks])

  // Merge server layout order with any client-known blocks so nothing is accidentally omitted.
  const effectiveOrder = useMemo(() => {
    const base = draft ? draft.order : summary?.layout.order || []
    const seen = new Set<string>()
    const out: string[] = []
    for (const id of base) {
      if (blocks.has(id) && !seen.has(id)) {
        seen.add(id)
        out.push(id)
      }
    }
    for (const id of defaultOrder) {
      if (blocks.has(id) && !seen.has(id)) {
        seen.add(id)
        out.push(id)
      }
    }
    for (const id of blocks.keys()) {
      if (!seen.has(id)) {
        seen.add(id)
        out.push(id)
      }
    }
    return out
  }, [draft, summary?.layout.order, defaultOrder, blocks])

  const effectiveHidden = useMemo(() => {
    const raw = draft ? draft.hidden : summary?.layout.hidden || []
    return raw.filter((id) => blocks.has(id))
  }, [draft, summary?.layout.hidden, blocks])

  const effectiveSide = useMemo(() => {
    const raw = draft ? draft.side : summary?.layout.side || []
    return raw.filter((id) => blocks.has(id))
  }, [draft, summary?.layout.side, blocks])

  const sideSet = useMemo(() => new Set(effectiveSide), [effectiveSide])
  const effectiveSpans = draft ? draft.spans : summary?.layout.spans || {}

  placeRef.current = { spans: effectiveSpans, side: sideSet }
  const visibleMainIds = useMemo(
    () => effectiveOrder.filter((id) => !effectiveHidden.includes(id) && !sideSet.has(id) && blocks.has(id)),
    [effectiveOrder, effectiveHidden, sideSet, blocks],
  )
  const visibleSideIds = useMemo(
    () => effectiveOrder.filter((id) => !effectiveHidden.includes(id) && sideSet.has(id) && blocks.has(id)),
    [effectiveOrder, effectiveHidden, sideSet, blocks],
  )
  const hiddenIds = useMemo(
    () => effectiveOrder.filter((id) => effectiveHidden.includes(id) && blocks.has(id)),
    [effectiveOrder, effectiveHidden, blocks],
  )

  const flipKey = draft
    ? `m:${visibleMainIds.join(',')}|s:${visibleSideIds.join(',')}|w:${visibleMainIds.map((id) => effectiveSpans[id] || blocks.get(id)?.defaultSpan || 6).join(',')}`
    : ''
  useFlip(layoutRef, flipKey, { skipId: dragId, resetKey: `${draft !== null}:${compactEdit}` })

  // Smooth edge auto-scroll of the main scroll container while dragging a block near viewport top/bottom.
  useEffect(() => {
    if (!dragId) return
    const scroller = findScrollContainer(layoutRef.current)
    if (!scroller) return

    let pointerY: number | null = null
    let rafId = 0
    let lastTs = 0
    const EDGE = 112
    const MAX_PX_PER_FRAME = 24

    const onDragOverWindow = (e: DragEvent) => {
      if (e.clientY === 0 && e.clientX === 0) return
      pointerY = e.clientY
    }

    const tick = (ts: number) => {
      if (pointerY !== null) {
        const dt = lastTs ? Math.min((ts - lastTs) / 16.67, 2.5) : 1
        const isDoc = scroller === document.documentElement || scroller === document.body
        const rect = isDoc ? { top: 0, bottom: window.innerHeight } : scroller.getBoundingClientRect()

        let velocity = 0
        if (pointerY < rect.top + EDGE) {
          const ratio = Math.min(1, Math.max(0, (rect.top + EDGE - pointerY) / EDGE))
          velocity = -(3 + ratio * ratio * MAX_PX_PER_FRAME)
        } else if (pointerY > rect.bottom - EDGE) {
          const ratio = Math.min(1, Math.max(0, (pointerY - (rect.bottom - EDGE)) / EDGE))
          velocity = 3 + ratio * ratio * MAX_PX_PER_FRAME
        }

        if (velocity !== 0) {
          scroller.scrollTop += velocity * dt
        }
      }
      lastTs = ts
      rafId = window.requestAnimationFrame(tick)
    }

    window.addEventListener('dragover', onDragOverWindow, true)
    rafId = window.requestAnimationFrame(tick)
    return () => {
      window.removeEventListener('dragover', onDragOverWindow, true)
      window.cancelAnimationFrame(rafId)
    }
  }, [dragId])

  useLayoutEffect(() => {
    if (draft && focusId) refs.current.get(focusId)?.focus()
  }, [draft, visibleMainIds, visibleSideIds, focusId])

  useEffect(() => {
    if (active && window.location.hash !== '#home') window.history.replaceState(null, '', '#home')
    if (!active && dragIdRef.current) clearDrag()
  }, [active, clearDrag])

  // Defer mounting until the home tab is visited at least once; afterwards keep its DOM tree alive
  // in an off-screen portal host (mirroring KeptAlivePage) so returning to Home is instantaneous.
  if (!everActive) return null

  const editing = draft !== null
  const showSide = editing || visibleSideIds.length > 0

  const startEdit = () => {
    setFocusId(null)
    clearDrag()
    setDraftState({
      order: [...effectiveOrder],
      hidden: [...effectiveHidden],
      spans: { ...(summary?.layout.spans || {}) },
      side: [...effectiveSide],
    })
  }

  const cancelEdit = () => {
    clearDrag()
    setCompactEdit(false)
    setDraftState(null)
  }

  const resetDefault = () => {
    setFocusId(null)
    clearDrag()
    setDraftState({
      order: [...defaultOrder],
      hidden: [],
      spans: {},
      side: (summary?.blocks?.some((b) => b.default_side) ? summary.blocks.filter((b) => b.default_side).map((b) => b.id) : DEFAULT_SIDE).filter((id) => blocks.has(id)),
      resetted: true,
    })
  }

  const setHidden = (id: string, hide: boolean) => {
    setDraft((d) => ({
      ...d,
      resetted: false,
      hidden: hide ? Array.from(new Set([...d.hidden, id])) : d.hidden.filter((x) => x !== id),
    }))
  }

  const setSpan = (id: string, span: ColumnSpan) => {
    const def = blocks.get(id)?.defaultSpan
    setDraft((d) => {
      const next = { ...d.spans }
      if (span === def) delete next[id]
      else next[id] = span
      return { ...d, resetted: false, spans: next }
    })
  }

  const setInSide = (id: string, inSide: boolean) => {
    setFocusId(id)
    setDraft((d) => {
      const has = d.side.includes(id)
      if (has === inSide) return d
      const nextSide = inSide ? [...d.side, id] : d.side.filter((x) => x !== id)
      return { ...d, resetted: false, side: nextSide }
    })
  }

  const stepBlock = (id: string, zone: 'main' | 'side', dir: -1 | 1) => {
    const list = zone === 'side' ? visibleSideIds : visibleMainIds
    setFocusId(id)
    setDraft((d) => {
      const nextOrder = moveStep(d.order, list, id, dir)
      return nextOrder === d.order ? d : { ...d, resetted: false, order: nextOrder }
    })
  }

  const moveToTop = (id: string, zone: 'main' | 'side') => {
    setFocusId(id)
    setDraft((d) => {
      const { order, side } = moveToZoneEdge(d.order, d.side, id, zone, 'start')
      if (order === d.order && side === d.side) return d
      return { ...d, resetted: false, order, side }
    })
  }

  const dropAtEdge = (zone: 'main' | 'side', position: 'start' | 'end') => {
    const activeDragId = dragIdRef.current || dragId
    if (!activeDragId) return
    setDraft((d) => {
      const { order, side } = moveToZoneEdge(d.order, d.side, activeDragId, zone, position)
      if (order === d.order && side === d.side) return d
      return { ...d, resetted: false, order, side }
    })
  }

  const dropIntoZone = (zone: 'main' | 'side', targetId?: string, after?: boolean) => {
    const activeDragId = dragIdRef.current || dragId
    if (!activeDragId) return
    setDraft((d) => {
      const inSide = d.side.includes(activeDragId)
      const wantSide = zone === 'side'
      let nextSide = d.side
      if (inSide !== wantSide) {
        nextSide = wantSide ? [...d.side, activeDragId] : d.side.filter((x) => x !== activeDragId)
      }
      let nextOrder = d.order
      if (targetId && targetId !== activeDragId) {
        nextOrder = placeRelative(d.order, activeDragId, targetId, !!after)
      } else if (inSide !== wantSide) {
        // Cross-zone drop onto container empty space: place at end of order so it lands at bottom of target zone.
        nextOrder = [...d.order.filter((x) => x !== activeDragId), activeDragId]
      }
      if (nextSide === d.side && nextOrder === d.order) return d
      return { ...d, resetted: false, side: nextSide, order: nextOrder }
    })
  }

  const save = async () => {
    if (!draft) return
    setSaving(true)
    try {
      const payload = draft.resetted
        ? { order: [] }
        : { order: draft.order, hidden: draft.hidden, spans: draft.spans, side: draft.side }
      await api('/api/workspace/layout', { method: 'PUT', body: JSON.stringify(payload) })
      await reloadSummary()
      clearDrag()
      setCompactEdit(false)
      setDraftState(null)
    } catch (e: any) {
      notify(`保存布局失败：${e.message}`, true)
    } finally {
      setSaving(false)
    }
  }

  const renderEditableBlock = (id: string, i: number, zone: 'main' | 'side') => {
    const def = blocks.get(id)!
    const list = zone === 'side' ? visibleSideIds : visibleMainIds
    const span = normalizeSpan(effectiveSpans[id], def.defaultSpan)
    const outerCls = zone === 'main' ? SPAN_CLASS[span] : ''
    const Icon = def.icon

    return (
      <div
        key={id}
        data-flip-id={id}
        ref={(el) => {
          if (el) refs.current.set(id, el)
          else refs.current.delete(id)
        }}
        tabIndex={0}
        draggable
        aria-label={`${def.title}，位于${zone === 'side' ? '右侧栏' : '主区域'}第 ${i + 1} 个，共 ${list.length} 个。方向键移动位置`}
        onDragStart={(e) => {
          dragIdRef.current = id
          lastSwapRef.current = null
          setDragId(id)
          e.dataTransfer.effectAllowed = 'move'
          e.dataTransfer.setData('text/plain', id)
          setCompactDragGhost(e, def.title)
        }}
        onDragOver={(e) => {
          e.preventDefault()
          e.stopPropagation()
          setDragZone(zone)
          setDragEdge(null)
          const activeDragId = dragIdRef.current || dragId
          if (!activeDragId || activeDragId === id) return

          // Prevent flip-animation ping-pong when dragging tall blocks past short ones.
          const last = lastSwapRef.current
          if (last && last.targetId === id && Date.now() - last.ts < 260) {
            const moved = Math.hypot(e.clientX - last.x, e.clientY - last.y)
            if (moved < 20) return
          }

          const r = e.currentTarget.getBoundingClientRect()
          let after: boolean
          if (zone === 'side') {
            after = e.clientY > r.top + r.height / 2
          } else {
            const dragEl = refs.current.get(activeDragId)
            const dr = dragEl?.getBoundingClientRect()
            const sameRow = dr ? Math.abs(dr.top - r.top) < Math.min(dr.height, r.height) * 0.5 : true
            after = sameRow ? e.clientX > r.left + r.width / 2 : e.clientY > r.top + r.height / 2
          }
          lastSwapRef.current = { targetId: id, ts: Date.now(), x: e.clientX, y: e.clientY }
          dropIntoZone(zone, id, after)
        }}
        onDragEnd={clearDrag}
        onDrop={(e) => {
          e.preventDefault()
          e.stopPropagation()
          clearDrag()
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
            e.preventDefault()
            stepBlock(id, zone, -1)
          } else if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
            e.preventDefault()
            stepBlock(id, zone, 1)
          }
        }}
        className={`${outerCls} flex min-w-0 cursor-grab flex-col overflow-hidden rounded-[var(--radius-xl)] bg-canvas select-none ring-1 transition-[box-shadow,opacity] duration-[var(--duration-fast)] active:cursor-grabbing focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary ${
          dragId === id ? 'opacity-45 ring-2 ring-dashed ring-primary' : 'ring-primary/30 shadow-xs hover:ring-primary/65'
        }`}
      >
        {/* Dedicated top edit strip so narrow 1/4 or right-sidebar cards never overlap their title */}
        <div
          draggable={false}
          onMouseDown={(e) => e.stopPropagation()}
          onClick={(e) => e.stopPropagation()}
          className={`flex flex-wrap items-center justify-between gap-1.5 bg-primary-soft/55 px-2.5 ${
            compactEdit ? 'py-2.5' : 'border-b border-primary/15 py-1.5'
          }`}
        >
          <span className="flex min-w-0 items-center gap-1.5 text-[12px] font-semibold text-primary-ink">
            <GripVertical className="h-3.5 w-3.5 shrink-0 opacity-75" aria-hidden />
            {compactEdit && Icon && <Icon className="h-3.5 w-3.5 shrink-0 opacity-85" aria-hidden />}
            <span className="truncate">{def.title}</span>
          </span>

          <div className="flex flex-wrap items-center gap-1">
            {zone === 'main' && (
              <div className="hidden items-center rounded-md bg-canvas/85 p-0.5 ring-1 ring-hairline/70 sm:flex" role="group" aria-label={`${def.title} 宽度`}>
                {SPAN_OPTIONS.map((opt) => {
                  const activeSpan = span === opt.value
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => setSpan(id, opt.value)}
                      title={`占主区宽度：${opt.label}`}
                      className={`rounded px-1.5 py-0.5 font-mono text-[11px] transition-colors duration-[var(--duration-fast)] active:scale-[0.96] ${
                        activeSpan ? 'bg-primary font-semibold text-on-primary shadow-2xs' : 'text-muted hover:text-ink'
                      }`}
                    >
                      {opt.label}
                    </button>
                  )
                })}
              </div>
            )}

            <button
              type="button"
              onClick={() => setInSide(id, zone === 'main')}
              title={zone === 'main' ? '移至最右侧 1/4 竖向侧边栏' : '移回左侧主内容区'}
              aria-label={zone === 'main' ? `将 ${def.title} 移至右侧栏` : `将 ${def.title} 移回主区`}
              className="inline-flex h-6 items-center gap-1 rounded-md border border-hairline bg-canvas px-1.5 text-[11px] font-medium text-body hover:border-primary/40 hover:text-primary active:scale-[0.96]"
            >
              {zone === 'main' ? (
                <>
                  <PanelRight className="h-3 w-3" />
                  <span className="hidden sm:inline">右侧</span>
                </>
              ) : (
                <>
                  <PanelLeft className="h-3 w-3" />
                  <span>主区</span>
                </>
              )}
            </button>

            <div className="flex items-center gap-0.5">
              <button
                type="button"
                disabled={i === 0}
                onClick={() => moveToTop(id, zone)}
                title={zone === 'side' ? '置顶到右侧栏最上方' : '置顶到主区最上方'}
                aria-label={`置顶 ${def.title}`}
                className="ui-icon-btn h-6 w-6 bg-canvas/80 disabled:opacity-30"
              >
                <ArrowUpToLine className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                disabled={i === 0}
                onClick={() => stepBlock(id, zone, -1)}
                title={zone === 'side' ? '上移' : '向前移动'}
                aria-label={`${zone === 'side' ? '上移' : '向前移动'} ${def.title}`}
                className="ui-icon-btn h-6 w-6 bg-canvas/80 disabled:opacity-30"
              >
                {zone === 'side' ? <ArrowUp className="h-3.5 w-3.5" /> : <ArrowLeft className="h-3.5 w-3.5" />}
              </button>
              <button
                type="button"
                disabled={i === list.length - 1}
                onClick={() => stepBlock(id, zone, 1)}
                title={zone === 'side' ? '下移' : '向后移动'}
                aria-label={`${zone === 'side' ? '下移' : '向后移动'} ${def.title}`}
                className="ui-icon-btn h-6 w-6 bg-canvas/80 disabled:opacity-30"
              >
                {zone === 'side' ? <ArrowDown className="h-3.5 w-3.5" /> : <ArrowRight className="h-3.5 w-3.5" />}
              </button>
              <button
                type="button"
                onClick={() => setHidden(id, true)}
                title={`隐藏 ${def.title}`}
                aria-label={`隐藏 ${def.title}`}
                className="ui-icon-btn h-6 w-6 bg-canvas/80 text-muted hover:text-tone-error"
              >
                <EyeOff className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>

        {!compactEdit && (
          <div className="pointer-events-none flex-1 opacity-95 [&>*]:rounded-none [&>*]:border-0 [&>*]:shadow-none">
            {def.render(true, i)}
          </div>
        )}
      </div>
    )
  }

  const content = (
    <>
      <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
        <div>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-2xl">{homeSwitcherMeta().label}</h1>
            {authStatus?.app_id && authStatus.app_id !== 'dashbord' && (
              <span className="inline-flex items-center rounded-full border border-primary/30 bg-primary-soft px-2.5 py-0.5 text-[11.5px] font-medium text-primary-ink">
                {authStatus.app_name || authStatus.app_id} · 独立数据库预览
              </span>
            )}
            <button
              type="button"
              onClick={() => openConnectors('bus')}
              title="查看跨模块 CapabilityBroker、扩展插槽与懒激活实时状态"
              className="inline-flex items-center gap-1 rounded-full border border-hairline bg-surface px-2.5 py-0.5 text-[11.5px] font-medium text-body transition-colors hover:border-primary/40 hover:text-primary"
            >
              <Sparkles className="h-3 w-3 text-primary" />
              能力与插槽总线
            </button>
          </div>
          <p className="mt-1 flex flex-wrap items-center gap-x-2 text-[13px] text-muted">
            {summary ? (
              <>
                <span>{summaries.length} 个模块</span>
                <span className="text-hairline-strong">·</span>
                <span className={alertCount ? 'text-tone-warn' : ''}>{alertCount ? `${alertCount} 项需要关注` : '没有告警'}</span>
                {running > 0 && (
                  <>
                    <span className="text-hairline-strong">·</span>
                    <span className="text-tone-info">{running} 个任务运行中</span>
                  </>
                )}
                <span className="text-hairline-strong">·</span>
                <span>汇总于 {fmtAgo(summary.generated_at)}</span>
              </>
            ) : (
              '所有模块与已接入工具的状态总览'
            )}
          </p>
        </div>
        {summary &&
          (editing ? (
            <div className="ui-enter flex flex-wrap items-center gap-2">
              <button type="button" onClick={resetDefault} className="ui-btn ui-btn-ghost text-muted hover:text-ink">
                <RotateCcw className="h-3.5 w-3.5" /> 恢复默认
              </button>
              <button type="button" onClick={cancelEdit} className="ui-btn">
                取消
              </button>
              <button type="button" onClick={save} disabled={saving} className="ui-btn ui-btn-primary">
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                保存布局
              </button>
            </div>
          ) : (
            <button type="button" onClick={startEdit} className="ui-btn">
              <LayoutGrid className="h-3.5 w-3.5" /> 编辑布局
            </button>
          ))}
      </div>

      {!summary ? (
        <div className="grid gap-4 md:grid-cols-2" aria-busy="true">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className={`${CARD} border-hairline p-4`}>
              <div className="flex items-center gap-3">
                <div className="ui-skeleton h-8 w-8 rounded-md" />
                <div className="flex-1 space-y-1.5">
                  <div className="ui-skeleton h-3.5 w-1/3" />
                  <div className="ui-skeleton h-2.5 w-1/2" />
                </div>
              </div>
              <div className="mt-auto grid grid-cols-2 gap-4 pt-6 sm:grid-cols-4">
                {Array.from({ length: 4 }, (_, j) => (
                  <div key={j} className="ui-skeleton h-6" />
                ))}
              </div>
            </div>
          ))}
        </div>
      ) : (
        <div className="@container/home space-y-4">
          {editing && (
            <div className="ui-enter sticky top-2 z-20 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/35 bg-canvas/95 px-3.5 py-2.5 text-[12px] shadow-md backdrop-blur-md">
              {dragId ? (
                <div className="flex flex-1 flex-wrap items-center gap-2">
                  <span className="flex items-center gap-1.5 font-medium text-primary-ink">
                    <GripVertical className="h-3.5 w-3.5 shrink-0" />
                    正在拖动「{blocks.get(dragId)?.title}」
                  </span>
                  <div
                    onDragOver={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      setDragZone('main')
                      setDragEdge('dock-main-top')
                    }}
                    onDragLeave={() => setDragEdge((prev) => (prev === 'dock-main-top' ? null : prev))}
                    onDrop={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      dropAtEdge('main', 'start')
                      clearDrag()
                    }}
                    className={`inline-flex items-center gap-1.5 rounded-lg border border-dashed px-3 py-1 font-medium transition-colors duration-[var(--duration-fast)] ${
                      dragEdge === 'dock-main-top'
                        ? 'border-primary bg-primary text-on-primary shadow-xs'
                        : 'border-primary/45 bg-primary-soft text-primary-ink'
                    }`}
                  >
                    <ArrowUpToLine className="h-3.5 w-3.5" />
                    松手置顶到主区最上方
                  </div>
                  <div
                    onDragOver={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      setDragZone('side')
                      setDragEdge('dock-side')
                    }}
                    onDragLeave={() => setDragEdge((prev) => (prev === 'dock-side' ? null : prev))}
                    onDrop={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      dropAtEdge('side', 'end')
                      clearDrag()
                    }}
                    className={`inline-flex items-center gap-1.5 rounded-lg border border-dashed px-3 py-1 font-medium transition-colors duration-[var(--duration-fast)] ${
                      dragEdge === 'dock-side'
                        ? 'border-primary bg-primary text-on-primary shadow-xs'
                        : 'border-primary/45 bg-primary-soft text-primary-ink'
                    }`}
                  >
                    <PanelRight className="h-3.5 w-3.5" />
                    松手移至右侧边栏
                  </div>
                </div>
              ) : (
                <span className="flex min-w-0 items-center gap-2 text-primary-ink">
                  <GripVertical className="h-3.5 w-3.5 shrink-0" />
                  <span className="truncate">
                    拖动组件调序（靠近页面上下边缘自动滚动），或切换紧凑视图一屏快速排版；支持置顶与一键移至右侧栏。
                  </span>
                </span>
              )}

              <div className="flex shrink-0 items-center gap-2">
                <span className="hidden font-mono text-[11px] text-muted sm:inline">
                  主区 {visibleMainIds.length} · 右侧栏 {visibleSideIds.length}
                </span>
                <button
                  type="button"
                  onClick={() => setCompactEdit((v) => !v)}
                  className={`inline-flex h-7 items-center gap-1.5 rounded-lg border px-2.5 text-[12px] font-medium transition-colors ${
                    compactEdit
                      ? 'border-primary bg-primary text-on-primary shadow-2xs'
                      : 'border-hairline bg-canvas text-body hover:border-primary/40 hover:text-primary'
                  }`}
                  title={compactEdit ? '展开卡片完整预览' : '折叠卡片内容，一屏内快速拖拽排序'}
                >
                  {compactEdit ? <Maximize2 className="h-3.5 w-3.5" /> : <Minimize2 className="h-3.5 w-3.5" />}
                  {compactEdit ? '完整预览' : '紧凑排序'}
                </button>
                <button type="button" onClick={save} disabled={saving} className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]">
                  {saving && <Loader2 className="h-3 w-3 animate-spin" />}
                  保存
                </button>
              </div>
            </div>
          )}

          {Banner && <Banner />}
          <div
            ref={layoutRef}
            className={
              showSide
                ? `grid gap-5 @[960px]/home:grid-cols-[minmax(0,3fr)_minmax(272px,1fr)] ${editing ? 'items-stretch' : 'items-start'}`
                : ''
            }
          >
            {/* Main area (3/4 width when right rail has items, full width when right rail is empty) */}
            <div
              onDragOver={
                editing
                  ? (e) => {
                      e.preventDefault()
                      setDragZone('main')
                      setDragEdge(null)
                      const activeDragId = dragIdRef.current || dragId
                      if (activeDragId && draft?.side.includes(activeDragId) && visibleMainIds.length === 0) {
                        dropIntoZone('main')
                      }
                    }
                  : undefined
              }
              onDrop={
                editing
                  ? (e) => {
                      e.preventDefault()
                      const activeDragId = dragIdRef.current || dragId
                      if (activeDragId && draft?.side.includes(activeDragId)) dropAtEdge('main', 'end')
                      clearDrag()
                    }
                  : undefined
              }
              className={`@container/main min-w-0 ${
                editing
                  ? `flex flex-col rounded-xl border border-dashed p-3 transition-colors duration-[var(--duration-fast)] ${
                      dragZone === 'main' ? 'border-primary bg-primary-soft/20' : 'border-hairline-strong/80 bg-surface/35'
                    }`
                  : ''
              }`}
            >
              {editing && (
                <div
                  onDragOver={(e) => {
                    if (!dragIdRef.current && !dragId) return
                    e.preventDefault()
                    e.stopPropagation()
                    setDragZone('main')
                    setDragEdge('main-top')
                  }}
                  onDragLeave={() => setDragEdge((prev) => (prev === 'main-top' ? null : prev))}
                  onDrop={(e) => {
                    e.preventDefault()
                    e.stopPropagation()
                    dropAtEdge('main', 'start')
                    clearDrag()
                  }}
                  className={`mb-3 flex h-8 items-center justify-between rounded-lg px-2 transition-colors duration-[var(--duration-fast)] ${
                    dragId
                      ? dragEdge === 'main-top'
                        ? 'border border-dashed border-primary bg-primary-soft text-primary-ink'
                        : 'border border-dashed border-primary/30 bg-primary-soft/25 text-primary-ink/80'
                      : ''
                  }`}
                >
                  <span className="ui-eyebrow flex items-center gap-1.5">
                    {dragId ? (
                      <>
                        <ArrowUpToLine className="h-3.5 w-3.5 text-primary" />
                        <span className="normal-case tracking-normal text-primary-ink">
                          {dragEdge === 'main-top' ? '松手置顶到主区最上方' : '拖到此处可置顶到主区最上方'}
                        </span>
                      </>
                    ) : (
                      <>
                        <PanelLeft className="h-3.5 w-3.5 text-muted" />
                        主内容区（12 列网格）
                      </>
                    )}
                  </span>
                  <span className="font-mono text-[11px] text-muted-soft">{visibleMainIds.length} 项</span>
                </div>
              )}

              {visibleMainIds.length === 0 && editing ? (
                <div className="flex min-h-[200px] flex-1 flex-col items-center justify-center rounded-lg border border-dashed border-hairline-strong px-4 text-center text-[12px] text-muted">
                  将任意组件拖入此处，或点击右侧栏组件上的「主区」移回
                </div>
              ) : (
                <>
                  <div
                    className={`${editing ? '' : 'ui-stagger '}grid grid-cols-1 gap-4 @[520px]/main:grid-cols-12`}
                  >
                    {visibleMainIds.map((id, i) => {
                      if (editing) return renderEditableBlock(id, i, 'main')
                      const def = blocks.get(id)!
                      const span = normalizeSpan(effectiveSpans[id], def.defaultSpan)
                      return (
                        <div key={id} className={`${SPAN_CLASS[span]} min-w-0`} style={{ ['--i' as any]: Math.min(i, 8) }}>
                          {def.render(false, i)}
                        </div>
                      )
                    })}
                  </div>
                  {editing && (
                    <div
                      onDragOver={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        setDragZone('main')
                        setDragEdge('main-bottom')
                      }}
                      onDragLeave={() => setDragEdge((prev) => (prev === 'main-bottom' ? null : prev))}
                      onDrop={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        dropAtEdge('main', 'end')
                        clearDrag()
                      }}
                      className={`mt-4 flex min-h-[56px] flex-1 flex-col items-center rounded-lg border border-dashed px-4 py-4 text-center text-[12px] transition-colors duration-[var(--duration-fast)] ${
                        dragEdge === 'main-bottom'
                          ? 'border-primary bg-primary-soft/55 text-primary-ink'
                          : 'border-hairline-strong/60 text-muted-soft'
                      }`}
                    >
                      <span className="sticky top-[36vh] inline-flex items-center gap-1.5">
                        <PanelLeft className="h-3.5 w-3.5" />
                        {dragEdge === 'main-bottom' ? '松手移至主区底部' : '拖到此处移至主区底部'}
                      </span>
                    </div>
                  )}
                </>
              )}
            </div>

            {/* Right 1/4 vertical rail (hidden automatically in view mode when empty; matches full page height in edit mode) */}
            {showSide && (
              <aside
                aria-label="右侧边栏"
                onDragOver={
                  editing
                    ? (e) => {
                        e.preventDefault()
                        setDragZone('side')
                        setDragEdge('side-bottom')
                      }
                    : undefined
                }
                onDrop={
                  editing
                    ? (e) => {
                        e.preventDefault()
                        const activeDragId = dragIdRef.current || dragId
                        if (activeDragId && !draft?.side.includes(activeDragId)) dropAtEdge('side', 'end')
                        clearDrag()
                      }
                    : undefined
                }
                className={`min-w-0 ${
                  editing
                    ? `flex min-h-[160px] flex-col rounded-xl border border-dashed p-3 transition-colors duration-[var(--duration-fast)] lg:min-h-[calc(100dvh-16rem)] ${
                        dragZone === 'side' ? 'border-primary bg-primary-soft/25' : 'border-hairline-strong/80 bg-surface/35'
                      }`
                    : ''
                }`}
              >
                {editing && (
                  <div
                    onDragOver={(e) => {
                      if (!dragIdRef.current && !dragId) return
                      e.preventDefault()
                      e.stopPropagation()
                      setDragZone('side')
                      setDragEdge('side-top')
                    }}
                    onDragLeave={() => setDragEdge((prev) => (prev === 'side-top' ? null : prev))}
                    onDrop={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      dropAtEdge('side', 'start')
                      clearDrag()
                    }}
                    className={`mb-3 flex h-8 items-center justify-between rounded-lg px-2 transition-colors duration-[var(--duration-fast)] ${
                      dragId
                        ? dragEdge === 'side-top'
                          ? 'border border-dashed border-primary bg-primary-soft text-primary-ink'
                          : 'border border-dashed border-primary/30 bg-primary-soft/25 text-primary-ink/80'
                        : ''
                    }`}
                  >
                    <span className="ui-eyebrow flex items-center gap-1.5">
                      {dragId ? (
                        <>
                          <ArrowUpToLine className="h-3.5 w-3.5 text-primary" />
                          <span className="normal-case tracking-normal text-primary-ink">
                            {dragEdge === 'side-top' ? '松手置顶到右侧栏顶部' : '拖到此处置顶到右侧栏'}
                          </span>
                        </>
                      ) : (
                        <>
                          <PanelRight className="h-3.5 w-3.5 text-primary" />
                          右侧边栏（1/4 竖向）
                        </>
                      )}
                    </span>
                    <span className="font-mono text-[11px] text-muted-soft">{visibleSideIds.length} 项</span>
                  </div>
                )}

                {visibleSideIds.length === 0 && editing ? (
                  <div
                    onDragOver={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      setDragZone('side')
                      setDragEdge('side-bottom')
                    }}
                    onDrop={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      dropAtEdge('side', 'end')
                      clearDrag()
                    }}
                    className={`flex min-h-[200px] flex-1 flex-col items-center rounded-lg border border-dashed px-4 py-12 text-center text-[12px] transition-colors duration-[var(--duration-fast)] ${
                      dragZone === 'side' ? 'border-primary bg-primary-soft/50 text-primary-ink' : 'border-hairline-strong text-muted'
                    }`}
                  >
                    <div className="sticky top-[36vh] flex flex-col items-center gap-2">
                      <PanelRight className={`h-5 w-5 ${dragZone === 'side' ? 'text-primary' : 'text-muted-soft'}`} />
                      <span className="font-medium">{dragZone === 'side' ? '松手放入右侧边栏' : '拖入任意组件在此竖向展示'}</span>
                      <span className="text-[11px] text-muted-soft">留空时左侧主区自动占满整屏</span>
                    </div>
                  </div>
                ) : (
                  <>
                    <div className={`${editing ? '' : 'ui-stagger '}flex flex-col gap-4`}>
                      {visibleSideIds.map((id, i) => {
                        if (editing) return renderEditableBlock(id, i, 'side')
                        const def = blocks.get(id)!
                        return (
                          <div key={id} className="min-w-0" style={{ ['--i' as any]: Math.min(visibleMainIds.length + i, 8) }}>
                            {def.render(false, visibleMainIds.length + i)}
                          </div>
                        )
                      })}
                    </div>
                    {editing && (
                      <div
                        onDragOver={(e) => {
                          e.preventDefault()
                          e.stopPropagation()
                          setDragZone('side')
                          setDragEdge('side-bottom')
                        }}
                        onDragLeave={() => setDragEdge((prev) => (prev === 'side-bottom' ? null : prev))}
                        onDrop={(e) => {
                          e.preventDefault()
                          e.stopPropagation()
                          dropAtEdge('side', 'end')
                          clearDrag()
                        }}
                        className={`mt-4 flex min-h-[120px] flex-1 flex-col items-center rounded-lg border border-dashed px-4 py-10 text-center text-[12px] transition-colors duration-[var(--duration-fast)] ${
                          dragEdge === 'side-bottom'
                            ? 'border-primary bg-primary-soft/55 text-primary-ink'
                            : 'border-hairline-strong/70 text-muted'
                        }`}
                      >
                        <div className="sticky top-[36vh] flex flex-col items-center gap-1.5">
                          <PanelRight className={`h-4 w-4 ${dragEdge === 'side-bottom' ? 'text-primary' : 'text-muted-soft'}`} />
                          <span className="font-medium">
                            {dragEdge === 'side-bottom' ? '松手添加到右侧边栏底部' : '拖到此处放入右侧边栏'}
                          </span>
                          <span className="text-[11px] text-muted-soft">右侧可拖放区域与页面等高，随时可拖入</span>
                        </div>
                      </div>
                    )}
                  </>
                )}
              </aside>
            )}
          </div>

          {editing && hiddenIds.length > 0 && (
            <div className="ui-enter rounded-xl border border-hairline bg-surface p-4">
              <div className="ui-eyebrow mb-2.5">已隐藏组件（点击恢复显示）</div>
              <div className="flex flex-wrap gap-2">
                {hiddenIds.map((id) => {
                  const def = blocks.get(id)!
                  const Icon = def.icon
                  return (
                    <button key={id} type="button" onClick={() => setHidden(id, false)} className="ui-btn h-7 text-[12px]">
                      <Eye className="h-3.5 w-3.5 text-primary" />
                      {Icon && <Icon className="h-3.5 w-3.5 text-muted" />}
                      {def.title}
                    </button>
                  )
                })}
              </div>
            </div>
          )}

          {!editing && hiddenIds.length > 0 && (
            <button type="button" onClick={startEdit} className="text-[12px] text-muted hover:text-ink">
              {hiddenIds.length} 个组件已隐藏，点击管理布局
            </button>
          )}
        </div>
      )}
    </>
  )

  if (!host) {
    return active ? <ShellLayout nav={<HomePanel />}>{content}</ShellLayout> : null
  }

  return (
    <>
      {active && (
        <ShellLayout nav={<HomePanel />}>
          <HomeHostMount host={host} />
        </ShellLayout>
      )}
      {createPortal(content, host)}
    </>
  )
}
