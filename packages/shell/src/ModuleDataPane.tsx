import { useCallback, useEffect, useMemo, useState } from 'react'
import { Database, RefreshCw } from 'lucide-react'
import { Notice } from '@workbench/ui'

/** Per-collection usage of the kernel module_data store (GET /api/collections/v1/stats). */
export interface ModuleCollectionStat {
  module_id: string
  collection: string
  record_count: number
  synced_bytes: number
  local_bytes: number
  updated_at: string
}

interface StatsResponse {
  collections: ModuleCollectionStat[]
  synced_quota_bytes: number
  local_quota_bytes: number
}

function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`
  return `${(n / 1024 / 1024).toFixed(1)} MiB`
}

function Meter({ used, quota }: { used: number; quota: number }) {
  const pct = quota > 0 ? Math.min(100, (used / quota) * 100) : 0
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-hairline-soft">
      <div className={`h-full rounded-full ${pct > 85 ? 'bg-tone-error' : 'bg-accent'}`} style={{ width: `${pct}%` }} />
    </div>
  )
}

/**
 * Read-only view of how much structured data each module keeps in the kernel module_data store,
 * against the per-module synced / local quotas.
 */
export function ModuleDataPane({ moduleTitle }: { moduleTitle?: (id: string) => string | undefined }) {
  const [data, setData] = useState<StatsResponse | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => {
    setError('')
    fetch('/api/collections/v1/stats', { credentials: 'same-origin' })
      .then(async (r) => {
        if (!r.ok) throw new Error((await r.text()) || `HTTP ${r.status}`)
        return r.json() as Promise<StatsResponse>
      })
      .then(setData, (e) => setError(e.message))
  }, [])
  useEffect(load, [load])

  const byModule = useMemo(() => {
    const m = new Map<string, { synced: number; local: number; rows: ModuleCollectionStat[] }>()
    for (const c of data?.collections || []) {
      const e = m.get(c.module_id) || { synced: 0, local: 0, rows: [] }
      e.synced += c.synced_bytes
      e.local += c.local_bytes
      e.rows.push(c)
      m.set(c.module_id, e)
    }
    return [...m.entries()].sort((a, b) => a[0].localeCompare(b[0]))
  }, [data])

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div className="text-[13px] text-muted">模块通过 SDK 保存的结构化数据；随同步上传的部分计入同步配额。</div>
        <button type="button" className="ui-btn ui-btn-ghost" onClick={load}>
          <RefreshCw className="h-3.5 w-3.5" />
          刷新
        </button>
      </div>
      {error && <Notice tone="error">读取失败：{error}</Notice>}
      {!data && !error ? (
        <div className="ui-skeleton h-16 rounded-lg" />
      ) : byModule.length === 0 ? (
        <div className="text-[12px] text-muted">还没有模块保存结构化数据。</div>
      ) : (
        <ul className="space-y-3">
          {byModule.map(([id, m]) => (
            <li key={id} className="rounded-lg border border-hairline-soft p-3">
              <div className="mb-2 flex items-center gap-2 text-[13px] font-medium text-ink">
                <Database className="h-3.5 w-3.5 text-muted" />
                {moduleTitle?.(id) || id}
                <span className="font-mono text-[11px] text-muted">{id}</span>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <div>
                  <div className="mb-1 text-[12px] text-muted">
                    同步 {fmtBytes(m.synced)} / {fmtBytes(data!.synced_quota_bytes)}
                  </div>
                  <Meter used={m.synced} quota={data!.synced_quota_bytes} />
                </div>
                <div>
                  <div className="mb-1 text-[12px] text-muted">
                    仅本机 {fmtBytes(m.local)} / {fmtBytes(data!.local_quota_bytes)}
                  </div>
                  <Meter used={m.local} quota={data!.local_quota_bytes} />
                </div>
              </div>
              <table className="mt-2 w-full text-[12px]">
                <tbody>
                  {m.rows.map((r) => (
                    <tr key={r.collection} className="text-muted">
                      <td className="py-0.5 font-mono text-ink">{r.collection}</td>
                      <td className="py-0.5 text-right">{r.record_count} 条</td>
                      <td className="py-0.5 text-right">{fmtBytes(r.synced_bytes + r.local_bytes)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
