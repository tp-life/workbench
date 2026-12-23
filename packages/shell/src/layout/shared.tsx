import { AlertTriangle, Ban, CheckCircle2, ChevronRight, CircleAlert, Info, Loader2, XCircle } from 'lucide-react'
import { homeSwitcherMeta, mergedSwitcherMeta, useSwitcherModules } from './AppShell'
import type { ActivityItem, LiveTask } from '../services/live'
import { fmtAgo } from '@workbench/ui'

/** Display name of a module ID (falls back to the ID). */
export function useShellModuleLabel(): (id: string) => string {
  const metas = useSwitcherModules()
  return (id: string) => (id === 'home' ? homeSwitcherMeta().label : metas.find((m) => m.id === id)?.label || mergedSwitcherMeta(id)?.label || id)
}

const TASK_KIND: Record<string, string> = { deploy: '部署', init: '初始化', build: '构建', install: '安装' }

export function TaskStatusIcon({ status }: { status: LiveTask['status'] }) {
  switch (status) {
    case 'running':
      return <Loader2 className="h-4 w-4 shrink-0 animate-spin text-tone-info" />
    case 'success':
      return <CheckCircle2 className="h-4 w-4 shrink-0 text-tone-ok" />
    case 'cancelled':
      return <Ban className="h-4 w-4 shrink-0 text-tone-warn" />
    default:
      return <XCircle className="h-4 w-4 shrink-0 text-tone-error" />
  }
}

export function TaskRow({ t, label, onOpen }: { t: LiveTask; label: (id: string) => string; onOpen: () => void }) {
  const detail = t.status === 'running' ? t.stage || t.message : t.message
  return (
    <button type="button" onClick={onOpen} className="ui-row-hover flex w-full items-start gap-3 rounded-lg px-3 py-2.5 text-left">
      <span className="mt-0.5">
        <TaskStatusIcon status={t.status} />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[13px] font-medium text-ink">{t.title}</span>
        <span className="block truncate text-[12px] text-muted">
          {label(t.module)} · {TASK_KIND[t.kind] || t.kind}
          {detail ? ` · ${detail}` : ''}
        </span>
      </span>
      <span className="shrink-0 text-[11px] text-muted-soft">{fmtAgo(t.finished_at || t.started_at)}</span>
    </button>
  )
}

export function SeverityIcon({ severity }: { severity: ActivityItem['severity'] }) {
  switch (severity) {
    case 'ok':
      return <CheckCircle2 className="h-4 w-4 shrink-0 text-tone-ok" />
    case 'warn':
      return <AlertTriangle className="h-4 w-4 shrink-0 text-tone-warn" />
    case 'error':
      return <CircleAlert className="h-4 w-4 shrink-0 text-tone-error" />
    default:
      return <Info className="h-4 w-4 shrink-0 text-tone-info" />
  }
}

export function ActivityRow({
  a,
  label,
  clickable = true,
  onOpen,
}: {
  a: ActivityItem
  label: (id: string) => string
  clickable?: boolean
  onOpen: () => void
}) {
  return (
    <button type="button" onClick={onOpen} className="ui-row-hover group flex w-full items-start gap-3 rounded-lg px-3 py-2.5 text-left">
      <span className="mt-0.5">
        <SeverityIcon severity={a.severity} />
      </span>
      <span className="min-w-0 flex-1">
        <span className={`block text-[13px] text-ink ${clickable ? 'group-hover:text-primary' : ''} ${a.read ? '' : 'font-semibold'}`}>{a.title}</span>
        {a.detail && <span className="mt-0.5 line-clamp-2 block break-all text-[12px] text-muted">{a.detail}</span>}
        <span className="mt-0.5 block text-[11px] text-muted-soft">
          {label(a.module)} · {fmtAgo(a.at)}
        </span>
      </span>
      <span className="mt-1 flex shrink-0 items-center gap-1.5">
        {!a.read && <span className="h-2 w-2 rounded-full bg-tone-info" title="未读" />}
        {clickable && <ChevronRight className="h-3.5 w-3.5 text-muted-soft opacity-0 transition-opacity group-hover:opacity-100" />}
      </span>
    </button>
  )
}
