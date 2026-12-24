import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AlertTriangle, ArrowUpCircle, Check, FileArchive, Github, Loader2, Play, RotateCw, ScrollText, ShieldCheck, Square, Upload } from 'lucide-react'
import { Pill, Tag } from '@workbench/ui'
import type { UIKitTone as Tone } from '@workbench/ui'
import { api, formatTime } from './host'
import { putConnector, refreshConnectors } from './store'
import type { DynamicConnectorInfo, ManagedConnectorInfo, ManagedProcessInfo } from './types'

/*
 * 扩展中心 · 托管型外部连接器（workbench-managed-v1）.
 *
 * Install a connector package from a GitHub release or a local .zip / .tar.gz, review the offline
 * manifest (identity, digest, permissions, how it will run) and confirm; the panel's main process
 * then runs the program itself (Unix socket or loopback port, a fresh token per launch, restarted
 * after crashes, stopped with the panel). Nothing is downloaded, unpacked into place or started
 * before the confirmation.
 */

const enc = encodeURIComponent
type Notify = (msg: string, isError?: boolean) => void

interface PreviewManifest {
  id: string
  name: string
  version: string
  description?: string
  author?: string
  homepage?: string
  permissions: string[]
  host_permissions: string[]
  runtime: { bin: string; transports: string[]; preferred_transport: string; args?: string[] }
}

interface ManagedPreview {
  token: string
  source: 'github' | 'local_archive'
  manifest: PreviewManifest
  repo?: string
  tag?: string
  asset?: string
  sha256?: string
  sha256_source?: string
  size?: number
  bin: string
  platform: string
  transport?: string
  suggested_id: string
  id_conflict?: string
  existing_id?: string
  current_version?: string
  perm_labels: Record<string, string>
  steps: string[]
  allowed: boolean
}

interface InstallResult {
  connector: DynamicConnectorInfo
  note: string
  logs: string[]
}

const ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/

function Box({ title, children, tone }: { title?: ReactNode; children: ReactNode; tone?: 'warn' | 'error' }) {
  const toneCls = tone === 'warn' ? 'bg-tone-warn-soft text-tone-warn' : tone === 'error' ? 'bg-tone-error-soft text-tone-error' : 'bg-surface-sunken'
  return (
    <div className={`rounded-lg border border-hairline p-3 ${toneCls}`}>
      {title && <div className="mb-2 text-[12px] font-semibold text-ink">{title}</div>}
      {children}
    </div>
  )
}

function Err({ msg }: { msg: string }) {
  if (!msg) return null
  return (
    <div className="flex items-start gap-2 rounded-lg border border-hairline bg-tone-error-soft px-3 py-2 text-tone-error">
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
      <span className="whitespace-pre-wrap break-words">{msg}</span>
    </div>
  )
}

