import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cloud,
  ExternalLink,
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
import { shellApi as api } from './services/host'
import { SyncConflictDialog, type SyncConflictView } from './SyncConflictDialog'

/*
 * 设置 › 同步与备份 (kernel syncer: /api/sync/*): status and cloud usage, the conflict center,
 * the private bucket and end-to-end passphrase, module selection, quota and retention, and the
 * restore center (module snapshots, whole-device backups). A distribution describes its modules
 * (moduleCopy), adds per-module controls (renderModuleExtra) and notices (alerts), opens conflict
 * copies (onOpenConflictCopy) and adjusts the wording (copy).
 */

export type { SyncConflictView } from './SyncConflictDialog'

export interface SyncModuleMeta {
  id: string
  title: string
  order: number
  priority?: number
  default_enabled?: boolean
  per_machine?: boolean
  blob_channel?: boolean
}

export interface SyncSettings {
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

export interface SyncUsageReport {
  total_bytes: number
  quota_bytes: number
  percent: number
  warning: boolean
  quota_blocked: boolean
  object_count: number
  by_module: Record<string, number>
  by_backup: Record<string, number>
}

export interface ModuleSyncStatus {
  module: string
  enabled: boolean
  pending_count: number
  last_sync_at?: string
  last_error?: string
  pulled: number
  pushed: number
}

export interface SyncStatus {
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

export interface SyncSnapshotInfo {
  key: string
  module: string
  device_id: string
  created_at: string
  size: number
}

export interface SyncBackupInfo {
  key: string
  device_id: string
  device_name?: string
  created_at: string
  size: number
  modules?: string[]
  include_credentials?: boolean
}

/** What a sync module covers, in the distribution's words. */
export interface SyncModuleCopy {
  key: string
  title: string
  /** What syncs. */
  include: string
  /** What stays on this device. */
  exclude: string
}

/** Wording a distribution may replace (its storage provider, its product name, its credentials). */
export interface SyncPaneCopy {
  /** Cloud usage label in the status card (default 云端空间). */
  spaceLabel: string
  /** Heading of the quota card (default 空间配额与保留策略). */
  quotaTitle: string
  quotaBlocked: (quotaMb: number) => string
  quotaWarning: (percent: string) => string
  storageTitle: string
  storageDescription: string
  passphraseNote: string
  bucketPlaceholder: string
  prefixPlaceholder: string
  deviceNamePlaceholder: string
  modulesTitle: string
  modulesHint: string
  credentialsDescription: string
  restoreNeedsSetup: string
  snapshotRestoreHint: string
}

const DEFAULT_COPY: SyncPaneCopy = {
  spaceLabel: '云端空间',
  quotaTitle: '空间配额与保留策略',
  quotaBlocked: (mb) => `云端同步空间已触达配额上限 (${mb} MB) 并触发熔断暂停上传，请点击「清理旧版本」或调高配额。`,
  quotaWarning: (pct) => `云端空间占用已达 ${pct}%，建议点击「清理旧版本」释放旧快照与增量日志。`,
  storageTitle: '私有云端存储与端到端加密',
  storageDescription: '强制私有桶与独立 API Token，所有同步与备份载荷在本地加密后上传。',
  passphraseNote: '同步口令绝不上传云端，仅用本机主密钥加密存放；所有设备必须输入相同口令，遗忘将无法恢复云端密文。',
  bucketPlaceholder: 'private-sync',
  prefixPlaceholder: 'workbench-sync',
  deviceNamePlaceholder: 'MacBook-公司',
  modulesTitle: '选择要同步的模块',
  modulesHint: '取消勾选任一模块仅停止同步，绝不删除本机已有数据或云端历史快照。',
  credentialsDescription: '开启后，各模块的密码、私钥、API Key 与令牌等敏感字段将经同步口令本地加密后上传；关闭时绝不上传任何密码、私钥或令牌。',
  restoreNeedsSetup: '请先完成上方云端存储与同步口令配置。',
  snapshotRestoreHint: '执行回滚前，会自动在本地目录保存一份当前状态的预备份，防止误操作。',
}

export interface SyncSettingsPaneProps {
  open: boolean
  /** Live events; the pane reloads on sync.status / sync.conflict / sync.pending (and sync.<module>_pending). */
  events?: LiveEventClient
  /** 'conflicts' scrolls to the conflict center. */
  focusRef?: string
  onFocusHandled?: () => void
  onNotify: (msg: string, isError?: boolean) => void
  /** Copy for each sync module (title, what syncs, what stays local); also the module list when the server lists none. */
  moduleCopy?: SyncModuleCopy[]
  /** Extra controls under a module row while it is checked (apply modes, file overviews…). */
  renderModuleExtra?: (moduleId: string, ctx: { cfg: SyncSettings; setCfg: (next: SyncSettings) => void }) => ReactNode
  /** Notices above the conflict center (e.g. remote changes waiting for a preview). */
  alerts?: ReactNode
  /** Conflict entity types the conflict center leaves out (shown by alerts instead). */
  hideConflictTypes?: string[]
  /** Opens the copy a conflict kept (copy_id); adds 副本 buttons. */
  onOpenConflictCopy?: (copyId: string) => void
  /** Label of the conflict dialog's copy button. */
  conflictCopyLabel?: string
  copy?: Partial<SyncPaneCopy>
}

const PROVIDERS = [
  { id: 'r2', label: 'Cloudflare R2（推荐）', region: 'auto', pathStyle: true, hint: 'https://<account_id>.r2.cloudflarestorage.com（免费 10 GB，私有桶）' },
  { id: 's3', label: 'AWS S3', region: 'us-east-1', pathStyle: false, hint: 'https://s3.us-east-1.amazonaws.com' },
  { id: 'cos', label: '腾讯云 COS', region: 'ap-shanghai', pathStyle: false, hint: 'https://cos.ap-shanghai.myqcloud.com' },
  { id: 'oss', label: '阿里云 OSS', region: 'cn-hangzhou', pathStyle: false, hint: 'https://oss-cn-hangzhou.aliyuncs.com' },
  { id: 'minio', label: '自建 MinIO', region: 'us-east-1', pathStyle: true, hint: 'https://minio.example.com' },
  { id: 'custom', label: '自定义 S3 兼容', region: 'auto', pathStyle: true, hint: '任何支持 S3 Signature V4 的私有对象存储' },
]

/** Live events after which the pane reloads. */
function isSyncEvent(type?: string): boolean {
  return type === 'sync.status' || type === 'sync.conflict' || type === 'sync.pending' || (!!type && type.startsWith('sync.') && type.endsWith('_pending'))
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

export function SyncSettingsPane({
  open,
  events,
  focusRef,
  onFocusHandled,
  onNotify,
  moduleCopy,
  renderModuleExtra,
  alerts,
  hideConflictTypes,
  onOpenConflictCopy,
  conflictCopyLabel,
  copy: copyOverride,
}: SyncSettingsPaneProps) {
  const copy = useMemo(() => ({ ...DEFAULT_COPY, ...copyOverride }), [copyOverride])
  const alertsRef = useRef<HTMLDivElement | null>(null)
  const [cfg, setCfg] = useState<SyncSettings | null>(null)
  const [serverModules, setServerModules] = useState<SyncModuleMeta[]>([])
  const [status, setStatus] = useState<SyncStatus | null>(null)
  const [conflicts, setConflicts] = useState<SyncConflictView[]>([])

  const [secretInput, setSecretInput] = useState('')
  const [passInput, setPassInput] = useState('')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [backingUp, setBackingUp] = useState(false)
  const [gcing, setGcing] = useState(false)
  const [usageOpen, setUsageOpen] = useState(false)

  // Restore center state
  const [restoreTab, setRestoreTab] = useState<'snapshots' | 'backups'>('snapshots')
  const [snapModule, setSnapModule] = useState<string>(moduleCopy?.[0]?.key || '')
  const [snapshots, setSnapshots] = useState<SyncSnapshotInfo[]>([])
  const [backups, setBackups] = useState<SyncBackupInfo[]>([])
  const [loadingRestore, setLoadingRestore] = useState(false)
  const [confirmSnap, setConfirmSnap] = useState<SyncSnapshotInfo | null>(null)
  const [restoreBackup, setRestoreBackup] = useState<SyncBackupInfo | null>(null)
  const [restoreMods, setRestoreMods] = useState<Record<string, boolean>>({})
  const [restoring, setRestoring] = useState(false)
  const [showAllConflicts, setShowAllConflicts] = useState(false)
  const [activeConflict, setActiveConflict] = useState<SyncConflictView | null>(null)

  const copyByKey = useMemo(() => new Map((moduleCopy || []).map((m) => [m.key, m])), [moduleCopy])
  const effectiveModules = useMemo(() => {
    if (serverModules.length === 0) {
      return (moduleCopy || []).map((m) => ({ key: m.key, title: m.title, include: m.include, exclude: m.exclude, perMachine: false, described: true }))
    }
    return serverModules.map((sm) => {
      const c = copyByKey.get(sm.id)
      return {
        key: sm.id,
        title: c?.title || sm.title || sm.id,
        include: c?.include || '',
        exclude: c?.exclude || '',
        perMachine: !!sm.per_machine,
        described: !!c,
      }
    })
  }, [serverModules, moduleCopy, copyByKey])

  const moduleLabels = useMemo(() => {
    const labels: Record<string, string> = Object.fromEntries((moduleCopy || []).map((m) => [m.key, m.title]))
    for (const m of effectiveModules) {
      labels[m.key] = m.title
    }
    return labels
  }, [effectiveModules])

  const loadAll = useCallback(async (refreshUsage = false) => {
    setLoading(true)
    try {
      const [modsRes, s, st, cf] = await Promise.all([
        api<{ modules: SyncModuleMeta[] }>('/api/sync/modules').catch(() => ({ modules: [] })),
        api<SyncSettings>('/api/sync/settings'),
        api<SyncStatus>(`/api/sync/status${refreshUsage ? '?refresh=1' : ''}`),
        api<{ conflicts: SyncConflictView[] }>(`/api/sync/conflicts${showAllConflicts ? '?all=1' : ''}`).catch(() => ({ conflicts: [] as SyncConflictView[] })),
      ])
      const modList = modsRes.modules || []
      setServerModules(modList)
      if (modList.length > 0) {
        setSnapModule((prev) => (modList.some((m) => m.id === prev) ? prev : modList[0].id))
      }
      setCfg(s)
      setStatus(st)
      setConflicts(cf.conflicts || [])
    } catch (e: any) {
      onNotify(e.message || '读取同步配置失败', true)
    } finally {
      setLoading(false)
    }
  }, [onNotify, showAllConflicts])

  useEffect(() => {
    if (!open) return
    setSecretInput('')
    setPassInput('')
    loadAll(false)
  }, [open, loadAll])

  useEffect(() => {
    if (!open || focusRef !== 'conflicts' || loading || cfg === null) return
    alertsRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
    onFocusHandled?.()
  }, [open, focusRef, loading, cfg, onFocusHandled])

  useEffect(() => {
    if (!open || !events) return
    return events.subscribe((ev) => {
      if (isSyncEvent(ev.type)) void loadAll(false)
    })
  }, [open, events, loadAll])

  const loadRestoreList = useCallback(async () => {
    if (!status?.configured) return
    if (restoreTab === 'snapshots' && !snapModule) return
    setLoadingRestore(true)
    try {
      if (restoreTab === 'snapshots') {
        const r = await api<{ snapshots: SyncSnapshotInfo[] }>(`/api/sync/snapshots?module=${encodeURIComponent(snapModule)}`)
        setSnapshots(r.snapshots || [])
      } else {
        const r = await api<{ backups: SyncBackupInfo[] }>('/api/sync/backups')
        setBackups(r.backups || [])
      }
    } catch (e: any) {
      onNotify(e.message || '加载云端列表失败', true)
    } finally {
      setLoadingRestore(false)
    }
  }, [restoreTab, snapModule, status?.configured, onNotify])

  useEffect(() => {
    if (open && status?.configured) {
      loadRestoreList()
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
      const saved = await api<SyncSettings>('/api/sync/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
      setCfg(saved)
      setSecretInput('')
      setPassInput('')
      onNotify('同步与备份配置已保存')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const testConnection = async () => {
    if (!cfg) return
    setTesting(true)
    try {
      const res = await api<{ ok: boolean; objects: number; meta_exists: boolean; passphrase: string }>('/api/sync/test', {
        method: 'POST',
        body: JSON.stringify({
          ...cfg,
          secret_key: secretInput.trim() || undefined,
          passphrase: passInput.trim() || undefined,
        }),
      })
      onNotify(
        res.meta_exists
          ? `连接成功（桶内 ${res.objects} 个对象，加密口令${res.passphrase === 'verified' ? '已验证通过' : '待验证'}）`
          : `连接成功（新桶，共 ${res.objects} 个对象，可点击初始化口令）`,
      )
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setTesting(false)
    }
  }

  const initPassphrase = async (rotate = false) => {
    if (!cfg) return
    setTesting(true)
    try {
      await saveSettings()
      const res = await api<{ created?: boolean; rotated?: boolean; key_epoch: number }>('/api/sync/init-passphrase', {
        method: 'POST',
        body: JSON.stringify({ passphrase: passInput.trim() || '', rotate }),
      })
      onNotify(
        res.rotated
          ? `已轮换同步口令（Epoch ${res.key_epoch}），其他设备需输入新口令`
          : res.created
          ? `已初始化云端加密校验头（Epoch ${res.key_epoch}）`
          : `口令校验通过，已绑定该同步桶（Epoch ${res.key_epoch}）`,
      )
      await loadAll(true)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setTesting(false)
    }
  }

  const runSync = async () => {
    setSyncing(true)
    try {
      const res = await api<{ modules: Record<string, { pulled: number; pushed: number; conflicts: number }>; warnings?: string[] }>('/api/sync/run', {
        method: 'POST',
        body: JSON.stringify({}),
      })
      let pulled = 0
      let pushed = 0
      let conf = 0
      for (const m of Object.values(res.modules || {})) {
        pulled += m.pulled || 0
        pushed += m.pushed || 0
        conf += m.conflicts || 0
      }
      onNotify(`同步完成：拉取 ${pulled} 项，推送 ${pushed} 项${conf > 0 ? `，发现 ${conf} 项冲突` : ''}`)
      if (res.warnings?.length) onNotify(res.warnings[0], true)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSyncing(false)
    }
  }

  const createBackup = async () => {
    setBackingUp(true)
    try {
      const res = await api<{ skipped?: boolean; reason?: string; size?: number }>('/api/sync/backups', {
        method: 'POST',
        body: JSON.stringify({ force: false }),
      })
      if (res.skipped) {
        onNotify(res.reason || '数据无变化，跳过重复备份')
      } else {
        onNotify(`整机加密备份已上传（${formatBytes(res.size || 0)}）`)
      }
      await loadAll(true)
      if (restoreTab === 'backups') loadRestoreList()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBackingUp(false)
    }
  }

  const runGC = async () => {
    setGcing(true)
    try {
      const res = await api<{ deleted_logs: number; deleted_snapshots: number; deleted_backups: number; freed_bytes: number }>('/api/sync/gc', {
        method: 'POST',
      })
      onNotify(
        `空间清理完成：删除 ${res.deleted_logs} 份旧日志、${res.deleted_snapshots} 份旧快照、${res.deleted_backups} 份旧备份，释放 ${formatBytes(res.freed_bytes)}`,
      )
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setGcing(false)
    }
  }

  const resolveConflict = async (id: string) => {
    try {
      await api(`/api/sync/conflicts/${encodeURIComponent(id)}/resolve`, { method: 'POST', body: JSON.stringify({ action: 'dismiss' }) })
      onNotify('已标记冲突处理完成')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const doRestoreSnapshot = async () => {
    if (!confirmSnap) return
    setRestoring(true)
    try {
      const res = await api<{ restored: number; warnings?: string[] }>('/api/sync/snapshots/restore', {
        method: 'POST',
        body: JSON.stringify({ module: confirmSnap.module, key: confirmSnap.key }),
      })
      onNotify(`已回滚「${moduleLabels[confirmSnap.module] || confirmSnap.module}」（恢复 ${res.restored} 项，已在本地留存预备份）`)
      setConfirmSnap(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setRestoring(false)
    }
  }

  const openBackupRestore = (b: SyncBackupInfo) => {
    setRestoreBackup(b)
    const init: Record<string, boolean> = {}
    for (const m of b.modules || effectiveModules.map((x) => x.key)) {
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
      await api('/api/sync/backups/restore', {
        method: 'POST',
        body: JSON.stringify({ key: restoreBackup.key, modules: selected }),
      })
      onNotify(`已从设备备份按模块恢复 ${selected.length} 个模块（已在本地自动预备份）`)
      setRestoreBackup(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setRestoring(false)
    }
  }

  if (loading && !cfg) {
    return (
      <div className="flex items-center justify-center gap-2 py-12 text-[13px] text-muted">
        <Loader2 className="h-4 w-4 animate-spin" /> 正在加载同步与备份配置…
      </div>
    )
  }
  if (!cfg) return null

  const usage = status?.usage
  const pct = usage?.percent ?? 0
  const modStatusMap = Object.fromEntries((status?.modules || []).map((m) => [m.module, m]))
  const providerMeta = PROVIDERS.find((p) => p.id === cfg.provider) || PROVIDERS[0]
  const noteConflicts = hideConflictTypes?.length ? conflicts.filter((c) => !hideConflictTypes.includes(c.entity_type)) : conflicts

  return (
    <div className="space-y-4 text-xs">
      {/* 1. Status & R2 Quota Card */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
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
            <button
              type="button"
              disabled={!status?.configured || syncing}
              onClick={runSync}
              className="ui-btn ui-btn-primary"
            >
              {syncing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              立即同步
            </button>
            <button
              type="button"
              disabled={!status?.configured || backingUp}
              onClick={createBackup}
              className="ui-btn"
            >
              {backingUp ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Archive className="h-3.5 w-3.5" />}
              立即备份
            </button>
            <button
              type="button"
              disabled={!status?.configured || gcing}
              onClick={runGC}
              className="ui-btn"
            >
              {gcing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              清理旧版本
            </button>
            <button
              type="button"
              onClick={() => setShowAllConflicts((v) => !v)}
              className="ui-btn"
            >
              <AlertTriangle className="h-3.5 w-3.5" />
              {showAllConflicts ? '收起冲突记录' : `冲突记录${status?.open_conflicts ? ` (${status.open_conflicts})` : ''}`}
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
              setUsageOpen((v) => !v)
              if (!usageOpen && status?.configured) loadAll(true)
            }}
            className="inline-flex items-center gap-1 text-primary hover:underline"
          >
            <HardDrive className="h-3.5 w-3.5" />
            {copy.spaceLabel}：{formatBytes(usage?.total_bytes || 0)} / {cfg.quota_mb} MB ({pct.toFixed(1)}%)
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
              ? copy.quotaBlocked(cfg.quota_mb)
              : copy.quotaWarning(pct.toFixed(1))}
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

      {/* Distribution notices (pending previews…) & Conflict Center */}
      {alerts}
      {(noteConflicts.length > 0 || showAllConflicts) && (
        <div ref={alertsRef} className="space-y-2">
          {(noteConflicts.length > 0 || showAllConflicts) && (
            <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <AlertTriangle className="h-4 w-4 text-tone-warn" />
                  <span className="text-[13px] font-semibold text-ink">同步冲突中心</span>
                  {(status?.open_conflicts || 0) > 0 && (
                    <Pill tone="warn">{status?.open_conflicts} 项待处理</Pill>
                  )}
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
              {noteConflicts.length === 0 ? (
                <div className="rounded-lg border border-hairline-soft bg-canvas py-5 text-center text-[12px] text-muted">
                  暂无冲突记录
                </div>
              ) : (
                <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                  {noteConflicts.map((c) => (
                    <div key={c.id} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Pill tone="neutral">{moduleLabels[c.module] || c.module}</Pill>
                          {c.kind === 'delete_vs_edit' && <Pill tone="warn">删除 vs 编辑</Pill>}
                          {c.kind === 'note_copy' && <Pill tone="warn">正文副本</Pill>}
                          {c.kind === 'field_conflict' && <Pill tone="info">字段合并</Pill>}
                          {c.resolved ? (
                            <Pill tone="ok">已处理</Pill>
                          ) : (
                            <Pill tone={c.winner === 'local' ? 'info' : 'neutral'}>
                              当前生效：{c.winner === 'local' ? '本机' : c.winner === 'remote' ? '远端' : '合并'}
                            </Pill>
                          )}
                          <span className="text-[11px] text-muted">{formatTime(c.created_at)}</span>
                        </div>
                        <div className="text-[12px] text-ink">{c.summary}</div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <button type="button" onClick={() => setActiveConflict(c)} className="ui-btn ui-btn-primary">
                          {c.resolved ? '查看详情' : '对比并处理'}
                        </button>
                        {c.copy_id && onOpenConflictCopy && (
                          <button type="button" onClick={() => onOpenConflictCopy(c.copy_id!)} className="ui-btn">
                            <ExternalLink className="h-3 w-3" /> 副本
                          </button>
                        )}
                        {!c.resolved && (
                          <button type="button" onClick={() => resolveConflict(c.id)} className="ui-btn ui-btn-ghost">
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
        </div>
      )}

      {/* 2. Independent R2 / S3 Storage + E2EE Passphrase */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Shield className="h-4 w-4 text-tone-ok" />
              {copy.storageTitle}
            </div>
            <div className="mt-0.5 text-[12px] text-muted">{copy.storageDescription}</div>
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
              placeholder={copy.bucketPlaceholder}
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
                placeholder={copy.prefixPlaceholder}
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
          <Field
            label="Secret Access Key"
            hint={cfg.has_secret ? '已加密保存在本机，留空保持不变' : '请填写私有桶 API Secret'}
          >
            <input
              type="password"
              value={secretInput}
              onChange={(e) => setSecretInput(e.target.value)}
              placeholder={cfg.has_secret ? '••••••••（留空不变）' : ''}
              className="ui-input font-mono"
            />
          </Field>
        </div>

        <div className="rounded-lg border border-hairline-soft bg-canvas p-3 space-y-2.5">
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
              className="ui-input min-w-[220px] flex-1"
            />
            <button type="button" disabled={testing} onClick={() => initPassphrase(false)} className="ui-btn">
              <CheckCircle2 className="h-3.5 w-3.5" /> 初始化 / 校验口令
            </button>
            {cfg.key_epoch > 0 && passInput.trim().length >= 6 && (
              <button type="button" disabled={testing} onClick={() => initPassphrase(true)} className="ui-btn text-tone-warn">
                轮换口令
              </button>
            )}
          </div>
          <div className="text-[11px] text-muted">
            {copy.passphraseNote}
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 pt-1 sm:grid-cols-3">
          <Field label="本机设备名">
            <input
              value={cfg.device_name}
              onChange={(e) => setCfg({ ...cfg, device_name: e.target.value })}
              placeholder={copy.deviceNamePlaceholder}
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
            <Switch
              label="自动后台同步"
              checked={cfg.enabled}
              onChange={(v) => setCfg({ ...cfg, enabled: v })}
            />
          </div>
        </div>
      </div>

      {/* 3. Manual Module Selection & Credentials Switch */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="mb-1 flex items-center justify-between">
          <div>
            <div className="text-[13px] font-semibold text-ink">{copy.modulesTitle}</div>
            <div className="text-[12px] text-muted">{copy.modulesHint}</div>
          </div>
        </div>

        <div className="divide-y divide-hairline-soft">
          {effectiveModules.length === 0 && <div className="py-4 text-center text-[12px] text-muted">当前无已注册同步模块</div>}
          {effectiveModules.map((m) => {
            const ms = modStatusMap[m.key]
            const checked = !!cfg.modules[m.key]
            return (
              <SettingRow
                key={m.key}
                title={
                  <div className="flex flex-wrap items-center gap-2">
                    <span>{m.title}</span>
                    {!m.described && <span className="font-mono text-[11px] text-muted">({m.key})</span>}
                    {!m.described && m.perMachine && <Pill tone="neutral">本机相关</Pill>}
                    {ms?.pending_count ? <Pill tone="info">待推送 {ms.pending_count}</Pill> : null}
                    {ms?.last_error ? <Pill tone="error">异常</Pill> : null}
                  </div>
                }
                description={
                  <div className="space-y-0.5">
                    {m.include ? (
                      <>
                        <div>同步：{m.include}</div>
                        {m.exclude && <div className="text-[11px] text-muted-soft">排除：{m.exclude}</div>}
                      </>
                    ) : (
                      <div>{ms?.last_error ? `最近同步异常：${ms.last_error}` : m.perMachine ? '本机相关配置模块，按需启用' : '增量加密同步，支持历史快照与整机恢复'}</div>
                    )}
                    {checked && renderModuleExtra?.(m.key, { cfg, setCfg })}
                  </div>
                }
              >
                <Switch
                  label={`同步${m.title}`}
                  checked={checked}
                  onChange={(v) => setCfg({ ...cfg, modules: { ...cfg.modules, [m.key]: v } })}
                />
              </SettingRow>
            )
          })}

          <SettingRow
            title={
              <div className="flex items-center gap-1.5 text-ink">
                <KeyRound className="h-3.5 w-3.5 text-tone-warn" />
                <span>凭据加密同步</span>
                <Pill tone={cfg.sync_credentials ? 'warn' : 'neutral'}>
                  {cfg.sync_credentials ? '已开启 E2EE 凭据同步' : '仅同步非敏感结构'}
                </Pill>
              </div>
            }
            description={copy.credentialsDescription}
          >
            <Switch
              label="凭据加密同步"
              checked={cfg.sync_credentials}
              onChange={(v) => setCfg({ ...cfg, sync_credentials: v })}
            />
          </SettingRow>
        </div>
      </div>

      {/* 4. Space Control & Restore Center */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-4">
        <div className="text-[13px] font-semibold text-ink">{copy.quotaTitle}</div>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
          <Field label="空间配额 (MB)" hint="80% 告警 / 100% 熔断">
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
          <Field label="每日快照保留">
            <input
              type="number"
              min={1}
              max={90}
              value={cfg.snapshot_daily_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_daily_keep: Number(e.target.value) || 7 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每周快照保留">
            <input
              type="number"
              min={0}
              max={52}
              value={cfg.snapshot_weekly_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_weekly_keep: Number(e.target.value) || 4 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每设备备份上限">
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
          <button type="button" disabled={saving} onClick={() => saveSettings()} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存同步与空间配置
          </button>
        </div>
      </div>

      {/* Restore Center */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
            <History className="h-4 w-4 text-primary" />
            恢复中心
          </div>
          <div className="flex max-w-full flex-wrap items-center gap-2">
            <Segmented<'snapshots' | 'backups'>
              value={restoreTab}
              onChange={setRestoreTab}
              options={[
                { value: 'snapshots', label: '模块时间点回滚' },
                { value: 'backups', label: '整机备份恢复' },
              ]}
            />
            <button type="button" disabled={!status?.configured || loadingRestore} onClick={loadRestoreList} className="ui-btn">
              {loadingRestore ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            </button>
          </div>
        </div>

        {!status?.configured ? (
          <div className="py-4 text-center text-[12px] text-muted">{copy.restoreNeedsSetup}</div>
        ) : restoreTab === 'snapshots' ? (
          <div className="space-y-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[12px] text-muted">选择模块：</span>
              <select value={snapModule} onChange={(e) => setSnapModule(e.target.value)} className="ui-select w-full sm:w-48">
                {effectiveModules.map((m) => (
                  <option key={m.key} value={m.key}>
                    {m.title}
                  </option>
                ))}
              </select>
            </div>
            {snapshots.length === 0 ? (
              <div className="rounded-lg border border-hairline-soft bg-canvas py-6 text-center text-[12px] text-muted">
                该模块暂无云端历史快照
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                {snapshots.map((sn) => (
                  <div key={sn.key} className="flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-2.5">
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
        ) : (
          <div className="space-y-2.5">
            {backups.length === 0 ? (
              <div className="rounded-lg border border-hairline-soft bg-canvas py-6 text-center text-[12px] text-muted">
                云端暂无设备整机备份，可点击顶部「立即备份」创建首份加密备份
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                {backups.map((b) => (
                  <div key={b.key} className="flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-2.5">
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
        )}
      </div>

      {/* Snapshot Rollback Confirm Dialog */}
      <Dialog
        open={!!confirmSnap}
        title={`回滚「${confirmSnap ? moduleLabels[confirmSnap.module] || confirmSnap.module : ''}」到历史快照`}
        description={copy.snapshotRestoreHint}
        onClose={() => setConfirmSnap(null)}
        footer={
          <>
            <button type="button" onClick={() => setConfirmSnap(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={doRestoreSnapshot} className="ui-btn ui-btn-primary">
              {restoring && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              确认回滚
            </button>
          </>
        }
      >
        {confirmSnap && (
          <div className="space-y-2 text-[13px] text-body">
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
        description="勾选需要恢复到本机的模块；未勾选的模块保持本机现状不变。恢复前会自动留存一份本地预备份。"
        onClose={() => setRestoreBackup(null)}
        footer={
          <>
            <button type="button" onClick={() => setRestoreBackup(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={doRestoreBackup} className="ui-btn ui-btn-primary">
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
              {(restoreBackup.modules || effectiveModules.map((x) => x.key)).map((m) => (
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

      <SyncConflictDialog
        conflict={activeConflict}
        moduleLabel={activeConflict ? moduleLabels[activeConflict.module] || activeConflict.module : ''}
        onClose={() => setActiveConflict(null)}
        onResolved={(msg) => {
          onNotify(msg)
          void loadAll(false)
        }}
        onError={(msg) => onNotify(msg, true)}
        onOpenCopy={
          onOpenConflictCopy &&
          ((copyId) => {
            setActiveConflict(null)
            onOpenConflictCopy(copyId)
          })
        }
        copyLabel={conflictCopyLabel}
      />
    </div>
  )
}
