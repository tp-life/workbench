import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCircle2, Download, Loader2, XCircle } from 'lucide-react'
import { api } from './host'
import { startPolling } from './polling'
import { useShell } from './host'
import { Switch } from '@workbench/ui'
import { refreshConnectors } from './store'
import type { DynamicConnectorInfo } from './types'

/*
 * One-click install of an external connector's program: only the declarative
 * methods of its install hints, only after the exact steps were shown, only on this device.
 * The backend runs it in the background (logs are polled) and binds the result as a service;
 * it never trusts the connector by itself.
 */

export interface InstallOption {
  index: number
  kind: 'docker' | 'brew' | 'github_release'
  title: string
  supported: boolean
  reason?: string
  steps: string[]
}

export interface InstallJob {
  kind: string
  running: boolean
  done: boolean
  error?: string
  message?: string
  logs: string[]
}

interface InstallInfo {
  methods: InstallOption[]
  allowed: boolean
  job?: InstallJob
}

/** Install options and the running job of connector c. */
export function useConnectorInstall(c: DynamicConnectorInfo) {
  const { notify } = useShell()
  const [info, setInfo] = useState<InstallInfo | null>(null)
  const [job, setJob] = useState<InstallJob | null>(null)
  const watching = useRef(false)
  const base = `/api/connectors/dynamic/${encodeURIComponent(c.id)}/install`

  const load = useCallback(async () => {
    try {
      const r = await api<InstallInfo>(base)
      setInfo(r)
      setJob(r.job || null)
      return r
    } catch {
      return null
    }
  }, [base])

  useEffect(() => {
    void load().then((r) => {
      if (r?.job?.running) watching.current = true
    })
  }, [load])

  useEffect(() => {
    if (!job?.running) return
    return startPolling(load, 1000, { immediate: false })
  }, [job?.running, load])

  useEffect(() => {
    if (!job?.done || !watching.current) return
    watching.current = false
    if (job.error) notify(`${c.name} 安装失败：${job.error}`, true)
    else notify(`${c.name}：${job.message || '已安装'}`)
    void refreshConnectors()
  }, [job?.done, job?.error, job?.message, c.name, notify])

  const start = async (body: { index: number; tag?: string; autostart?: boolean; start?: boolean }) => {
    try {
      watching.current = true
      setJob(await api<InstallJob>(base, { method: 'POST', body: JSON.stringify(body) }))
    } catch (e: any) {
      watching.current = false
      notify(e.message, true)
    }
  }
  return { info, job, start }
}

/** The confirmation of one method: the exact steps, options, and the start button. */
export function InstallConfirm({ option, busy, onStart, onCancel }: { option: InstallOption; busy: boolean; onStart: (o: { tag?: string; autostart?: boolean; start: boolean }) => void; onCancel: () => void }) {
  const [tag, setTag] = useState('')
  const [autostart, setAutostart] = useState(true)
  const [start, setStart] = useState(true)
  const release = option.kind === 'github_release'
  return (
    <div className="space-y-2.5 rounded-lg border border-hairline bg-surface p-3">
      <div className="text-[12px] font-medium text-body">将在这台设备上执行：</div>
      <ol className="list-decimal space-y-1 pl-5 text-[12px] text-muted">
        {option.steps.map((s, i) => (
          <li key={i} className="font-mono [overflow-wrap:anywhere] text-[11.5px] leading-relaxed">
            {s}
          </li>
        ))}
      </ol>
      {release && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <label className="block">
            <span className="ui-label">版本</span>
            <input className="ui-input" value={tag} onChange={(e) => setTag(e.target.value.trim())} placeholder="留空 = 最新 Release" />
          </label>
          <label className="flex items-end gap-2 pb-1.5 text-[12px] text-body">
            <Switch checked={autostart} onChange={setAutostart} label="开机自动启动" />
            开机自动启动
          </label>
        </div>
      )}
      <label className="flex items-center gap-2 text-[12px] text-body">
        <input type="checkbox" checked={start} onChange={(e) => setStart(e.target.checked)} />
        安装后立即启动
      </label>
      <div className="text-[11.5px] text-muted-soft">安装完成后会绑定为这台设备的服务；地址和身份仍需你在本机启用时确认。</div>
      <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
        <button type="button" className="ui-btn" onClick={onCancel} disabled={busy}>
          取消
        </button>
        <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => onStart({ tag: release && tag ? tag : undefined, autostart: release ? autostart : undefined, start })}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
          开始安装
        </button>
      </div>
    </div>
  )
}

/** Log of the current / last install run. */
export function InstallJobLog({ job }: { job: InstallJob }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    ref.current?.scrollTo({ top: ref.current.scrollHeight })
  }, [job.logs.length])
  return (
    <div ref={ref} className="ui-code max-h-56 overflow-y-auto rounded-md border border-hairline-soft p-2.5 font-mono text-[11.5px] leading-relaxed">
      {job.logs.map((l, i) => (
        <div key={i} className={`break-all ${l.startsWith('[失败]') ? 'text-tone-error' : l.startsWith('[完成]') ? 'text-tone-ok' : l.startsWith('$') ? 'text-ink' : 'text-body'}`}>
          {l}
        </div>
      ))}
      {job.running && <Loader2 className="mt-1 h-3 w-3 animate-spin text-muted" />}
      {job.done && (
        <div className={`mt-1 flex items-center gap-1 ${job.error ? 'text-tone-error' : 'text-tone-ok'}`}>
          {job.error ? <XCircle className="h-3.5 w-3.5 shrink-0" /> : <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />}
          {job.error || job.message || '完成'}
        </div>
      )}
    </div>
  )
}