function formatSize(n?: number) {
  if (!n) return ''
  return n > 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`
}

const PROC_META: Record<ManagedProcessInfo['state'], { label: string; tone: Tone }> = {
  starting: { label: '启动中', tone: 'info' },
  running: { label: '运行中', tone: 'ok' },
  backoff: { label: '等待重启', tone: 'warn' },
  crashed: { label: '已熔断', tone: 'error' },
  stopped: { label: '已停止', tone: 'neutral' },
}

export function ManagedProcessPill({ p }: { p?: ManagedProcessInfo }) {
  if (!p) return <Pill tone="neutral">未安装</Pill>
  const m = PROC_META[p.state] || PROC_META.stopped
  return <Pill tone={m.tone}>{m.label}</Pill>
}

// ---------------------------------------------------------------- install wizard

/**
 * Installs a managed connector: from GitHub (`source="github"`) or a local archive
 * (`source="archive"`). With `existing`, it installs a registration synced from another device
 * on this one, or upgrades this device's install (rolled back when the new version fails).
 */
export function ManagedInstallWizard({
  source,
  existing,
  autoStage,
  onDone,
  onCancel,
  onNotify,
}: {
  source: 'github' | 'archive'
  existing?: DynamicConnectorInfo
  /** GitHub: read the release right away (one-click install of a synced registration). */
  autoStage?: boolean
  onDone: (id: string) => void
  onCancel?: () => void
  onNotify: Notify
}) {
  const [repo, setRepo] = useState(existing?.managed?.repo || '')
  const [tag, setTag] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [logs, setLogs] = useState<string[]>([])
  const [preview, setPreview] = useState<ManagedPreview | null>(null)
  const [grants, setGrants] = useState<Set<string>>(new Set())
  const [id, setId] = useState('')
  const fileRef = useRef<HTMLInputElement>(null)
  const staged = useRef('')

  useEffect(
    () => () => {
      // Leaving without installing: drop the staged package.
      if (staged.current) void api(`/api/connectors/managed/stage/${enc(staged.current)}`, { method: 'DELETE' }).catch(() => {})
    },
    [],
  )

  const show = (p: ManagedPreview) => {
    staged.current = p.token
    setPreview(p)
    const conflict = !!p.id_conflict && !existing
    setId(existing?.id || (conflict ? `${p.suggested_id}-local` : p.suggested_id))
    // Everything declared starts checked (already approved items stay approved either way).
    setGrants(new Set([...p.manifest.permissions, ...p.manifest.host_permissions.map((h) => 'h:' + h)]))
  }

  const stageGitHub = async (r = repo, t = tag) => {
    setBusy('stage')
    setError('')
    try {
      show(await api<ManagedPreview>('/api/connectors/managed/stage-github', { method: 'POST', body: JSON.stringify({ repo: r.trim(), tag: t.trim(), id: existing?.id }), timeoutMs: 90_000 }))
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
    }
  }

  useEffect(() => {
    if (autoStage && source === 'github' && repo) void stageGitHub(repo, '')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const stageArchive = async (file: File) => {
    setBusy('stage')
    setError('')
    try {
      const fd = new FormData()
      fd.append('file', file)
      const q = existing ? `?id=${enc(existing.id)}` : ''
      show(await api<ManagedPreview>(`/api/connectors/managed/stage-archive${q}`, { method: 'POST', body: fd, timeoutMs: 10 * 60_000 }))
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
      if (fileRef.current) fileRef.current.value = ''
    }
  }

  const install = async () => {
    if (!preview) return
    setBusy('install')
    setError('')
    setLogs([])
    const perms = [...grants].filter((x) => !x.startsWith('h:'))
    const hosts = [...grants].filter((x) => x.startsWith('h:')).map((x) => x.slice(2))
    try {
      const r = await api<InstallResult>('/api/connectors/managed/install', {
        method: 'POST',
        body: JSON.stringify({ token: preview.token, id, granted_perms: perms, granted_hosts: hosts }),
        timeoutMs: 25 * 60_000,
      })
      staged.current = ''
      setLogs(r.logs || [])
      putConnector(r.connector)
      await refreshConnectors()
      onNotify(`${r.connector.name}：${r.note}`)
      onDone(r.connector.id)
    } catch (e: any) {
      staged.current = ''
      setPreview(null)
      setError(e.message)
      await refreshConnectors().catch(() => {})
    } finally {
      setBusy('')
    }
  }

  const idError = !existing && preview ? (!ID_RE.test(id) ? 'ID 需为 2–48 位小写字母、数字或短横线' : preview.id_conflict && id === preview.suggested_id ? preview.id_conflict : '') : ''
  const upgrade = !!preview?.existing_id && !!preview.current_version

  if (!preview) {
    return (
      <div className="space-y-3 text-xs">
        {source === 'github' ? (
          <>
            <div className="text-[12px] leading-relaxed text-muted">
              读取 GitHub Release 附带的离线清单 <code className="font-mono">workbench-connector.json</code>，确认身份、摘要与权限后再下载并安装。安装后由面板主进程直接托管运行：无需自己启动程序、分配端口或配置 Token。
            </div>
            <div className="grid gap-2 sm:grid-cols-[1fr_9rem]">
              <label className="block">
                <span className="ui-label">仓库</span>
                <input
                  className="ui-input font-mono"
                  autoFocus
                  value={repo}
                  placeholder="owner/name 或 https://github.com/owner/name"
                  onChange={(e) => setRepo(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && repo.trim() && !busy && stageGitHub()}
                />
              </label>
              <label className="block">
                <span className="ui-label">版本（可选）</span>
                <input className="ui-input font-mono" value={tag} placeholder="最新" onChange={(e) => setTag(e.target.value)} />
              </label>
            </div>
            <Err msg={error} />
            <div className="flex justify-end gap-2">
              {onCancel && (
                <button type="button" className="ui-btn" onClick={onCancel}>
                  取消
                </button>
              )}
              <button type="button" className="ui-btn ui-btn-primary" disabled={!repo.trim() || !!busy} onClick={() => stageGitHub()}>
                {busy === 'stage' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Github className="h-3.5 w-3.5" />}
                读取清单
              </button>
            </div>
          </>
        ) : (
          <>
            <div className="text-[12px] leading-relaxed text-muted">
              压缩包（.zip / .tar.gz）根目录需要有 <code className="font-mono">workbench-connector.json</code>，可执行文件放在根目录（单平台）或 <code className="font-mono">bin/&lt;os&gt;_&lt;arch&gt;/</code>（多平台）。上传后先在隔离目录解压并做安全检查，确认后才会安装和启动。
            </div>
            <input ref={fileRef} type="file" accept=".zip,.tar.gz,.tgz,application/zip,application/gzip" className="hidden" onChange={(e) => e.target.files?.[0] && stageArchive(e.target.files[0])} />
            <Err msg={error} />
            <div className="flex justify-end gap-2">
              {onCancel && (
                <button type="button" className="ui-btn" onClick={onCancel}>
                  取消
                </button>
              )}
              <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy} onClick={() => fileRef.current?.click()}>
                {busy === 'stage' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
                选择压缩包
              </button>
            </div>
          </>
        )}
      </div>
    )
  }

  const m = preview.manifest
  return (
    <div className="space-y-3 text-xs" data-testid="managed-preview">
      <div>
        <div className="flex flex-wrap items-center gap-2 text-sm font-semibold text-ink">
          {m.name}
          <Tag mono>v{m.version}</Tag>
          {upgrade && <Tag>当前 v{preview.current_version}</Tag>}
          <Tag>{preview.source === 'github' ? 'GitHub Release' : '本地压缩包'}</Tag>
        </div>
        {m.description && <div className="mt-1 text-muted">{m.description}</div>}
        {m.author && <div className="mt-0.5 text-muted-soft">作者：{m.author}</div>}
      </div>

      <Box title="来源与完整性">
        <dl className="grid grid-cols-[6rem_1fr] gap-x-2 gap-y-1 text-[11.5px]">
          {preview.repo && (
            <>
              <dt className="text-muted">仓库</dt>
              <dd className="break-all font-mono">github.com/{preview.repo}{preview.tag ? ` @ ${preview.tag}` : ''}</dd>
            </>
          )}
          {preview.asset && (
            <>
              <dt className="text-muted">安装包</dt>
              <dd className="break-all font-mono">
                {preview.asset} {formatSize(preview.size)}
              </dd>
            </>
          )}
          {preview.sha256 && (
            <>
              <dt className="text-muted">sha256</dt>
              <dd className="break-all font-mono" title={preview.sha256_source}>
                {preview.sha256.slice(0, 16)}…（{preview.sha256_source}）
              </dd>
            </>
          )}
          {!preview.asset && (
            <>
              <dt className="text-muted">压缩包</dt>
              <dd>{formatSize(preview.size)}，已通过路径穿越 / 链接 / 体积检查</dd>
            </>
          )}
          <dt className="text-muted">本机平台</dt>
          <dd className="font-mono">{preview.platform}</dd>
          <dt className="text-muted">运行方式</dt>
          <dd>
            面板主进程托管 <code className="font-mono">{preview.bin}</code>，经 {preview.transport === 'unix' ? 'Unix Socket（无端口）' : '本机回环端口'} 访问
          </dd>
        </dl>
      </Box>

      {m.permissions.length + m.host_permissions.length > 0 ? (
        <Box title={<span className="flex items-center gap-1.5"><ShieldCheck className="h-3.5 w-3.5 text-primary" /> 申请的权限（批准结果会同步到其他设备）</span>}>
          <div className="space-y-1.5">
            {[...m.permissions, ...m.host_permissions.map((h) => 'h:' + h)].map((p) => (
              <label key={p} className="flex items-start gap-2">
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={grants.has(p)}
                  onChange={(e) => {
                    const next = new Set(grants)
                    if (e.target.checked) next.add(p)
                    else next.delete(p)
                    setGrants(next)
                  }}
                />
                <span>
                  <span className="font-mono text-ink">{p.startsWith('h:') ? p.slice(2) : p}</span>
                  <span className="ml-2 text-muted">{p.startsWith('h:') ? '访问这个外部地址' : preview.perm_labels[p] || ''}</span>
                </span>
              </label>
            ))}
          </div>
        </Box>
      ) : (
        <div className="text-muted">不申请任何面板权限。</div>
      )}

      {!existing && (
        <label className="block">
          <span className="ui-label">连接器 ID</span>
          <input className="ui-input font-mono" value={id} onChange={(e) => setId(e.target.value.trim())} disabled={!!preview.existing_id} />
          {idError && <span className="mt-1 block text-tone-error">{idError}</span>}
          {preview.existing_id && !preview.current_version && <span className="mt-1 block text-muted">将在本机安装已同步的登记「{preview.existing_id}」</span>}
        </label>
      )}

      <Box title="将执行的步骤">
        <ol className="list-decimal space-y-0.5 pl-4 text-[11.5px] text-muted">
          {preview.steps.map((s) => (
            <li key={s}>{s}</li>
          ))}
        </ol>
      </Box>

      {!preview.allowed && <Err msg="本机安装能力未开启（服务器模式需 DASHBORD_ALLOW_EXEC=1），无法安装托管连接器。" />}
      <Err msg={error} />
      {logs.length > 0 && <pre className="max-h-40 overflow-auto rounded-lg bg-surface-strong p-2 font-mono text-[11px]">{logs.join('\n')}</pre>}

      <div className="flex justify-end gap-2">
        <button
          type="button"
          className="ui-btn"
          disabled={busy === 'install'}
          onClick={() => {
            if (staged.current) void api(`/api/connectors/managed/stage/${enc(staged.current)}`, { method: 'DELETE' }).catch(() => {})
            staged.current = ''
            setPreview(null)
          }}
        >
          返回
        </button>
        <button type="button" className="ui-btn ui-btn-primary" data-testid="managed-confirm" disabled={!!busy || !!idError || !preview.allowed} onClick={install}>
          {busy === 'install' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
          {upgrade ? `升级到 v${m.version}` : '确认安装并启动'}
        </button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- runtime panel

interface ManagedInfo {
  managed: ManagedConnectorInfo | null
  logs: string[]
}

/** This device's managed install: process state, start / stop / restart, upgrade and live log. */
export function ManagedRuntimePanel({ c, onNotify }: { c: DynamicConnectorInfo; onNotify: Notify }) {
  const [info, setInfo] = useState<ManagedInfo | null>(null)
  const [busy, setBusy] = useState('')
  const [showLogs, setShowLogs] = useState(false)
  const [upgrade, setUpgrade] = useState<'github' | 'archive' | null>(null)
  const logRef = useRef<HTMLPreElement>(null)
  const mv = info?.managed || c.managed
  const p = mv?.process
  const live = showLogs || p?.state === 'starting' || p?.state === 'backoff'

  const load = async () => {
    try {
      setInfo(await api<ManagedInfo>(`/api/connectors/dynamic/${enc(c.id)}/managed?lines=300`))
    } catch {
      /* the list refresh shows the error */
    }
  }
  useEffect(() => {
    void load()
    if (!live) return
    const t = window.setInterval(load, 2000)
    return () => window.clearInterval(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.id, c.updated_at, c.status.state, live])
  useEffect(() => {
    if (showLogs && logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight
  }, [info?.logs, showLogs])

  const action = async (a: 'start' | 'stop' | 'restart') => {
    setBusy(a)
    try {
      const v = await api<DynamicConnectorInfo>(`/api/connectors/dynamic/${enc(c.id)}/managed`, { method: 'POST', body: JSON.stringify({ action: a }), timeoutMs: 5 * 60_000 })
      putConnector(v)
      onNotify(a === 'stop' ? `已停止 ${c.name}` : a === 'start' ? `已启动 ${c.name}` : `已重启 ${c.name}`)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy('')
      void load()
    }
  }

  if (!mv) return null
  const running = p?.state === 'running' || p?.state === 'starting' || p?.state === 'backoff'
  return (
    <div className="space-y-3" data-testid="managed-runtime">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <ManagedProcessPill p={p} />
          {mv.local_version && <Tag mono>v{mv.local_version}</Tag>}
          {p?.transport && <Tag>{p.transport === 'unix' ? 'Unix Socket' : '回环端口'}</Tag>}
          {p?.pid ? <span className="font-mono text-muted-soft">pid {p.pid}</span> : null}
          {p && p.restarts > 0 && <span className="text-muted-soft">已重启 {p.restarts} 次</span>}
        </div>
        <div className="flex flex-wrap gap-1.5">
          {running ? (
            <>
              <button type="button" className="ui-btn" disabled={!!busy || !mv.allowed} onClick={() => action('restart')}>
                {busy === 'restart' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />}
                重启
              </button>
              <button type="button" className="ui-btn" disabled={!!busy || !mv.allowed} onClick={() => action('stop')}>
                {busy === 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />}
                停止
              </button>
            </>
          ) : (
            <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || !mv.allowed || c.local_state !== 'enabled'} onClick={() => action('start')}>
              {busy === 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
              启动
            </button>
          )}
          <button type="button" className="ui-btn" onClick={() => setShowLogs(!showLogs)}>
            <ScrollText className="h-3.5 w-3.5" />
            {showLogs ? '收起日志' : '日志'}
          </button>
        </div>
      </div>
      {!mv.allowed && <Err msg="本机安装能力未开启（服务器模式需 DASHBORD_ALLOW_EXEC=1）：托管进程不会启动。" />}
      {p?.last_error && p.state !== 'running' && <Err msg={p.last_error} />}
      {p?.state === 'crashed' && <div className="text-muted">短时间内连续崩溃，已停止自动重启。查看日志排查后点「启动」重新开始。</div>}
      <dl className="grid grid-cols-[6rem_1fr] gap-x-2 gap-y-1 text-[11.5px]">
        <dt className="text-muted">来源</dt>
        <dd className="break-all">
          {mv.source === 'github' ? (
            <a className="font-mono text-primary hover:underline" href={`https://github.com/${mv.repo}`} target="_blank" rel="noreferrer">
              github.com/{mv.repo}
            </a>
          ) : (
            '本地压缩包导入'
          )}
        </dd>
        {mv.installed_version && mv.installed_version !== mv.local_version && (
          <>
            <dt className="text-muted">其他设备</dt>
            <dd>已安装 v{mv.installed_version}</dd>
          </>
        )}
        {mv.previous_version && (
          <>
            <dt className="text-muted">上一版本</dt>
            <dd className="font-mono">v{mv.previous_version}（保留用于回滚）</dd>
          </>
        )}
        {mv.installed_at && (
          <>
            <dt className="text-muted">安装于</dt>
            <dd>{formatTime(mv.installed_at)}</dd>
          </>
        )}
        {p?.started_at && running && (
          <>
            <dt className="text-muted">启动于</dt>
            <dd>{formatTime(p.started_at)}</dd>
          </>
        )}
        {mv.data_dir && (
          <>
            <dt className="text-muted">数据目录</dt>
            <dd className="break-all font-mono">{mv.data_dir}</dd>
          </>
        )}
      </dl>
      {showLogs && (
        <pre ref={logRef} data-testid="managed-logs" className="max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-surface-strong p-2 font-mono text-[11px] leading-relaxed">
          {(info?.logs || []).join('\n') || '（暂无日志）'}
        </pre>
      )}
      <div className="flex flex-wrap items-center gap-2 border-t border-hairline-soft pt-3">
        <span className="text-muted">升级：</span>
        {mv.repo && (
          <button type="button" className="ui-btn" disabled={!mv.allowed} onClick={() => setUpgrade(upgrade === 'github' ? null : 'github')}>
            <ArrowUpCircle className="h-3.5 w-3.5" /> 检查 GitHub 新版本
          </button>
        )}
        <button type="button" className="ui-btn" disabled={!mv.allowed} onClick={() => setUpgrade(upgrade === 'archive' ? null : 'archive')}>
          <FileArchive className="h-3.5 w-3.5" /> 导入新版本压缩包
        </button>
      </div>
      {upgrade && (
        <Box>
          <ManagedInstallWizard
            key={upgrade}
            source={upgrade}
            existing={c}
            autoStage={upgrade === 'github'}
            onDone={() => setUpgrade(null)}
            onCancel={() => setUpgrade(null)}
            onNotify={onNotify}
          />
        </Box>
      )}
    </div>
  )
}

