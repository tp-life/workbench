import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cloud,
  HardDrive,
  History,
  KeyRound,
  Loader2,
  RefreshCw,
  RotateCcw,
  Shield,
  Trash2,
} from 'lucide-react'
import type { LiveEventClient } from '@workbench/sdk'
import { Dialog, Field, MeterBar, Notice, Pill, Segmented, SettingRow, Switch } from '@workbench/ui'

export interface SyncModuleMeta {
  id: string
  title: string
  order: number
  priority?: number
  default_enabled?: boolean
  per_machine?: boolean
  blob_channel?: boolean
}

interface SyncSettings {
  enabled: boolean
  device_id: string
  device_name: string
  provider: string
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key: string
  secret_key?: string
  has_secret: boolean
  path_style: boolean
  passphrase?: string
  has_passphrase: boolean
  key_epoch: number
  interval_minutes: number
  modules: Record<string, boolean>
  sync_credentials: boolean
  apply_modes?: Record<string, string>
  quota_mb: number
  log_retention_days: number
  snapshot_daily_keep: number
  snapshot_weekly_keep: number
  max_device_backups: number
  auto_backup_enabled: boolean
}

interface SyncUsageReport {
  total_bytes: number
  quota_bytes: number
  percent: number
  warning: boolean
  quota_blocked: boolean
  object_count: number
  by_module: Record<string, number>
  by_backup: Record<string, number>
}

interface ModuleSyncStatus {
  module: string
  enabled: boolean
  pending_count: number
  last_sync_at?: string
  last_error?: string
  pulled: number
  pushed: number
}

interface SyncStatus {
  configured: boolean
  enabled: boolean
  running: boolean
  device_id: string
  device_name: string
  last_sync_at?: string
  last_error?: string
  key_epoch: number
  open_conflicts: number
  usage: SyncUsageReport
  modules: ModuleSyncStatus[]
}

interface SyncConflictView {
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
  local_preview?: unknown
  remote_preview?: unknown
  current_preview?: unknown
  can_resolve?: boolean
  resolved: boolean
  resolution?: string
  created_at: string
}

interface SyncSnapshotInfo {
  key: string
  module: string
  device_id: string
  created_at: string
  size: number
}

interface SyncBackupInfo {
  key: string
  device_id: string
  device_name?: string
  created_at: string
  size: number
  modules?: string[]
  include_credentials?: boolean
}

