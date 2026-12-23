import { useCallback, useEffect, useState } from 'react'
import { Loader2, Play, RotateCw, Square } from 'lucide-react'
import { shellApi as api } from '../services/host'
import type { ConfirmState } from '../services/hostUI'
import type { ConnectorState, RuntimeState, ServiceRuntime } from '../services/live'

/*
 * Two independent dimensions of an external tool:
 *   接入状态 — whether the panel shows / controls it (enabled + health check);
 *   运行状态 — whether the tool's own service is running (probed locally, independent of 接入).
 * Detaching never stops the tool; stopping is an explicit, opt-in action.
 */

export const RUNTIME_LABEL: Record<RuntimeState, string> = {
  running: '运行中',
  stopped: '已停止',
  failed: '运行异常',
  not_installed: '未安装',
  unknown: '运行状态未知',
}

const RUNTIME_TONE: Record<RuntimeState, string> = {
  running: 'text-tone-ok',
  stopped: 'text-muted',
  failed: 'text-tone-error',
  not_installed: 'text-muted',
  unknown: 'text-muted',
}

const RUNTIME_DOT: Record<RuntimeState, string> = {
  running: 'bg-tone-ok',
  stopped: 'bg-tone-muted',
  failed: 'bg-tone-error',
  not_installed: 'bg-tone-muted',
  unknown: 'bg-tone-muted',
}

function attachLabel(s: Pick<ConnectorState, 'enabled' | 'health'>): { label: string; cls: string } {
  if (!s.enabled) return { label: '未接入', cls: 'text-muted' }
  switch (s.health.state) {
    case 'ok':
      return { label: '已接入', cls: 'text-tone-ok' }
    case 'error':
      return { label: '接入失败', cls: 'text-tone-error' }
    default:
      return { label: '检测中', cls: 'text-tone-warn' }
  }
}

/** "已接入 · 运行中" / "未接入 · 仍在运行" — the two dimensions side by side. */
export function AttachRuntimeLabel({ state, compact }: { state: ConnectorState; compact?: boolean }) {
  const a = attachLabel(state)
  const r = state.runtime.state
  // A detached tool that keeps running is the case users most need to notice.
  const runtimeText = !state.enabled && r === 'running' ? '仍在运行' : RUNTIME_LABEL[r]
  const showRuntime = r !== 'unknown' || !compact
  return (
    <span className={`inline-flex items-center gap-1.5 whitespace-nowrap ${compact ? 'text-[11px]' : 'text-[12px]'}`}>
      <span className={`font-medium ${a.cls}`}>{a.label}</span>
      {showRuntime && (
        <>
          <span className="text-muted-soft">·</span>
          <span className={`inline-flex items-center gap-1 ${RUNTIME_TONE[r]}`}>
            <span className={`h-1.5 w-1.5 rounded-full ${RUNTIME_DOT[r]}`} />
            {runtimeText}
          </span>
        </>
      )}
    </span>
  )
}

export interface RuntimeInfo {
  runtime: ConnectorState['runtime']
  stop_risk: string
}

export function fetchRuntime(id: string): Promise<RuntimeInfo> {
  return api<RuntimeInfo>(`/api/connectors/${id}/runtime`)
}

const ACTION_LABEL = { start: '启动', stop: '停止', restart: '重启' } as const
export type ServiceAction = keyof typeof ACTION_LABEL

export async function controlService(id: string, ref: string, action: ServiceAction): Promise<void> {
  await api(`/api/connectors/${id}/service`, { method: 'POST', body: JSON.stringify({ ref, action }) })
}

/**
 * Runs the checked service actions after an attach change, reporting each result. Failures do not
 * undo the attach change (the two dimensions are independent).
 */
export async function runServiceActions(
  id: string,
  actions: { ref: string; action: ServiceAction }[],
  notify: (msg: string, isError?: boolean) => void,
) {
  for (const a of actions) {
    try {
      await controlService(id, a.ref, a.action)
      notify(`已${ACTION_LABEL[a.action]} ${a.ref}`)
    } catch (e: any) {
      notify(`${ACTION_LABEL[a.action]} ${a.ref} 失败：${e.message}`, true)
    }
  }
}

/**
 * Builds the confirmation for detaching (enabled → disabled) or attaching (disabled → enabled) a
 * tool. Returns null when attaching needs no question (nothing declared is stopped).
 */
