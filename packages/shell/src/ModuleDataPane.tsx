import { useCallback, useEffect, useMemo, useState } from 'react'
import { Database, GitMerge, KeyRound, Loader2, Plus, RefreshCw, Search, Sparkles, Trash2 } from 'lucide-react'
import { MeterBar, Pill } from '@workbench/ui'
import { shellApi as api } from './services/host'
import { useLiveEvent } from './services/live'

/*
 * The settings center's module data explorer (Tier 2 module_data: GET /api/module-data/v1/*):
 * per-module usage against the synced / local quotas, a record browser with field HLCs, and demo
 * actions for checking field-level merge.
 */

/** Per-collection usage of the module_data store. */
export interface ModuleCollectionStat {
  module_id: string
  collection: string
  record_count: number
  synced_bytes: number
  local_bytes: number
  updated_at: string
}

interface ModuleSummary {
  module_id: string
  total_records: number
  synced_bytes: number
  synced_quota_bytes: number
  local_bytes: number
  local_quota_bytes: number
  collections: ModuleCollectionStat[]
}

interface StatsResponse {
  summaries: ModuleSummary[]
  synced_quota_bytes: number
  local_quota_bytes: number
  doc_max_bytes: number
}

interface ModuleRecordItem {
  module_id: string
  collection: string
  id: string
  data: Record<string, unknown>
  secrets_set?: string[]
  idx_str_1?: string
  idx_str_2?: string
  idx_num_1?: number
  search_text?: string
  local_only?: boolean
  field_hlcs?: Record<string, string>
  created_at: string
  updated_at: string
}

