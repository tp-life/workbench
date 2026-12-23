import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, Check, Columns2, ExternalLink, FileDiff, Loader2, Trash2 } from 'lucide-react'
import { computeFieldDiff, computeLineDiff, Dialog, formatDiffValue, Notice, Pill, Segmented } from '@workbench/ui'
import { shellApi as api } from './services/host'

/** A sync conflict as GET /api/sync/conflicts(/<id>) returns it. */
export interface SyncConflictView {
  id: string
  module: string
  entity_type: string
  entity_id: string
  copy_id?: string
  kind: string
  winner: string
  summary: string
  local_at?: string
  remote_at?: string
  remote_device_name?: string
  local_deleted?: boolean
  remote_deleted?: boolean
  local_preview?: Record<string, unknown> | null
  remote_preview?: Record<string, unknown> | null
  current_preview?: unknown
  can_resolve?: boolean
  resolved: boolean
  resolution?: string
  resolved_at?: string
  created_at: string
}

interface Props {
  conflict: SyncConflictView | null
  moduleLabel: string
  onClose: () => void
  onResolved: (msg: string) => void
  onError: (msg: string) => void
  /** Opens the copy a conflict kept (copy_id); the button shows only when given. */
  onOpenCopy?: (copyId: string) => void
  /** Label of that button (default 查看冲突副本). */
  copyLabel?: string
}

const KIND_LABEL: Record<string, string> = {
  note_copy: '正文并发副本',
  edit_conflict: '并发覆盖留痕',
  delete_vs_edit: '删除与编辑冲突',
  field_conflict: '字段级合并冲突',
}

const RESOLUTION_LABEL: Record<string, string> = {
  keep_local: '已保留本机版本',
  use_remote: '已采用远端版本',
  keep_both: '已保留两者',
  dismiss: '已知晓/忽略',
}

const PRIMARY_TEXT_KEYS = ['content', 'code', 'script', 'approach_md', 'description', 'back', 'front', 'notes', 'detail']