export function attachChangeConfirm(opts: {
  title: string
  enabling: boolean
  info: RuntimeInfo | null
  onConfirm: (actions: { ref: string; action: ServiceAction }[]) => Promise<void>
}): ConfirmState | null {
  const { title, enabling, info, onConfirm } = opts
  const services = info?.runtime.services || []
  const current = services.length
    ? services.map((s) => `${s.ref}：${RUNTIME_LABEL[s.state]}`)
    : info
      ? ['未声明可管理的服务']
      : ['运行状态获取失败']

  if (enabling) {
    const stopped = services.filter((s) => s.state === 'stopped' || s.state === 'failed')
    if (stopped.length === 0) return null
    return {
      title: `接入 ${title}`,
      description: `${title} 的服务当前没有运行，接入后连接检测会失败。`,
      impactTitle: '当前',
      impactItems: current,
      danger: false,
      options: stopped.map((s) => ({ id: s.ref, label: `同时启动 ${s.ref}`, defaultChecked: true })),
      confirmLabel: '接入',
      onConfirm: (checked) => onConfirm(stopped.filter((s) => checked[s.ref]).map((s) => ({ ref: s.ref, action: 'start' }))),
    }
  }

  const running = services.filter((s) => s.state === 'running')
  return {
    title: `停用 ${title} 接入？`,
    description: `面板将不再显示和控制 ${title}，${title} 本身会继续运行。`,
    impactTitle: '当前',
    impactItems: current,
    options: running.map((s) => ({
      id: s.ref,
      label: `同时停止 ${s.ref}`,
      hint: info?.stop_risk ? `注意：${info.stop_risk}` : undefined,
      danger: true,
      defaultChecked: false,
    })),
    confirmLabel: '停用',
    danger: true,
    onConfirm: (checked) => onConfirm(running.filter((s) => checked[s.ref]).map((s) => ({ ref: s.ref, action: 'stop' }))),
  }
}

/** Declared services of a tool with their runtime state and start / stop / restart buttons. */
export function ServicesPanel({
  id,
  title,
  runtime,
  confirm,
  notify,
  onChanged,
}: {
  id: string
  title: string
  runtime?: ConnectorState['runtime']
  confirm: (s: ConfirmState) => void
  notify: (msg: string, isError?: boolean) => void
  onChanged: () => void
}) {
  const [busy, setBusy] = useState('')
  const services: ServiceRuntime[] = runtime?.services || []
  if (services.length === 0) return null

  const run = async (s: ServiceRuntime, action: ServiceAction) => {
    setBusy(s.ref + action)
    try {
      await controlService(id, s.ref, action)
      notify(`已${ACTION_LABEL[action]} ${s.ref}`)
    } catch (e: any) {
      notify(`${ACTION_LABEL[action]} ${s.ref} 失败：${e.message}`, true)
    } finally {
      setBusy('')
      onChanged()
    }
  }
  const stop = async (s: ServiceRuntime, action: 'stop' | 'restart') => {
    const info = await fetchRuntime(id).catch(() => null)
    confirm({
      title: `${ACTION_LABEL[action]} ${s.ref}？`,
      description:
        action === 'stop'
          ? `${title} 将停止运行，直到再次启动。接入设置不受影响。`
          : `${title} 会短暂中断后重新启动。`,
      impactTitle: '注意',
      impactItems: info?.stop_risk ? [info.stop_risk] : undefined,
      confirmLabel: ACTION_LABEL[action],
      danger: action === 'stop',
      onConfirm: () => run(s, action),
    })
  }

  const btn = 'inline-flex h-7 items-center gap-1 rounded-md border border-hairline px-2 text-[12px] text-body hover:bg-surface-strong disabled:opacity-50'
  return (
    <div className="rounded-lg border border-hairline">
      <div className="border-b border-hairline px-3 py-2 text-[12px] font-medium text-muted">运行状态（与接入无关）</div>
      {services.map((s) => (
        <div key={s.ref} className="flex items-center justify-between gap-3 px-3 py-2.5">
          <div className="min-w-0">
            <div className="flex items-center gap-2 text-[13px] text-ink">
              <span className={`h-2 w-2 rounded-full ${RUNTIME_DOT[s.state]}`} />
              <span className="font-mono">{s.ref}</span>
              <span className={`text-[12px] ${RUNTIME_TONE[s.state]}`}>{RUNTIME_LABEL[s.state]}</span>
            </div>
            <div className="mt-0.5 text-[11px] text-muted">
              {s.kind}
              {s.scope ? ` · ${s.scope}` : ''}
              {s.managed ? ' · 已纳管到本机服务' : ''}
              {s.message ? ` · ${s.message}` : ''}
            </div>
          </div>
          {s.state !== 'not_installed' && (
            <div className="flex shrink-0 items-center gap-1.5">
              {s.state === 'running' ? (
                <>
                  <button type="button" className={btn} disabled={!!busy} onClick={() => stop(s, 'restart')}>
                    {busy === s.ref + 'restart' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />} 重启
                  </button>
                  <button type="button" className={`${btn} hover:text-tone-error`} disabled={!!busy} onClick={() => stop(s, 'stop')}>
                    {busy === s.ref + 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />} 停止
                  </button>
                </>
              ) : (
                <button type="button" className={btn} disabled={!!busy} onClick={() => run(s, 'start')}>
                  {busy === s.ref + 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />} 启动
                </button>
              )}
            </div>
          )}
        </div>
      ))}
    </div>
  )
}

/** Loads /api/connectors/states and keeps it fresh while mounted (the dialog lists detached tools too). */
export function useConnectorStates(refreshKey: unknown): [ConnectorState[] | null, () => void] {
  const [states, setStates] = useState<ConnectorState[] | null>(null)
  const load = useCallback(() => {
    api<{ states: ConnectorState[] }>('/api/connectors/states')
      .then((r) => setStates(r.states || []))
      .catch(() => {})
  }, [])
  useEffect(() => {
    load()
  }, [load, refreshKey])
  return [states, load]
}