function fmtBytes(n: number): string {
  if (!n || n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(2)} MB`
}

export function ModuleDataExplorer({
  open = true,
  onNotify = () => {},
  moduleTitle,
}: {
  open?: boolean
  onNotify?: (msg: string, isError?: boolean) => void
  /** Display name of a module ID (shown next to the ID). */
  moduleTitle?: (id: string) => string | undefined
}) {
  const [stats, setStats] = useState<StatsResponse | null>(null)
  const [records, setRecords] = useState<ModuleRecordItem[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)
  const [busyAction, setBusyAction] = useState<string | null>(null)

  const [selectedMod, setSelectedMod] = useState('')
  const [selectedCol, setSelectedCol] = useState('')
  const [queryText, setQueryText] = useState('')
  const [orderBy, setOrderBy] = useState('updated_desc')

  const loadAll = useCallback(async () => {
    setLoading(true)
    try {
      const qs = new URLSearchParams()
      if (selectedMod) qs.set('module_id', selectedMod)
      if (selectedCol) qs.set('collection', selectedCol)
      if (queryText.trim()) qs.set('q', queryText.trim())
      if (orderBy) qs.set('order_by', orderBy)
      qs.set('limit', '50')

      const [st, recResp] = await Promise.all([
        api<StatsResponse>('/api/module-data/v1/stats'),
        api<{ items: ModuleRecordItem[]; total: number }>(`/api/module-data/v1/records?${qs.toString()}`),
      ])
      setStats(st)
      setRecords(recResp.items || [])
      setTotal(recResp.total || 0)
    } catch (e: any) {
      onNotify(e.message || '读取结构化数据底座失败', true)
    } finally {
      setLoading(false)
    }
  }, [selectedMod, selectedCol, queryText, orderBy, onNotify])

  useEffect(() => {
    if (!open) return
    void loadAll()
  }, [open, loadAll])

  useLiveEvent((m: any) => {
    if (!open) return
    if (m.type === 'module_data.changed' || m.type === 'reset') {
      void loadAll()
    }
  })

  const collectionsForSelectedMod = useMemo(() => {
    if (!stats) return []
    if (!selectedMod) return stats.summaries.flatMap((s) => s.collections)
    return stats.summaries.find((s) => s.module_id === selectedMod)?.collections || []
  }, [stats, selectedMod])

  const seedDemoRecord = async () => {
    setBusyAction('seed')
    try {
      await api('/api/module-data/v1/records/workbench-demo/habits/daily-focus', {
        method: 'PUT',
        body: JSON.stringify({
          data: {
            title: '深度专注番茄钟',
            streak: 5,
            target_minutes: 90,
            note: '保持单次专注心流，开启白噪音闪避',
          },
          idx_str_1: 'active',
          idx_num_1: 5,
          search_text: '深度专注 番茄钟 心流 HLC',
        }),
      })
      onNotify('已写入 Tier 2 示例记录 workbench-demo / habits / daily-focus')
      await loadAll()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusyAction(null)
    }
  }

  const patchDemoRecordField = async () => {
    setBusyAction('patch')
    try {
      const cur = records.find((r) => r.module_id === 'workbench-demo' && r.collection === 'habits' && r.id === 'daily-focus')
      const nextStreak = Number((cur?.data as any)?.streak || 5) + 1
      await api('/api/module-data/v1/records/workbench-demo/habits/daily-focus', {
        method: 'PATCH',
        body: JSON.stringify({
          patch: {
            streak: nextStreak,
            last_checkin: new Date().toISOString(),
          },
          idx_num_1: nextStreak,
        }),
      })
      onNotify(`已按顶层字段级 HLC 增量更新 streak = ${nextStreak}（未改动字段保持原 HLC 基线）`)
      await loadAll()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusyAction(null)
    }
  }

  const removeRecord = async (r: ModuleRecordItem) => {
    const key = `${r.module_id}/${r.collection}/${r.id}`
    setBusyAction(key)
    try {
      await api(
        `/api/module-data/v1/records/${encodeURIComponent(r.module_id)}/${encodeURIComponent(r.collection)}/${encodeURIComponent(r.id)}`,
        { method: 'DELETE' },
      )
      onNotify(`已删除记录 ${key}`)
      await loadAll()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusyAction(null)
    }
  }

  const summaries = stats?.summaries || []

  return (
    <div className="space-y-4 text-[13px]">
      {/* Architecture overview & interactive self-test */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 font-medium text-ink">
            <Database className="h-4 w-4 text-primary" />
            <span>Tier 2 结构化同步集合（module_records + FTS5 + 加密 Blob）</span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={seedDemoRecord}
              disabled={!!busyAction}
              className="ui-btn h-7 px-2.5 text-[12px]"
            >
              {busyAction === 'seed' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
              写入示例同步记录
            </button>
            <button
              type="button"
              onClick={patchDemoRecordField}
              disabled={!!busyAction}
              className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
            >
              {busyAction === 'patch' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <GitMerge className="h-3.5 w-3.5" />}
              模拟字段级 HLC 增量 Patch
            </button>
            <button
              type="button"
              onClick={() => void loadAll()}
              disabled={loading}
              className="ui-btn h-7 px-2 text-[12px]"
              title="刷新统计"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
          </div>
        </div>
        <div className="mt-1.5 text-[12px] leading-relaxed text-muted">
          为轻量模块与获得 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">collections</code> 权限的插件提供零建表的多端加密同步集合：
          单条记录上限 {fmtBytes(stats?.doc_max_bytes || 1048576)}，单模块同步配额 {fmtBytes(stats?.synced_quota_bytes || 52428800)}（仅本机集合 {fmtBytes(stats?.local_quota_bytes || 268435456)}）。
          两台离线设备并发修改同一文档的不同顶层字段时，通过 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">field_hlcs</code> 自动无损合并。
        </div>
      </div>

      {/* Per-module quota summaries */}
      {summaries.length > 0 && (
        <div className="grid gap-3 sm:grid-cols-2">
          {summaries.map((s) => {
            const pct = s.synced_quota_bytes > 0 ? Math.min(100, (s.synced_bytes / s.synced_quota_bytes) * 100) : 0
            const active = selectedMod === s.module_id
            return (
              <button
                key={s.module_id}
                type="button"
                onClick={() => {
                  setSelectedMod(active ? '' : s.module_id)
                  setSelectedCol('')
                }}
                className={`rounded-xl border p-3.5 text-left transition ${
                  active ? 'border-primary bg-primary-soft/30' : 'border-hairline bg-canvas hover:border-hairline-strong'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="font-mono text-[12.5px] font-semibold text-ink">
                    {s.module_id}
                    {moduleTitle?.(s.module_id) && <span className="ml-1.5 font-sans font-normal text-muted">{moduleTitle(s.module_id)}</span>}
                  </span>
                  <Pill tone={pct >= 80 ? 'warn' : 'info'}>{s.total_records} 条记录</Pill>
                </div>
                <div className="mt-2">
                  <div className="mb-1 flex items-center justify-between text-[11.5px] text-muted">
                    <span>同步集合占用：{fmtBytes(s.synced_bytes)} / {fmtBytes(s.synced_quota_bytes)}</span>
                    {s.local_bytes > 0 && <span>仅本机：{fmtBytes(s.local_bytes)}</span>}
                  </div>
                  <MeterBar value={pct} />
                </div>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {s.collections.map((c) => (
                    <span key={c.collection} className="rounded-md bg-surface-strong px-2 py-0.5 font-mono text-[11px] text-body">
                      {c.collection} ({c.record_count})
                    </span>
                  ))}
                </div>
              </button>
            )
          })}
        </div>
      )}

      {/* Filter bar */}
      <div className="flex flex-wrap items-center gap-2 rounded-xl border border-hairline bg-canvas p-3">
        <select
          className="ui-select max-w-[180px]"
          value={selectedMod}
          onChange={(e) => {
            setSelectedMod(e.target.value)
            setSelectedCol('')
          }}
        >
          <option value="">全部模块 ({summaries.length})</option>
          {summaries.map((s) => (
            <option key={s.module_id} value={s.module_id}>
              {s.module_id}
            </option>
          ))}
        </select>
        <select
          className="ui-select max-w-[180px]"
          value={selectedCol}
          onChange={(e) => {
            const val = e.target.value
            if (!selectedMod && val.includes(':')) {
              const idx = val.indexOf(':')
              setSelectedMod(val.slice(0, idx))
              setSelectedCol(val.slice(idx + 1))
            } else {
              setSelectedCol(val)
            }
          }}
        >
          <option value="">全部集合</option>
          {collectionsForSelectedMod.map((c) => (
            <option key={`${c.module_id}:${c.collection}`} value={selectedMod ? c.collection : `${c.module_id}:${c.collection}`}>
              {selectedMod ? c.collection : `${c.module_id} / ${c.collection}`}
            </option>
          ))}
        </select>
        <div className="relative min-w-[180px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
          <input
            value={queryText}
            onChange={(e) => setQueryText(e.target.value)}
            placeholder="搜索记录 ID、全文关键词或 JSON 字段…"
            className="ui-input pl-8"
          />
        </div>
        <select className="ui-select max-w-[150px]" value={orderBy} onChange={(e) => setOrderBy(e.target.value)}>
          <option value="updated_desc">最近更新</option>
          <option value="num1_desc">数值索引降序</option>
          <option value="id_asc">ID 字典序</option>
        </select>
      </div>

      {/* Record list */}
      <div className="overflow-hidden rounded-xl border border-hairline bg-canvas">
        <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] text-muted">
          <span>结构化文档浏览（共 {total} 条）</span>
          <span className="flex items-center gap-1">
            <Sparkles className="h-3.5 w-3.5 text-primary" />
            机密字段始终在服务端掩码保护
          </span>
        </div>
        {loading && records.length === 0 ? (
          <div className="flex h-32 items-center justify-center text-muted">
            <Loader2 className="h-4 w-4 animate-spin" />
          </div>
        ) : records.length === 0 ? (
          <div className="px-4 py-10 text-center text-[12.5px] text-muted">
            暂无结构化集合数据。可点击上方「写入示例同步记录」，或在插件中使用 <code className="font-mono">ctx.db.collection(name)</code> 写入。
          </div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {records.map((r) => {
              const rowKey = `${r.module_id}/${r.collection}/${r.id}`
              const hlcEntries = Object.entries(r.field_hlcs || {})
              return (
                <div key={rowKey} className="space-y-2 px-4 py-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="rounded bg-primary-soft px-1.5 py-0.5 font-mono text-[11.5px] font-medium text-primary">
                        {r.module_id}
                      </span>
                      <span className="text-muted">/</span>
                      <span className="font-mono text-[12px] font-medium text-ink">{r.collection}</span>
                      <span className="text-muted">/</span>
                      <span className="font-mono text-[12px] text-body">{r.id}</span>
                      {r.local_only ? (
                        <Pill tone="neutral">仅本机</Pill>
                      ) : (
                        <Pill tone="info">多端同步</Pill>
                      )}
                      {r.idx_str_1 && <Pill tone="neutral">s1:{r.idx_str_1}</Pill>}
                      {typeof r.idx_num_1 === 'number' && r.idx_num_1 !== 0 && <Pill tone="neutral">n1:{r.idx_num_1}</Pill>}
                      {(r.secrets_set || []).map((sk) => (
                        <span key={sk} className="inline-flex items-center gap-1 rounded-full bg-tone-warn-soft px-2 py-0.5 text-[11px] text-tone-warn">
                          <KeyRound className="h-3 w-3" /> {sk} (已加密)
                        </span>
                      ))}
                    </div>
                    <button
                      type="button"
                      disabled={busyAction === rowKey}
                      onClick={() => removeRecord(r)}
                      className="ui-icon-btn h-7 w-7 text-muted hover:text-tone-error"
                      title="删除此记录"
                    >
                      {busyAction === rowKey ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                    </button>
                  </div>

                  <pre className="max-h-40 overflow-auto rounded-lg border border-hairline-soft bg-surface/60 p-2.5 font-mono text-[11.5px] text-body">
                    {JSON.stringify(r.data, null, 2)}
                  </pre>

                  {hlcEntries.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
                      <span>字段级 HLC 向量：</span>
                      {hlcEntries.map(([field, hlc]) => (
                        <span key={field} className="rounded border border-hairline-soft bg-surface px-1.5 py-0.5 font-mono">
                          <strong className="text-body">{field}</strong>: {hlc}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}

/** Same as ModuleDataExplorer (the v0.3 name). */
export const ModuleDataPane = ModuleDataExplorer