/** A managed registration synced from another device: install it on this one. */
export function ManagedPendingPanel({ c, onNotify }: { c: DynamicConnectorInfo; onNotify: Notify }) {
  const mv = c.managed
  const [open, setOpen] = useState(false)
  if (!mv) return null
  if (!mv.allowed) return <Err msg="这台设备没有开启本机安装能力（服务器模式需 DASHBORD_ALLOW_EXEC=1），不能托管运行连接器。" />
  if (mv.source === 'github' && mv.repo) {
    return open ? (
      <ManagedInstallWizard source="github" existing={c} autoStage onDone={() => setOpen(false)} onCancel={() => setOpen(false)} onNotify={onNotify} />
    ) : (
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-muted">
          其他设备从 <span className="font-mono">github.com/{mv.repo}</span> 安装了它{mv.installed_version ? `（v${mv.installed_version}）` : ''}。在本机安装后由面板托管运行。
        </span>
        <button type="button" className="ui-btn ui-btn-primary" data-testid="managed-install-here" onClick={() => setOpen(true)}>
          <Github className="h-3.5 w-3.5" /> 一键安装并启动
        </button>
      </div>
    )
  }
  return (
    <div className="space-y-2">
      <div className="text-muted">此连接器由其他设备从本地压缩包导入{mv.installed_version ? `（v${mv.installed_version}）` : ''}，请在本机导入对应的压缩包以启用。</div>
      <ManagedInstallWizard source="archive" existing={c} onDone={() => undefined} onNotify={onNotify} />
    </div>
  )
}

/** Source chooser of 「添加外部连接器」: two managed sources and the remote address wizard. */
export type ConnectorAddSource = 'github' | 'archive' | 'remote'

export function ConnectorSourceTabs({ value, onChange }: { value: ConnectorAddSource; onChange: (v: ConnectorAddSource) => void }) {
  const tabs: [ConnectorAddSource, string, ReactNode][] = [
    ['github', '从 GitHub 安装', <Github key="g" className="h-3.5 w-3.5" />],
    ['archive', '导入本地压缩包', <FileArchive key="a" className="h-3.5 w-3.5" />],
    ['remote', '接入远程地址', <Upload key="r" className="h-3.5 w-3.5 rotate-90" />],
  ]
  return (
    <div className="flex flex-wrap gap-1 rounded-lg bg-surface-sunken p-1" role="tablist">
      {tabs.map(([k, label, icon]) => (
        <button
          key={k}
          type="button"
          role="tab"
          aria-selected={value === k}
          data-testid={`connector-source-${k}`}
          className={`flex items-center gap-1.5 rounded-md px-3 py-1.5 text-[12px] ${value === k ? 'bg-surface text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
          onClick={() => onChange(k)}
        >
          {icon}
          {label}
        </button>
      ))}
    </div>
  )
}