export interface SyncSettingsPaneProps {
  open: boolean
  events?: LiveEventClient
  focusRef?: string
  onFocusHandled?: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

const PROVIDERS = [
  { id: 'r2', label: 'Cloudflare R2（推荐）', region: 'auto', pathStyle: true, hint: 'https://<account_id>.r2.cloudflarestorage.com' },
  { id: 's3', label: 'AWS S3', region: 'us-east-1', pathStyle: false, hint: 'https://s3.us-east-1.amazonaws.com' },
  { id: 'cos', label: '腾讯云 COS', region: 'ap-shanghai', pathStyle: false, hint: 'https://cos.ap-shanghai.myqcloud.com' },
  { id: 'oss', label: '阿里云 OSS', region: 'cn-hangzhou', pathStyle: false, hint: 'https://oss-cn-hangzhou.aliyuncs.com' },
  { id: 'minio', label: '自建 MinIO', region: 'us-east-1', pathStyle: true, hint: 'https://minio.example.com' },
  { id: 'custom', label: '自定义 S3 兼容', region: 'auto', pathStyle: true, hint: '任何支持 S3 Signature V4 的私有对象存储' },
]

async function syncFetch<T = any>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  })
  const text = await res.text()
  let data: any = null
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    data = { error: text }
  }
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`)
  }
  return data as T
}

function formatBytes(n: number): string {
  if (!n || n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function formatTime(iso?: string): string {
  if (!iso) return '尚未同步'
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

export function SyncSettingsPane({ open, events, focusRef, onFocusHandled, onNotify }: SyncSettingsPaneProps) {
  const conflictsRef = useRef<HTMLDivElement | null>(null)
  const [modules, setModules] = useState<SyncModuleMeta[]>([])
  const [cfg, setCfg] = useState<SyncSettings | null>(null)
  const [status, setStatus] = useState<SyncStatus | null>(null)
  const [conflicts, setConflicts] = useState<SyncConflictView[]>([])
  const [showAllConflicts, setShowAllConflicts] = useState(false)

  const [secretInput, setSecretInput] = useState('')
  const [passInput, setPassInput] = useState('')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [backingUp, setBackingUp] = useState(false)
  const [gcing, setGcing] = useState(false)
  const [usageOpen, setUsageOpen] = useState(false)

  // Conflict detail dialog
  const [activeConflict, setActiveConflict] = useState<SyncConflictView | null>(null)
  const [resolving, setResolving] = useState(false)

  // Restore center
  const [restoreTab, setRestoreTab] = useState<'snapshots' | 'backups'>('snapshots')
  const [snapModule, setSnapModule] = useState('')
  const [snapshots, setSnapshots] = useState<SyncSnapshotInfo[]>([])
  const [backups, setBackups] = useState<SyncBackupInfo[]>([])
  const [loadingRestore, setLoadingRestore] = useState(false)
  const [confirmSnap, setConfirmSnap] = useState<SyncSnapshotInfo | null>(null)
  const [restoreBackup, setRestoreBackup] = useState<SyncBackupInfo | null>(null)
  const [restoreMods, setRestoreMods] = useState<Record<string, boolean>>({})
  const [restoring, setRestoring] = useState(false)

  const moduleLabels = useMemo(
    () => Object.fromEntries(modules.map((m) => [m.id, m.title || m.id])),
    [modules],
  )

  const loadAll = useCallback(
    async (refreshUsage = false) => {
      setLoading(true)
      try {
        const [modsRes, s, st, cf] = await Promise.all([
          syncFetch<{ modules: SyncModuleMeta[] }>('/api/sync/modules').catch(() => ({ modules: [] })),
          syncFetch<SyncSettings>('/api/sync/settings'),
          syncFetch<SyncStatus>(`/api/sync/status${refreshUsage ? '?refresh=1' : ''}`),
          syncFetch<{ conflicts: SyncConflictView[] }>(`/api/sync/conflicts${showAllConflicts ? '?all=1' : ''}`).catch(
            () => ({ conflicts: [] }),
          ),
        ])
        const modList = modsRes.modules || []
        setModules(modList)
        setCfg(s)
        setStatus(st)
        setConflicts(cf.conflicts || [])
        setSnapModule((prev) => (prev && modList.some((m) => m.id === prev) ? prev : modList[0]?.id || ''))
      } catch (e: any) {
        onNotify(e?.message || '读取同步配置失败', true)
      } finally {
        setLoading(false)
      }
    },
    [onNotify, showAllConflicts],
  )

  useEffect(() => {
    if (!open) return
    setSecretInput('')
    setPassInput('')
    void loadAll(false)
  }, [open, loadAll])

  useEffect(() => {
    if (!open || !events) return
    return events.subscribe((ev) => {
      if (ev.type === 'sync.status' || ev.type === 'sync.conflict' || ev.type === 'sync.pending') {
        void loadAll(false)
      }
    })
  }, [open, events, loadAll])

  useEffect(() => {
    if (!open || !focusRef || loading) return
    if (focusRef === 'conflicts') {
      setShowAllConflicts(true)
      conflictsRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
      onFocusHandled?.()
    }
  }, [open, focusRef, loading, onFocusHandled])

  const loadRestoreList = useCallback(async () => {
    if (!status?.configured) return
    if (restoreTab === 'snapshots' && !snapModule) return
    setLoadingRestore(true)
    try {
      if (restoreTab === 'snapshots') {
        const r = await syncFetch<{ snapshots: SyncSnapshotInfo[] }>(
          `/api/sync/snapshots?module=${encodeURIComponent(snapModule)}`,
        )
        setSnapshots(r.snapshots || [])
      } else {
        const r = await syncFetch<{ backups: SyncBackupInfo[] }>('/api/sync/backups')
        setBackups(r.backups || [])
      }
    } catch (e: any) {
      onNotify(e?.message || '加载云端列表失败', true)
    } finally {
      setLoadingRestore(false)
    }
  }, [restoreTab, snapModule, status?.configured, onNotify])

  useEffect(() => {
    if (open && status?.configured) {
      void loadRestoreList()
    }
  }, [open, status?.configured, restoreTab, snapModule, loadRestoreList])

  const saveSettings = async (override?: Partial<SyncSettings>) => {
    if (!cfg) return
    setSaving(true)
    try {
      const payload: SyncSettings = {
        ...cfg,
        ...override,
        secret_key: secretInput.trim() || undefined,
        passphrase: passInput.trim() || undefined,
      }
      const saved = await syncFetch<SyncSettings>('/api/sync/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
      setCfg(saved)
      setSecretInput('')
      setPassInput('')
      onNotify('同步与备份配置已保存')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e?.message || '保存配置失败', true)
    } finally {
      setSaving(false)
    }
  }

  const testConnection = async () => {
    if (!cfg) return
    setTesting(true)
    try {
      const res = await syncFetch<{ ok: boolean; objects: number; meta_exists: boolean; passphrase: string }>(
        '/api/sync/test',
        {
          method: 'POST',
          body: JSON.stringify({
            ...cfg,
            secret_key: secretInput.trim() || undefined,
            passphrase: passInput.trim() || undefined,
          }),
        },
      )
      onNotify(
        res.meta_exists
          ? `连接成功（桶内 ${res.objects} 个对象，加密口令${res.passphrase === 'verified' ? '已验证通过' : '待验证'}）`
          : `连接成功（新桶，共 ${res.objects} 个对象，可点击初始化口令）`,
      )
    } catch (e: any) {
      onNotify(e?.message || '连接测试失败', true)
    } finally {
      setTesting(false)
    }
  }

  const initPassphrase = async (rotate = false) => {
    if (!cfg) return
    setTesting(true)
    try {
      await saveSettings()
      const res = await syncFetch<{ created?: boolean; rotated?: boolean; key_epoch: number }>(
        '/api/sync/init-passphrase',
        {
          method: 'POST',
          body: JSON.stringify({ passphrase: passInput.trim() || '', rotate }),
        },
      )
      onNotify(
        res.rotated
          ? `已轮换同步口令（Epoch ${res.key_epoch}），其他设备需输入新口令`
          : res.created
            ? `已初始化云端加密校验头（Epoch ${res.key_epoch}）`
            : `口令校验通过，已绑定该同步桶（Epoch ${res.key_epoch}）`,
      )
      setPassInput('')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e?.message || '口令初始化失败', true)
    } finally {
      setTesting(false)
    }
  }

  const runSync = async () => {
    setSyncing(true)
    try {
      const rep = await syncFetch<{
        modules: Record<string, { pulled: number; pushed: number; conflicts: number; error?: string }>
        error?: string
      }>('/api/sync/run', { method: 'POST', body: '{}' })
      let pulled = 0
      let pushed = 0
      let conf = 0
      for (const m of Object.values(rep.modules || {})) {
        pulled += m.pulled || 0
        pushed += m.pushed || 0
        conf += m.conflicts || 0
      }
      if (rep.error) {
        onNotify(`同步完成但有告警：${rep.error}`, true)
      } else {
        onNotify(`同步完成：拉取 ${pulled} 项，推送 ${pushed} 项${conf ? `，冲突 ${conf} 项` : ''}`)
      }
      await loadAll(true)
    } catch (e: any) {
      onNotify(e?.message || '同步失败', true)
    } finally {
      setSyncing(false)
    }
  }

  const createBackup = async () => {
    setBackingUp(true)
    try {
      const res = await syncFetch<{ key?: string; size?: number; skipped?: boolean }>('/api/sync/backups', {
        method: 'POST',
        body: JSON.stringify({ force: true }),
      })
      onNotify(res.skipped ? '内容与最近备份一致，已跳过重复上传' : `整机加密备份已上传（${formatBytes(res.size || 0)}）`)
      await loadAll(true)
      if (restoreTab === 'backups') await loadRestoreList()
    } catch (e: any) {
      onNotify(e?.message || '创建备份失败', true)
    } finally {
      setBackingUp(false)
    }
  }

  const runGC = async () => {
    setGcing(true)
    try {
      const rep = await syncFetch<{ deleted_objects: number; freed_bytes: number }>('/api/sync/gc', { method: 'POST' })
      onNotify(`清理完成：删除 ${rep.deleted_objects} 个过期对象，释放 ${formatBytes(rep.freed_bytes)}`)
      await loadAll(true)
    } catch (e: any) {
      onNotify(e?.message || '清理失败', true)
    } finally {
      setGcing(false)
    }
  }

  const openConflictDetail = async (c: SyncConflictView) => {
    setActiveConflict(c)
    try {
      const detail = await syncFetch<SyncConflictView>(`/api/sync/conflicts/${encodeURIComponent(c.id)}`)
      setActiveConflict(detail)
    } catch {
      // keep summary view
    }
  }

  const resolveConflict = async (id: string, action: 'keep_local' | 'use_remote' | 'dismiss') => {
    setResolving(true)
    try {
      await syncFetch(`/api/sync/conflicts/${encodeURIComponent(id)}/resolve`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      onNotify(action === 'dismiss' ? '已忽略该冲突记录' : '已处理冲突并将结果加入同步队列')
      setActiveConflict(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e?.message || '冲突处理失败', true)
    } finally {
      setResolving(false)
    }
  }

  const doRestoreSnapshot = async () => {
    if (!confirmSnap) return
    setRestoring(true)
    try {
      const res = await syncFetch<{ restored: number }>('/api/sync/snapshots/restore', {
        method: 'POST',
        body: JSON.stringify({ module: confirmSnap.module, key: confirmSnap.key }),
      })
      onNotify(`已回滚「${moduleLabels[confirmSnap.module] || confirmSnap.module}」（恢复 ${res.restored} 项）`)
      setConfirmSnap(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e?.message || '快照回滚失败', true)
    } finally {
      setRestoring(false)
    }
  }

  const openBackupRestore = (b: SyncBackupInfo) => {
    setRestoreBackup(b)
    const init: Record<string, boolean> = {}
    for (const m of b.modules || modules.map((x) => x.id)) {
      init[m] = true
    }
    setRestoreMods(init)
  }

  const doRestoreBackup = async () => {
    if (!restoreBackup) return
    const selected = Object.entries(restoreMods)
      .filter(([, on]) => on)
      .map(([k]) => k)
    if (selected.length === 0) {
      onNotify('请至少勾选一个要恢复的模块', true)
      return
    }
    setRestoring(true)
    try {
      await syncFetch('/api/sync/backups/restore', {
        method: 'POST',
        body: JSON.stringify({ key: restoreBackup.key, modules: selected }),
      })
      onNotify(`已从设备备份恢复 ${selected.length} 个模块`)
      setRestoreBackup(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e?.message || '备份恢复失败', true)
    } finally {
      setRestoring(false)
    }
  }

  if (loading && !cfg) {
    return (
      <div className="flex items-center justify-center gap-2 py-10 text-[13px] text-muted">
        <Loader2 className="h-4 w-4 animate-spin" /> 正在加载同步与备份配置…
      </div>
    )
  }
  if (!cfg) return null

  const usage = status?.usage
  const pct = usage?.percent ?? 0
  const modStatusMap = Object.fromEntries((status?.modules || []).map((m) => [m.module, m]))
  const providerMeta = PROVIDERS.find((p) => p.id === cfg.provider) || PROVIDERS[0]

  return (
    <div className="space-y-4 text-xs">
      {/* 1. Status & Quota */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Cloud className="h-4 w-4 text-primary" />
            <span className="text-[13px] font-semibold text-ink">多端同步与灾备状态</span>
            <Pill
              dot
              tone={
                status?.running
                  ? 'info'
                  : status?.last_error
                    ? 'error'
                    : status?.configured
                      ? 'ok'
                      : 'neutral'
              }
            >
              {status?.running ? '同步中' : status?.last_error ? '同步异常' : status?.configured ? '已就绪' : '未配置'}
            </Pill>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <button type="button" disabled={!status?.configured || syncing} onClick={runSync} className="ui-btn ui-btn-primary">
              {syncing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              立即同步
            </button>
            <button type="button" disabled={!status?.configured || backingUp} onClick={createBackup} className="ui-btn">
              {backingUp ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Archive className="h-3.5 w-3.5" />}
              立即备份
            </button>
            <button type="button" disabled={!status?.configured || gcing} onClick={runGC} className="ui-btn">
              {gcing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              清理旧版本
            </button>
            <button type="button" onClick={() => setShowAllConflicts((v) => !v)} className="ui-btn">
              <AlertTriangle className="h-3.5 w-3.5" />
              {showAllConflicts ? '收起冲突' : `冲突${status?.open_conflicts ? ` (${status.open_conflicts})` : ''}`}
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
          <span>
            本机：<span className="font-medium text-ink">{cfg.device_name}</span> · 上次同步：{formatTime(status?.last_sync_at)}
          </span>
          <button
            type="button"
            onClick={() => {
              const next = !usageOpen
              setUsageOpen(next)
              if (next && status?.configured) void loadAll(true)
            }}
            className="inline-flex items-center gap-1 text-primary hover:underline"
          >
            <HardDrive className="h-3.5 w-3.5" />
            云端空间：{formatBytes(usage?.total_bytes || 0)} / {cfg.quota_mb} MB ({pct.toFixed(1)}%)
            {usageOpen ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
          </button>
        </div>

        <MeterBar value={pct} muted={!status?.configured} />

        {status?.last_error && (
          <Notice tone="error" icon={AlertTriangle}>
            {status.last_error}
          </Notice>
        )}

        {usage?.warning && (
          <Notice tone={usage.quota_blocked ? 'error' : 'warn'} icon={AlertTriangle}>
            {usage.quota_blocked
              ? `云端同步空间已触达配额上限 (${cfg.quota_mb} MB) 并暂停上传，请清理旧版本或调高配额。`
              : `云端空间占用已达 ${pct.toFixed(1)}%，建议点击「清理旧版本」释放旧快照与增量日志。`}
          </Notice>
        )}

        {usageOpen && usage && (
          <div className="grid grid-cols-1 gap-2 rounded-lg border border-hairline-soft bg-canvas p-3 sm:grid-cols-2">
            <div>
              <div className="mb-1.5 font-medium text-ink">同步区按模块占用</div>
              {Object.keys(usage.by_module || {}).length === 0 ? (
                <div className="text-muted">暂无对象</div>
              ) : (
                Object.entries(usage.by_module).map(([k, v]) => (
                  <div key={k} className="flex justify-between py-0.5 text-[12px]">
                    <span className="text-muted">{moduleLabels[k] || k}</span>
                    <span className="font-mono text-ink">{formatBytes(v)}</span>
                  </div>
                ))
              )}
            </div>
            <div>
              <div className="mb-1.5 font-medium text-ink">整机备份区按设备占用</div>
              {Object.keys(usage.by_backup || {}).length === 0 ? (
                <div className="text-muted">暂无整机备份</div>
              ) : (
                Object.entries(usage.by_backup).map(([k, v]) => (
                  <div key={k} className="flex justify-between py-0.5 text-[12px]">
                    <span className="truncate font-mono text-muted">{k.slice(0, 8)}</span>
                    <span className="font-mono text-ink">{formatBytes(v)}</span>
                  </div>
                ))
              )}
            </div>
          </div>
        )}
      </div>

      {/* 2. Conflicts */}
      {(conflicts.length > 0 || showAllConflicts) && (
        <div ref={conflictsRef} className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <AlertTriangle className="h-4 w-4 text-tone-warn" />
              <span className="text-[13px] font-semibold text-ink">同步冲突中心</span>
              {(status?.open_conflicts || 0) > 0 && <Pill tone="warn">{status?.open_conflicts} 项待处理</Pill>}
            </div>
            <Segmented<'open' | 'all'>
              value={showAllConflicts ? 'all' : 'open'}
              onChange={(v) => setShowAllConflicts(v === 'all')}
              options={[
                { value: 'open', label: '待处理' },
                { value: 'all', label: '全部历史' },
              ]}
            />
          </div>
          {conflicts.length === 0 ? (
            <div className="rounded-lg border border-hairline-soft bg-canvas py-5 text-center text-[12px] text-muted">
              暂无冲突记录
            </div>
          ) : (
            <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
              {conflicts.map((c) => (
                <div key={c.id} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Pill tone="neutral">{moduleLabels[c.module] || c.module}</Pill>
                      {c.resolved ? (
                        <Pill tone="ok">已处理</Pill>
                      ) : (
                        <Pill tone={c.winner === 'local' ? 'info' : 'warn'}>
                          当前生效：{c.winner === 'local' ? '本机' : c.winner === 'remote' ? '远端' : '合并'}
                        </Pill>
                      )}
                      <span className="text-[11px] text-muted">{formatTime(c.created_at)}</span>
                    </div>
                    <div className="text-[12px] text-ink">{c.summary}</div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <button type="button" onClick={() => void openConflictDetail(c)} className="ui-btn ui-btn-primary">
                      {c.resolved ? '查看详情' : '对比并处理'}
                    </button>
                    {!c.resolved && (
                      <button type="button" onClick={() => void resolveConflict(c.id, 'dismiss')} className="ui-btn ui-btn-ghost">
                        忽略
                      </button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* 3. Storage & E2EE Passphrase */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Shield className="h-4 w-4 text-tone-ok" />
              私有云端存储与端到端加密
            </div>
            <div className="mt-0.5 text-[12px] text-muted">所有同步与备份载荷均使用口令在本地加密后上传。</div>
          </div>
          <button type="button" disabled={testing} onClick={testConnection} className="ui-btn">
            {testing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            测试连接
          </button>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="存储预设" hint={providerMeta.hint}>
            <select
              value={cfg.provider}
              onChange={(e) => {
                const p = PROVIDERS.find((x) => x.id === e.target.value)
                setCfg({
                  ...cfg,
                  provider: e.target.value,
                  region: p?.region || cfg.region,
                  path_style: p ? p.pathStyle : cfg.path_style,
                })
              }}
              className="ui-select"
            >
              {PROVIDERS.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="Endpoint 地址">
            <input
              value={cfg.endpoint}
              onChange={(e) => setCfg({ ...cfg, endpoint: e.target.value })}
              placeholder="https://<account_id>.r2.cloudflarestorage.com"
              className="ui-input font-mono"
            />
          </Field>
          <Field label="私有桶名称 (Bucket)">
            <input
              value={cfg.bucket}
              onChange={(e) => setCfg({ ...cfg, bucket: e.target.value })}
              placeholder="private-sync"
              className="ui-input font-mono"
            />
          </Field>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <Field label="Region">
              <input
                value={cfg.region}
                onChange={(e) => setCfg({ ...cfg, region: e.target.value })}
                placeholder="auto"
                className="ui-input font-mono"
              />
            </Field>
            <Field label="目录前缀 (Prefix)">
              <input
                value={cfg.prefix}
                onChange={(e) => setCfg({ ...cfg, prefix: e.target.value })}
                className="ui-input font-mono"
              />
            </Field>
          </div>
          <Field label="Access Key ID">
            <input
              value={cfg.access_key}
              onChange={(e) => setCfg({ ...cfg, access_key: e.target.value })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="Secret Access Key" hint={cfg.has_secret ? '已加密保存在本机，留空保持不变' : '请填写私有桶 API Secret'}>
            <input
              type="password"
              value={secretInput}
              onChange={(e) => setSecretInput(e.target.value)}
              placeholder={cfg.has_secret ? '••••••••（留空不变）' : ''}
              className="ui-input font-mono"
            />
          </Field>
        </div>

        <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-canvas p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 font-medium text-ink">
              <KeyRound className="h-3.5 w-3.5 text-tone-info" />
              端到端同步口令（PBKDF2-SHA256 + AES-256-GCM）
            </div>
            <Pill tone={cfg.has_passphrase && cfg.key_epoch > 0 ? 'ok' : cfg.has_passphrase ? 'info' : 'warn'}>
              {cfg.has_passphrase && cfg.key_epoch > 0
                ? `已绑定 · Epoch ${cfg.key_epoch}`
                : cfg.has_passphrase
                  ? '已保存本地，待校验桶头'
                  : '未设置'}
            </Pill>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="password"
              value={passInput}
              onChange={(e) => setPassInput(e.target.value)}
              placeholder={cfg.has_passphrase ? '输入新口令以修改或轮换（留空保持不变）' : '请设置至少 6 位同步口令'}
              className="ui-input min-w-[200px] flex-1"
            />
            <button type="button" disabled={testing} onClick={() => void initPassphrase(false)} className="ui-btn">
              <CheckCircle2 className="h-3.5 w-3.5" /> 初始化 / 校验口令
            </button>
            {cfg.key_epoch > 0 && passInput.trim().length >= 6 && (
              <button type="button" disabled={testing} onClick={() => void initPassphrase(true)} className="ui-btn text-tone-warn">
                轮换口令
              </button>
            )}
          </div>
          <div className="text-[11px] text-muted">
            同步口令绝不上传云端，所有设备需输入相同口令；遗忘将无法恢复云端密文。
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 pt-1 sm:grid-cols-3">
          <Field label="本机设备名">
            <input
              value={cfg.device_name}
              onChange={(e) => setCfg({ ...cfg, device_name: e.target.value })}
              className="ui-input"
            />
          </Field>
          <Field label="定时拉取间隔（分钟）">
            <input
              type="number"
              min={1}
              max={1440}
              value={cfg.interval_minutes}
              onChange={(e) => setCfg({ ...cfg, interval_minutes: Number(e.target.value) || 5 })}
              className="ui-input font-mono"
            />
          </Field>
          <div className="flex items-end justify-between rounded-lg border border-hairline-soft bg-canvas px-3 py-2">
            <div>
              <div className="text-[12px] font-medium text-ink">自动后台同步</div>
              <div className="text-[11px] text-muted">本地改动 5 秒防抖推送</div>
            </div>
            <Switch label="自动后台同步" checked={cfg.enabled} onChange={(v) => setCfg({ ...cfg, enabled: v })} />
          </div>
        </div>
      </div>

      {/* 4. Dynamic Module Selection */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="mb-1">
          <div className="text-[13px] font-semibold text-ink">选择要同步的模块</div>
          <div className="text-[12px] text-muted">
            列表由已注册同步适配器自动提供；取消勾选仅停止同步，不删除本机已有数据。
          </div>
        </div>

        <div className="divide-y divide-hairline-soft">
          {modules.length === 0 ? (
            <div className="py-4 text-center text-[12px] text-muted">当前无已注册同步模块</div>
          ) : (
            modules.map((m) => {
              const ms = modStatusMap[m.id]
              const checked = !!cfg.modules?.[m.id]
              return (
                <SettingRow
                  key={m.id}
                  title={
                    <div className="flex flex-wrap items-center gap-2">
                      <span>{m.title || m.id}</span>
                      <span className="font-mono text-[11px] text-muted">({m.id})</span>
                      {m.per_machine && <Pill tone="neutral">本机相关</Pill>}
                      {ms?.pending_count ? <Pill tone="info">待推送 {ms.pending_count}</Pill> : null}
                      {ms?.last_error ? <Pill tone="error">异常</Pill> : null}
                    </div>
                  }
                  description={
                    ms?.last_error
                      ? `最近同步异常：${ms.last_error}`
                      : m.per_machine
                        ? '本机相关配置模块，按需启用'
                        : '增量加密同步，支持历史快照与整机恢复'
                  }
                >
                  <Switch
                    label={`同步 ${m.title || m.id}`}
                    checked={checked}
                    onChange={(v) => setCfg({ ...cfg, modules: { ...(cfg.modules || {}), [m.id]: v } })}
                  />
                </SettingRow>
              )
            })
          )}

          <SettingRow
            title={
              <div className="flex items-center gap-1.5 text-ink">
                <KeyRound className="h-3.5 w-3.5 text-tone-warn" />
                <span>凭据加密同步</span>
                <Pill tone={cfg.sync_credentials ? 'warn' : 'neutral'}>
                  {cfg.sync_credentials ? '已开启' : '仅同步非敏感数据'}
                </Pill>
              </div>
            }
            description="开启后敏感密钥字段经同步口令本地加密上传；关闭时绝不上传任何密钥或令牌。"
          >
            <Switch
              label="凭据加密同步"
              checked={cfg.sync_credentials}
              onChange={(v) => setCfg({ ...cfg, sync_credentials: v })}
            />
          </SettingRow>
        </div>
      </div>

      {/* 5. Quota & Retention */}
      <div className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="text-[13px] font-semibold text-ink">空间配额与保留策略</div>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
          <Field label="空间配额 (MB)">
            <input
              type="number"
              min={128}
              max={8192}
              value={cfg.quota_mb}
              onChange={(e) => setCfg({ ...cfg, quota_mb: Number(e.target.value) || 512 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="日志保留 (天)">
            <input
              type="number"
              min={1}
              max={365}
              value={cfg.log_retention_days}
              onChange={(e) => setCfg({ ...cfg, log_retention_days: Number(e.target.value) || 14 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每日快照">
            <input
              type="number"
              min={1}
              max={90}
              value={cfg.snapshot_daily_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_daily_keep: Number(e.target.value) || 7 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每周快照">
            <input
              type="number"
              min={0}
              max={52}
              value={cfg.snapshot_weekly_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_weekly_keep: Number(e.target.value) || 4 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="设备备份上限">
            <input
              type="number"
              min={1}
              max={30}
              value={cfg.max_device_backups}
              onChange={(e) => setCfg({ ...cfg, max_device_backups: Number(e.target.value) || 5 })}
              className="ui-input font-mono"
            />
          </Field>
        </div>
        <div className="flex justify-end border-t border-hairline-soft pt-3">
          <button type="button" disabled={saving} onClick={() => void saveSettings()} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存同步与空间配置
          </button>
        </div>
      </div>

      {/* 6. Restore Center */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
            <History className="h-4 w-4 text-primary" />
            恢复中心
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Segmented<'snapshots' | 'backups'>
              value={restoreTab}
              onChange={setRestoreTab}
              options={[
                { value: 'snapshots', label: '模块快照回滚' },
                { value: 'backups', label: '整机备份恢复' },
              ]}
            />
            <button type="button" disabled={!status?.configured || loadingRestore} onClick={() => void loadRestoreList()} className="ui-btn">
              {loadingRestore ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            </button>
          </div>
        </div>

        {!status?.configured ? (
          <div className="py-4 text-center text-[12px] text-muted">请先完成上方云端存储与同步口令配置。</div>
        ) : restoreTab === 'snapshots' ? (
          <div className="space-y-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[12px] text-muted">选择模块：</span>
              <select value={snapModule} onChange={(e) => setSnapModule(e.target.value)} className="ui-select w-full sm:w-52">
                {modules.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.title || m.id}
                  </option>
                ))}
              </select>
            </div>
            {snapshots.length === 0 ? (
              <div className="rounded-lg border border-hairline-soft bg-canvas py-5 text-center text-[12px] text-muted">
                该模块暂无云端历史快照
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                {snapshots.map((sn) => (
                  <div key={sn.key} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                    <div className="min-w-0">
                      <div className="font-medium text-ink">{formatTime(sn.created_at)}</div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        来源设备 {sn.device_id} · {formatBytes(sn.size)}
                      </div>
                    </div>
                    <button type="button" onClick={() => setConfirmSnap(sn)} className="ui-btn shrink-0">
                      <RotateCcw className="h-3.5 w-3.5" /> 回滚至此版本
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : backups.length === 0 ? (
          <div className="rounded-lg border border-hairline-soft bg-canvas py-5 text-center text-[12px] text-muted">
            云端暂无设备整机备份，可点击顶部「立即备份」创建首份加密备份
          </div>
        ) : (
          <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
            {backups.map((b) => (
              <div key={b.key} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2 font-medium text-ink">
                    <span>{b.device_name || b.device_id.slice(0, 8)}</span>
                    <span className="text-[11px] font-normal text-muted">{formatTime(b.created_at)}</span>
                    {b.include_credentials && <Pill tone="warn">含加密凭据</Pill>}
                  </div>
                  <div className="mt-0.5 text-[11px] text-muted">
                    包含模块：{(b.modules || []).map((m) => moduleLabels[m] || m).join('、') || '全部'} · {formatBytes(b.size)}
                  </div>
                </div>
                <button type="button" onClick={() => openBackupRestore(b)} className="ui-btn shrink-0">
                  <RotateCcw className="h-3.5 w-3.5" /> 按模块恢复
                </button>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Conflict Detail Dialog */}
      <Dialog
        open={!!activeConflict}
        wide
        title={`同步冲突详情 · ${activeConflict ? moduleLabels[activeConflict.module] || activeConflict.module : ''}`}
        description={activeConflict?.summary}
        onClose={() => setActiveConflict(null)}
        footer={
          activeConflict && !activeConflict.resolved ? (
            <>
              <button
                type="button"
                disabled={resolving}
                onClick={() => void resolveConflict(activeConflict.id, 'dismiss')}
                className="ui-btn ui-btn-ghost"
              >
                忽略
              </button>
              {activeConflict.can_resolve && (
                <>
                  <button
                    type="button"
                    disabled={resolving}
                    onClick={() => void resolveConflict(activeConflict.id, 'keep_local')}
                    className="ui-btn"
                  >
                    采用本机版本
                  </button>
                  <button
                    type="button"
                    disabled={resolving}
                    onClick={() => void resolveConflict(activeConflict.id, 'use_remote')}
                    className="ui-btn ui-btn-primary"
                  >
                    采用远端版本
                  </button>
                </>
              )}
            </>
          ) : undefined
        }
      >
        {activeConflict && (
          <div className="grid grid-cols-1 gap-3 text-[12px] sm:grid-cols-2">
            <div className="rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="mb-1.5 font-medium text-ink">
                本机版本 {activeConflict.local_deleted ? '（已删除）' : ''}
              </div>
              <pre className="max-h-60 overflow-auto font-mono text-[11px] text-body">
                {activeConflict.local_preview ? JSON.stringify(activeConflict.local_preview, null, 2) : '（无内容）'}
              </pre>
            </div>
            <div className="rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="mb-1.5 font-medium text-ink">
                远端版本{activeConflict.remote_device_name ? `（${activeConflict.remote_device_name}）` : ''}
                {activeConflict.remote_deleted ? '（已删除）' : ''}
              </div>
              <pre className="max-h-60 overflow-auto font-mono text-[11px] text-body">
                {activeConflict.remote_preview ? JSON.stringify(activeConflict.remote_preview, null, 2) : '（无内容）'}
              </pre>
            </div>
          </div>
        )}
      </Dialog>

      {/* Snapshot Rollback Confirm Dialog */}
      <Dialog
        open={!!confirmSnap}
        title={`回滚「${confirmSnap ? moduleLabels[confirmSnap.module] || confirmSnap.module : ''}」到历史快照`}
        description="执行回滚前会自动在本地留存当前状态的预备份。"
        onClose={() => setConfirmSnap(null)}
        footer={
          <>
            <button type="button" onClick={() => setConfirmSnap(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={() => void doRestoreSnapshot()} className="ui-btn ui-btn-primary">
              {restoring && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              确认回滚
            </button>
          </>
        }
      >
        {confirmSnap && (
          <div className="space-y-1.5 text-[13px] text-body">
            <div>快照时间：{formatTime(confirmSnap.created_at)}</div>
            <div className="font-mono text-[12px] text-muted">对象路径：{confirmSnap.key}</div>
            <div>大小：{formatBytes(confirmSnap.size)}</div>
          </div>
        )}
      </Dialog>

      {/* Selective Backup Restore Dialog */}
      <Dialog
        open={!!restoreBackup}
        title="从整机加密备份按模块恢复"
        description="勾选需要恢复到本机的模块；未勾选的模块保持本机现状不变。"
        onClose={() => setRestoreBackup(null)}
        footer={
          <>
            <button type="button" onClick={() => setRestoreBackup(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={() => void doRestoreBackup()} className="ui-btn ui-btn-primary">
              {restoring && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              开始恢复所选模块
            </button>
          </>
        }
      >
        {restoreBackup && (
          <div className="space-y-3 text-[13px]">
            <div className="rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] text-muted">
              来源设备：<span className="font-medium text-ink">{restoreBackup.device_name || restoreBackup.device_id}</span> · 备份时间：{formatTime(restoreBackup.created_at)}
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {(restoreBackup.modules || modules.map((m) => m.id)).map((m) => (
                <label
                  key={m}
                  className="flex cursor-pointer items-center gap-2.5 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[13px] text-ink"
                >
                  <input
                    type="checkbox"
                    checked={!!restoreMods[m]}
                    onChange={(e) => setRestoreMods({ ...restoreMods, [m]: e.target.checked })}
                  />
                  <span>{moduleLabels[m] || m}</span>
                </label>
              ))}
            </div>
          </div>
        )}
      </Dialog>
    </div>
  )
}