function fmtTime(iso?: string): string {
  if (!iso) return '未知时间'
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

function pickPrimaryTextField(loc?: Record<string, unknown> | null, rem?: Record<string, unknown> | null): string | null {
  for (const k of PRIMARY_TEXT_KEYS) {
    const lv = loc?.[k]
    const rv = rem?.[k]
    if (typeof lv === 'string' || typeof rv === 'string') {
      const ls = typeof lv === 'string' ? lv : ''
      const rs = typeof rv === 'string' ? rv : ''
      if ((ls !== rs && (ls.includes('\n') || rs.includes('\n') || ls.length > 40 || rs.length > 40)) || k === 'content' || k === 'code' || k === 'script') {
        return k
      }
    }
  }
  return null
}

/**
 * Compares the two versions of a sync conflict (line diff, side by side or field by field) and resolves
 * it: keep this device's version, take the remote one, keep both (copies), or just mark it handled.
 */
export function SyncConflictDialog({ conflict, moduleLabel, onClose, onResolved, onError, onOpenCopy, copyLabel = '查看冲突副本' }: Props) {
  const [detail, setDetail] = useState<SyncConflictView | null>(null)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState<string>('')
  const [viewMode, setViewMode] = useState<'diff' | 'split' | 'fields'>('diff')
  const [onlyChanged, setOnlyChanged] = useState(true)
  const [deleteCopy, setDeleteCopy] = useState(true)

  useEffect(() => {
    if (!conflict) {
      setDetail(null)
      return
    }
    setDetail(conflict)
    setDeleteCopy(true)
    setLoading(true)
    api<SyncConflictView>(`/api/sync/conflicts/${encodeURIComponent(conflict.id)}`)
      .then((d) => {
        setDetail(d)
        const textKey = pickPrimaryTextField(d.local_preview, d.remote_preview)
        setViewMode(textKey ? 'diff' : 'fields')
      })
      .catch(() => {
        // Fallback to summary object from list.
      })
      .finally(() => setLoading(false))
  }, [conflict])

  const c = detail || conflict
  const textKey = useMemo(() => pickPrimaryTextField(c?.local_preview, c?.remote_preview), [c?.local_preview, c?.remote_preview])
  const fieldRows = useMemo(() => computeFieldDiff(c?.local_preview, c?.remote_preview), [c?.local_preview, c?.remote_preview])
  const visibleFields = useMemo(() => (onlyChanged ? fieldRows.filter((r) => r.changed) : fieldRows), [fieldRows, onlyChanged])

  const localText = useMemo(() => (textKey && typeof c?.local_preview?.[textKey] === 'string' ? (c.local_preview[textKey] as string) : ''), [c?.local_preview, textKey])
  const remoteText = useMemo(() => (textKey && typeof c?.remote_preview?.[textKey] === 'string' ? (c.remote_preview[textKey] as string) : ''), [c?.remote_preview, textKey])
  const diffLines = useMemo(() => (textKey ? computeLineDiff(localText, remoteText) : []), [localText, remoteText, textKey])

  if (!c) return null

  const runResolve = async (action: 'keep_local' | 'use_remote' | 'keep_both' | 'dismiss') => {
    setBusy(action)
    try {
      await api(`/api/sync/conflicts/${encodeURIComponent(c.id)}/resolve`, {
        method: 'POST',
        body: JSON.stringify({ action, delete_copy: c.kind === 'note_copy' ? deleteCopy : false }),
      })
      const label =
        action === 'keep_local'
          ? '已采用本机版本并等待同步推送'
          : action === 'use_remote'
          ? '已采用远端版本并等待同步推送'
          : action === 'keep_both'
          ? '已保留主笔记与冲突副本'
          : '已标记冲突处理完成'
      onResolved(label)
      onClose()
    } catch (e: any) {
      onError(e.message || '冲突处理失败')
    } finally {
      setBusy('')
    }
  }

  const isDeleteVsEdit = c.kind === 'delete_vs_edit'
  const keepLocalLabel = isDeleteVsEdit && c.local_deleted ? '采用本机（确认删除）' : '采用本机版本'
  const useRemoteLabel = isDeleteVsEdit && c.remote_deleted ? '采用远端（确认删除）' : '采用远端版本'

  return (
    <Dialog
      open={!!conflict}
      wide
      title={`同步冲突对比 · ${moduleLabel}`}
      description={c.summary}
      onClose={onClose}
      footer={
        c.resolved ? (
          <div className="flex w-full items-center justify-between gap-2">
            <span className="text-[12px] text-muted">
              {RESOLUTION_LABEL[c.resolution || ''] || '已处理'} · {fmtTime(c.resolved_at)}
            </span>
            <button type="button" onClick={onClose} className="ui-btn ui-btn-primary">
              关闭
            </button>
          </div>
        ) : (
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              {c.copy_id && onOpenCopy && (
                <button type="button" onClick={() => onOpenCopy(c.copy_id!)} className="ui-btn">
                  <ExternalLink className="h-3.5 w-3.5" /> {copyLabel}
                </button>
              )}
              {c.kind === 'note_copy' && c.copy_id && (
                <label className="inline-flex cursor-pointer items-center gap-1.5 text-[12px] text-muted">
                  <input type="checkbox" checked={deleteCopy} onChange={(e) => setDeleteCopy(e.target.checked)} />
                  选定单一版本后将副本移入回收站
                </label>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <button type="button" disabled={!!busy} onClick={() => runResolve('dismiss')} className="ui-btn ui-btn-ghost">
                仅标记已处理
              </button>
              {c.kind === 'note_copy' && (
                <button type="button" disabled={!!busy} onClick={() => runResolve('keep_both')} className="ui-btn">
                  {busy === 'keep_both' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  保留两者
                </button>
              )}
              {c.can_resolve && (
                <>
                  <button
                    type="button"
                    disabled={!!busy}
                    onClick={() => runResolve('keep_local')}
                    className={`ui-btn ${c.winner === 'local' ? 'ui-btn-primary' : ''}`}
                  >
                    {busy === 'keep_local' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : c.local_deleted ? <Trash2 className="h-3.5 w-3.5" /> : <Check className="h-3.5 w-3.5" />}
                    {keepLocalLabel}
                  </button>
                  <button
                    type="button"
                    disabled={!!busy}
                    onClick={() => runResolve('use_remote')}
                    className={`ui-btn ${c.winner === 'remote' ? 'ui-btn-primary' : ''}`}
                  >
                    {busy === 'use_remote' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : c.remote_deleted ? <Trash2 className="h-3.5 w-3.5" /> : <Check className="h-3.5 w-3.5" />}
                    {useRemoteLabel}
                  </button>
                </>
              )}
            </div>
          </div>
        )
      }
    >
      <div className="space-y-3 text-[12px]">
        {/* Meta summary */}
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2">
          <div className="flex flex-wrap items-center gap-2">
            <Pill tone="warn">{KIND_LABEL[c.kind || ''] || '同步冲突'}</Pill>
            <Pill tone={c.winner === 'local' ? 'info' : 'ok'}>
              当前自动生效：{c.winner === 'local' ? '本机版本' : c.winner === 'remote' ? `远端（${c.remote_device_name || '另一设备'}）` : '自动合并'}
            </Pill>
            <span className="font-mono text-[11px] text-muted">
              {c.entity_type} / {c.entity_id.slice(0, 12)}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted">
            <span>本机：{c.local_deleted ? '已删除' : fmtTime(c.local_at)}</span>
            <span>远端（{c.remote_device_name || '另一设备'}）：{c.remote_deleted ? '已删除' : fmtTime(c.remote_at)}</span>
          </div>
        </div>

        {loading && (
          <div className="flex items-center justify-center gap-2 py-6 text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 正在加载双端快照对比…
          </div>
        )}

        {!loading && isDeleteVsEdit && (
          <Notice tone="warn" icon={AlertTriangle}>
            {c.remote_deleted
              ? `远端设备「${c.remote_device_name || '另一设备'}」删除了该条目，但本机存在并发修改，已按「编辑优先」保留本机版本。如确认不再需要，可点击下方「采用远端（确认删除）」。`
              : `本机离线删除了该条目，但远端设备「${c.remote_device_name || '另一设备'}」存在并发修改，已按「编辑优先」恢复远端版本。如确认删除，可点击下方「采用本机（确认删除）」。`}
          </Notice>
        )}

        {!loading && (c.local_preview || c.remote_preview) && (
          <div className="space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                {textKey ? (
                  <Segmented<'diff' | 'split' | 'fields'>
                    value={viewMode}
                    onChange={setViewMode}
                    options={[
                      { value: 'diff', label: '行级 Diff' },
                      { value: 'split', label: '并排对比' },
                      { value: 'fields', label: '全部字段' },
                    ]}
                  />
                ) : (
                  <span className="inline-flex items-center gap-1 font-medium text-ink">
                    <FileDiff className="h-3.5 w-3.5 text-primary" /> 字段差异对比
                  </span>
                )}
              </div>
              {viewMode === 'fields' && (
                <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11px] text-muted">
                  <input type="checkbox" checked={onlyChanged} onChange={(e) => setOnlyChanged(e.target.checked)} />
                  仅显示有差异字段（{fieldRows.filter((r) => r.changed).length} / {fieldRows.length}）
                </label>
              )}
            </div>

            {textKey && viewMode === 'diff' && (
              <div className="overflow-hidden rounded-lg border border-hairline-soft bg-canvas">
                <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3 py-1.5 text-[11px] text-muted">
                  <span>字段：<span className="font-mono text-ink">{textKey}</span>（红 = 本机版本 / 绿 = 远端版本）</span>
                </div>
                <div className="max-h-[380px] overflow-auto font-mono text-[12px] leading-relaxed">
                  {diffLines.map((line, idx) => (
                    <div
                      key={idx}
                      className={`whitespace-pre-wrap break-all px-3 py-0.5 ${
                        line.kind === 'del'
                          ? 'bg-red-500/10 text-red-700 dark:text-red-300'
                          : line.kind === 'add'
                          ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                          : 'text-body'
                      }`}
                    >
                      <span className="mr-2 inline-block w-3 select-none opacity-60">
                        {line.kind === 'del' ? '-' : line.kind === 'add' ? '+' : ' '}
                      </span>
                      {line.text || ' '}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {textKey && viewMode === 'split' && (
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                <div className="overflow-hidden rounded-lg border border-hairline-soft bg-canvas">
                  <div className="flex items-center gap-1.5 border-b border-hairline-soft bg-surface px-3 py-1.5 font-medium text-ink">
                    <Columns2 className="h-3.5 w-3.5 text-primary" /> 本机版本
                    {c.winner === 'local' && <Pill tone="info">当前生效</Pill>}
                  </div>
                  <pre className="max-h-[360px] overflow-auto whitespace-pre-wrap break-words p-3 font-mono text-[12px] text-body">
                    {c.local_deleted ? '（已删除）' : localText || '（空）'}
                  </pre>
                </div>
                <div className="overflow-hidden rounded-lg border border-hairline-soft bg-canvas">
                  <div className="flex items-center gap-1.5 border-b border-hairline-soft bg-surface px-3 py-1.5 font-medium text-ink">
                    <Columns2 className="h-3.5 w-3.5 text-tone-ok" /> 远端版本（{c.remote_device_name || '另一设备'}）
                    {c.winner === 'remote' && <Pill tone="ok">当前生效</Pill>}
                  </div>
                  <pre className="max-h-[360px] overflow-auto whitespace-pre-wrap break-words p-3 font-mono text-[12px] text-body">
                    {c.remote_deleted ? '（已删除）' : remoteText || '（空）'}
                  </pre>
                </div>
              </div>
            )}

            {viewMode === 'fields' && (
              <div className="overflow-hidden rounded-lg border border-hairline-soft bg-canvas">
                <div className="hidden grid-cols-[140px_1fr_1fr] border-b border-hairline-soft bg-surface px-3 py-1.5 text-[11px] font-medium text-muted sm:grid">
                  <div>字段</div>
                  <div>本机版本 {c.winner === 'local' ? '（当前生效）' : ''}</div>
                  <div>远端版本（{c.remote_device_name || '另一设备'}）{c.winner === 'remote' ? '（当前生效）' : ''}</div>
                </div>
                <div className="max-h-[380px] divide-y divide-hairline-soft overflow-auto">
                  {visibleFields.length === 0 ? (
                    <div className="py-6 text-center text-muted">无可对比字段</div>
                  ) : (
                    visibleFields.map((row) => (
                      <div
                        key={row.key}
                        className={`grid grid-cols-1 gap-2 px-3 py-2 text-[12px] sm:grid-cols-[140px_1fr_1fr] ${row.changed ? 'bg-amber-500/5' : ''}`}
                      >
                        <div className="truncate font-mono text-[11px] font-medium text-ink" title={row.key}>
                          {row.key}
                        </div>
                        <div>
                          <div className="mb-0.5 text-[10.5px] font-medium text-muted sm:hidden">本机版本</div>
                          <pre className="max-h-36 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-body">
                            {c.local_deleted ? '（已删除）' : formatDiffValue(row.localValue)}
                          </pre>
                        </div>
                        <div>
                          <div className="mb-0.5 text-[10.5px] font-medium text-muted sm:hidden">远端版本</div>
                          <pre className="max-h-36 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-body">
                            {c.remote_deleted ? '（已删除）' : formatDiffValue(row.remoteValue)}
                          </pre>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  )
}
