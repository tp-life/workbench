import { useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowUpCircle,
  CloudDownload,
  Code2,
  FileArchive,
  FolderOpen,
  Github,
  Loader2,
  Plus,
  Puzzle,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
} from 'lucide-react'
import { api, formatTime } from './host'
import { useShell } from './host'
import { Switch } from '@workbench/ui'
import { Pill, Segmented, Tag } from '@workbench/ui'
import { PluginError, PluginMount } from './PluginMount'
import { restartPlugin } from './runtime'
import { refreshPlugins, SAFE_MODE, usePlugins } from './store'
import type { PluginInfo, PluginManifest, SettingField } from './types'

/*
 * 扩展中心 · 前端插件 (docs/plans/Dashbord 插件系统架构设计方案.md §6.5): install from GitHub / a
 * local .zip / a dev directory, review permissions before installing and when an upgrade asks for
 * more, enable, grant or revoke, configure (settings_schema + the plugin's own panel), update,
 * download on a synced device, reload a dev link, uninstall (optionally with its data).
 */

interface Preview {
  install_token?: string
  manifest?: PluginManifest
  permissions: { id: string; label: string }[]
  hosts: string[]
  existing?: PluginInfo
  perm_diff?: { added_perms: string[]; added_hosts: string[]; removed_perms: string[]; removed_hosts: string[] }
  warnings?: string[]
  source?: string
  repo?: string
  ref?: string
  release_tag?: string
  up_to_date?: boolean
  applied?: PluginInfo
}

const STATE_PILL: Record<string, { tone: 'ok' | 'warn' | 'error' | 'info' | 'neutral'; label: string }> = {
  pending_download: { tone: 'info', label: '待下载' },
  local_only: { tone: 'warn', label: '缺少安装包' },
  missing_dev_dir: { tone: 'error', label: '开发目录丢失' },
}

const SOURCE_LABEL: Record<string, string> = { github: 'GitHub', local: '本地 zip', dev: '开发目录' }

export function PluginsPanel({ focus }: { focus?: string }) {
  // Dynamic external connectors share the runtime but are managed in the 外部连接器 tab.
  const { installed: plugins, loaded, permLabels, hostVersion, runtime } = usePlugins()
  const [selected, setSelected] = useState<string>(focus || '')
  const [installing, setInstalling] = useState(false)
  useEffect(() => {
    void refreshPlugins()
  }, [])
  useEffect(() => {
    if (!loaded) return
    if (!selected && !installing) {
      if (plugins[0]) setSelected(plugins[0].id)
      else setInstalling(true)
    }
  }, [loaded, plugins, selected, installing])
  const current = plugins.find((p) => p.id === selected) || null

  return (
    <div className="flex min-h-0 flex-1 flex-col md:flex-row">
      <div className="flex shrink-0 flex-row items-center border-b border-hairline-soft md:w-56 md:flex-col md:items-stretch md:border-b-0 md:border-r">
        <div className="flex min-h-0 flex-1 items-center gap-1 overflow-x-auto p-2 md:flex-col md:items-stretch md:space-y-1 md:overflow-y-auto md:p-2.5">
          {!loaded && <Loader2 className="m-3 h-4 w-4 animate-spin text-muted" />}
          {plugins.map((p) => {
            const rt = runtime[p.id]
            const pill = !p.enabled
              ? { tone: 'neutral' as const, label: '已停用' }
              : STATE_PILL[p.install_state] || (rt?.status === 'error' ? { tone: 'error' as const, label: '出错' } : null)
            return (
              <button
                key={p.id}
                type="button"
                onClick={() => {
                  setSelected(p.id)
                  setInstalling(false)
                }}
                className={`shrink-0 rounded-lg px-3 py-2 text-left text-xs transition md:w-full ${!installing && p.id === selected ? 'bg-surface-strong text-ink' : 'text-body hover:bg-surface-strong'}`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate font-semibold">{p.name}</span>
                  {pill && <Pill tone={pill.tone}>{pill.label}</Pill>}
                </div>
                <div className="mt-0.5 hidden items-center gap-1.5 text-[11px] text-muted md:flex">
                  <span className="font-mono">v{p.version}</span>
                  <span>·</span>
                  <span>{SOURCE_LABEL[p.source] || p.source}</span>
                </div>
              </button>
            )
          })}
        </div>
        <div className="shrink-0 border-l border-hairline-soft p-2 md:border-l-0 md:border-t md:p-2.5">
          <button
            type="button"
            onClick={() => setInstalling(true)}
            className={`flex items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 py-2 text-left text-xs transition md:w-full md:gap-2 md:px-3 ${installing ? 'bg-surface-strong text-ink' : 'text-muted hover:bg-surface-strong'}`}
          >
            <Plus className="h-3.5 w-3.5" /> 安装插件
          </button>
        </div>
      </div>
      <div className="min-w-0 flex-1 overflow-y-auto p-4 sm:p-5">
        {SAFE_MODE && (
          <div className="mb-4 flex items-start gap-2 rounded-lg border border-tone-warn-line bg-tone-warn-soft px-3 py-2.5 text-[12.5px] text-tone-warn">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
            <span>
              安全模式：本次打开没有加载任何插件。去掉地址里的 <code className="font-mono">?safe_mode=1</code> 后刷新即可恢复。
            </span>
          </div>
        )}
        {installing || !current ? (
          <InstallView
            hostVersion={hostVersion}
            onInstalled={(p) => {
              setInstalling(false)
              setSelected(p.id)
            }}
          />
        ) : (
          <PluginDetail key={current.id} plugin={current} permLabels={permLabels} onRemoved={() => setSelected('')} />
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- install

function InstallView({ hostVersion, onInstalled }: { hostVersion: string; onInstalled: (p: PluginInfo) => void }) {
  const { notify } = useShell()
  const [mode, setMode] = useState<'github' | 'zip' | 'dev'>('github')
  const [source, setSource] = useState('')
  const [devPath, setDevPath] = useState('')
  const [busy, setBusy] = useState(false)
  const [preview, setPreview] = useState<Preview | null>(null)
  const fileRef = useRef<HTMLInputElement | null>(null)

  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    try {
      await fn()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const previewGitHub = () => run(async () => setPreview(await api<Preview>('/api/plugins/preview/github', { method: 'POST', body: JSON.stringify({ source }) })))
  const previewZip = (file: File) =>
    run(async () => {
      const fd = new FormData()
      fd.append('file', file)
      setPreview(await api<Preview>('/api/plugins/preview/zip', { method: 'POST', body: fd }))
    })
  const linkDev = () =>
    run(async () => {
      const p = await api<PluginInfo>('/api/plugins/dev/link', { method: 'POST', body: JSON.stringify({ path: devPath }) })
      await refreshPlugins()
      notify(`已链接开发目录：${p.name}`)
      onInstalled(p)
    })

  if (preview) {
    return (
      <PermissionReview
        preview={preview}
        busy={busy}
        onCancel={() => setPreview(null)}
        onConfirm={() =>
          run(async () => {
            const p = await api<PluginInfo>('/api/plugins/install', { method: 'POST', body: JSON.stringify({ install_token: preview.install_token }) })
            await refreshPlugins()
            notify(`已安装插件 ${p.name} v${p.version}`)
            setPreview(null)
            onInstalled(p)
          })
        }
      />
    )
  }

  return (
    <div className="space-y-4">
      <div>
        <div className="flex items-center gap-2 text-[14px] font-semibold text-ink">
          <Puzzle className="h-4 w-4 text-primary" /> 安装前端插件
        </div>
        <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
          插件是在面板里运行的 JavaScript，可以访问你授权给它的数据与能力。只安装你信任的来源；安装前会列出它申请的全部权限。
          {hostVersion && <span className="ml-1 font-mono text-[11.5px] text-muted-soft">宿主版本 {hostVersion}</span>}
        </p>
      </div>
      <Segmented
        value={mode}
        onChange={setMode}
        options={[
          { value: 'github', label: 'GitHub' },
          { value: 'zip', label: '本地 zip' },
          { value: 'dev', label: '开发目录' },
        ]}
      />
      {mode === 'github' && (
        <form
          className="space-y-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (source.trim()) previewGitHub()
          }}
        >
          <label className="ui-label" htmlFor="plugin-gh">
            仓库地址
          </label>
          <div className="flex flex-wrap gap-2">
            <div className="relative min-w-[200px] flex-1">
              <Github className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
              <input
                id="plugin-gh"
                value={source}
                onChange={(e) => setSource(e.target.value)}
                placeholder="owner/repo、owner/repo@v1.2.0 或 github.com 链接"
                className="ui-input pl-8"
              />
            </div>
            <button type="submit" disabled={busy || !source.trim()} className="ui-btn ui-btn-primary">
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              获取并预览
            </button>
          </div>
          <p className="text-[11.5px] text-muted">优先下载 Release 里的 .zip 安装包，没有时使用源码包；会使用面板设置里的 GitHub Token 与代理。</p>
        </form>
      )}
      {mode === 'zip' && (
        <div
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault()
            const f = e.dataTransfer.files[0]
            if (f) previewZip(f)
          }}
          className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-hairline-strong px-4 py-10 text-center"
        >
          <FileArchive className="h-6 w-6 text-muted" />
          <div className="text-[13px] text-body">把插件 .zip 拖到这里，或</div>
          <button type="button" className="ui-btn" disabled={busy} onClick={() => fileRef.current?.click()}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            选择文件
          </button>
          <input
            ref={fileRef}
            type="file"
            accept=".zip,application/zip"
            hidden
            onChange={(e) => {
              const f = e.target.files?.[0]
              e.target.value = ''
              if (f) previewZip(f)
            }}
          />
          <p className="text-[11.5px] text-muted">不超过 20 MB；manifest.json 可在根目录、dist/ 或唯一的顶层目录中。</p>
        </div>
      )}
      {mode === 'dev' && (
        <form
          className="space-y-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (devPath.trim()) linkDev()
          }}
        >
          <label className="ui-label" htmlFor="plugin-dev">
            本机目录
          </label>
          <div className="flex flex-wrap gap-2">
            <div className="relative min-w-[200px] flex-1">
              <FolderOpen className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
              <input id="plugin-dev" value={devPath} onChange={(e) => setDevPath(e.target.value)} placeholder="~/code/my-plugin/dist" className="ui-input pl-8 font-mono" />
            </div>
            <button type="submit" disabled={busy || !devPath.trim()} className="ui-btn ui-btn-primary">
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              链接
            </button>
          </div>
          <p className="text-[11.5px] leading-relaxed text-muted">
            直接从该目录加载（不复制、不缓存），改完代码点「重新加载」即可生效。开发插件默认获得清单声明的全部权限，且不参与多端同步。
          </p>
        </form>
      )}
    </div>
  )
}

// Host permission that matches every site: <all_urls>, or a "*" host such as *://*/* or https://*/*.
const isAllHosts = (h: string) => h === '<all_urls>' || /^(\*|https?):\/\/\*(\/|$)/.test(h)

function HostPattern({ h }: { h: string }) {
  return (
    <span className="min-w-0">
      {isAllHosts(h) && <span className="mr-1.5 rounded bg-tone-warn-soft px-1.5 py-0.5 text-[11px] font-medium text-tone-warn">完全网络访问</span>}
      <span className="break-all font-mono text-[11.5px] text-body">{h}</span>
    </span>
  )
}

function PermList({ ids, labels, tone }: { ids: string[]; labels: Record<string, string>; tone?: 'add' | 'remove' }) {
  if (!ids.length) return <div className="text-[12px] text-muted-soft">无</div>
  return (
    <ul className="space-y-1">
      {ids.map((id) => (
        <li key={id} className="flex items-center gap-2 text-[12.5px]">
          <span className={`font-mono text-[11px] ${tone === 'add' ? 'text-tone-warn' : tone === 'remove' ? 'text-muted line-through' : 'text-muted'}`}>{id}</span>
          <span className="text-body">{labels[id] || ''}</span>
        </li>
      ))}
    </ul>
  )
}

function PermissionReview({ preview, busy, onCancel, onConfirm }: { preview: Preview; busy: boolean; onCancel: () => void; onConfirm: () => void }) {
  const { permLabels } = usePlugins()
  const labels = useMemo(() => ({ ...permLabels, ...Object.fromEntries(preview.permissions.map((p) => [p.id, p.label])) }), [permLabels, preview.permissions])
  const mf = preview.manifest!
  const diff = preview.perm_diff
  const upgrade = !!preview.existing
  return (
    <div className="space-y-4">
      <div className="flex items-start gap-3">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary-soft text-primary">
          <Puzzle className="h-5 w-5" />
        </div>
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[15px] font-semibold text-ink">{mf.name}</span>
            <Tag mono>v{mf.version}</Tag>
            {upgrade && <Pill tone="info">升级自 v{preview.existing!.version}</Pill>}
          </div>
          <div className="mt-0.5 text-[12px] text-muted">
            <span className="font-mono">{mf.id}</span>
            {mf.author && <> · {mf.author}</>}
            {preview.repo && <> · {preview.repo}{preview.release_tag ? `@${preview.release_tag}` : preview.ref ? `@${preview.ref}` : ''}</>}
          </div>
          {mf.description && <p className="mt-1.5 text-[12.5px] leading-relaxed text-body">{mf.description}</p>}
        </div>
      </div>
      {preview.warnings?.map((w) => (
        <div key={w} className="flex items-start gap-2 rounded-lg border border-tone-warn-line bg-tone-warn-soft px-3 py-2 text-[12.5px] text-tone-warn">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          {w}
        </div>
      ))}
      {diff && (diff.added_perms.length > 0 || diff.added_hosts.length > 0) ? (
        <div className="rounded-xl border border-tone-warn-line p-3.5">
          <div className="mb-2 flex items-center gap-1.5 text-[13px] font-medium text-tone-warn">
            <ShieldAlert className="h-4 w-4" /> 新版本申请了更多权限
          </div>
          <PermList ids={[...diff.added_perms, ...diff.added_hosts]} labels={labels} tone="add" />
          {(diff.removed_perms.length > 0 || diff.removed_hosts.length > 0) && (
            <>
              <div className="mb-1 mt-3 text-[12px] text-muted">不再需要</div>
              <PermList ids={[...diff.removed_perms, ...diff.removed_hosts]} labels={labels} tone="remove" />
            </>
          )}
          <p className="mt-2 text-[11.5px] text-muted">你之前收回的权限在升级后仍保持收回。</p>
        </div>
      ) : (
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="rounded-xl border border-hairline p-3.5">
            <div className="mb-2 flex items-center gap-1.5 text-[12.5px] font-medium text-ink">
              <ShieldCheck className="h-4 w-4 text-primary" /> 申请的权限
            </div>
            <PermList ids={preview.permissions.map((p) => p.id)} labels={labels} />
          </div>
          <div className="rounded-xl border border-hairline p-3.5">
            <div className="mb-2 text-[12.5px] font-medium text-ink">可访问的外部地址</div>
            {preview.hosts.length ? (
              <ul className="space-y-1">
                {preview.hosts.map((h) => (
                  <li key={h}>
                    <HostPattern h={h} />
                  </li>
                ))}
              </ul>
            ) : (
              <div className="text-[12px] text-muted-soft">不访问外部网络</div>
            )}
          </div>
        </div>
      )}
      <Contributions manifest={mf} />
      <div className="flex justify-end gap-2 border-t border-hairline-soft pt-4">
        <button type="button" className="ui-btn" onClick={onCancel} disabled={busy}>
          取消
        </button>
        <button type="button" className="ui-btn ui-btn-primary" onClick={onConfirm} disabled={busy || !preview.install_token}>
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          {upgrade ? '授权并升级' : '授权并安装'}
        </button>
      </div>
    </div>
  )
}

function Contributions({ manifest }: { manifest: PluginManifest }) {
  const c = manifest.contributes || {}
  const items: string[] = []
  if (c.page) items.push(`侧边栏页面「${c.page.title}」`)
  for (const w of c.widgets || []) items.push(`工作台组件「${w.title}」`)
  if (c.right_dock) items.push(`右侧面板「${c.right_dock.title}」`)
  for (const r of c.note_references || []) items.push(`笔记引用「${r.label}」`)
  if (manifest.settings_schema?.length) items.push(`${manifest.settings_schema.length} 项设置`)
  if (!items.length) return null
  return (
    <div>
      <div className="mb-1.5 text-[12px] text-muted">提供</div>
      <div className="flex flex-wrap gap-1.5">
        {items.map((it) => (
          <Tag key={it}>{it}</Tag>
        ))}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- detail

function PluginDetail({ plugin: p, permLabels, onRemoved }: { plugin: PluginInfo; permLabels: Record<string, string>; onRemoved: () => void }) {
  const { notify, confirm } = useShell()
  const { runtime } = usePlugins()
  const rt = runtime[p.id]
  const [busy, setBusy] = useState<string | null>(null)
  const [update, setUpdate] = useState<Preview | null>(null)
  const [tab, setTab] = useState<'overview' | 'permissions' | 'settings'>('overview')

  const run = async (key: string, fn: () => Promise<void>) => {
    setBusy(key)
    try {
      await fn()
      await refreshPlugins()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(null)
    }
  }
  const post = (path: string, body?: unknown) => api<any>(`/api/plugins/${encodeURIComponent(p.id)}${path}`, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })

  if (update) {
    return (
      <PermissionReview
        preview={update}
        busy={busy === 'update'}
        onCancel={() => setUpdate(null)}
        onConfirm={() =>
          run('update', async () => {
            const np = await api<PluginInfo>('/api/plugins/install', { method: 'POST', body: JSON.stringify({ install_token: update.install_token }) })
            notify(`已升级到 v${np.version}`)
            setUpdate(null)
          })
        }
      />
    )
  }

  const pill = STATE_PILL[p.install_state]
  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[15px] font-semibold text-ink">{p.name}</span>
            <Tag mono>v{p.version}</Tag>
            <Tag>{SOURCE_LABEL[p.source] || p.source}</Tag>
            {pill && <Pill tone={pill.tone}>{pill.label}</Pill>}
          </div>
          <div className="mt-0.5 text-[12px] text-muted">
            <span className="font-mono">{p.id}</span>
            {p.author && <> · {p.author}</>}
            {p.repo && <> · {p.repo}</>}
            {p.dev_path && <> · <span className="font-mono">{p.dev_path}</span></>}
          </div>
          {p.description && <p className="mt-1.5 text-[12.5px] leading-relaxed text-body">{p.description}</p>}
        </div>
        <Switch
          checked={p.enabled}
          busy={busy === 'toggle'}
          label={p.enabled ? '停用插件' : '启用插件'}
          onChange={(v) => run('toggle', async () => void (await post('/toggle', { enabled: v })))}
        />
      </div>

      {p.install_state === 'pending_download' && (
        <ActionNotice tone="info" text="这个插件是从其他设备同步来的，本机还没有安装包。" action="下载到本机" icon={CloudDownload} busy={busy === 'download'} onClick={() => run('download', async () => void (await post('/download')))} />
      )}
      {p.install_state === 'local_only' && <ActionNotice tone="warn" text="本机找不到这个本地 zip 插件的安装包，请重新上传同一个 zip 安装。" />}
      {p.install_state === 'missing_dev_dir' && <ActionNotice tone="error" text={`开发目录 ${p.dev_path || ''} 不存在或缺少 manifest.json。`} />}
      {p.warnings?.map((w) => <ActionNotice key={w} tone="warn" text={w} />)}
      {rt?.status === 'error' && <PluginError plugin={p} message={rt.error || '未知错误'} onRetry={() => void restartPlugin(p.id)} />}

      <div className="flex flex-wrap gap-2">
        {p.source === 'github' && (
          <button
            type="button"
            className="ui-btn"
            disabled={!!busy}
            onClick={() =>
              run('check', async () => {
                const r = await post('/update')
                if (r.up_to_date) notify('已是最新版本')
                else if (r.applied) notify(`已升级到 v${r.applied.version}`)
                else setUpdate(r)
              })
            }
          >
            {busy === 'check' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ArrowUpCircle className="h-3.5 w-3.5" />}
            检查更新
          </button>
        )}
        {p.source === 'dev' && (
          <button type="button" className="ui-btn" disabled={!!busy} onClick={() => run('reload', async () => void (await post('/reload')))}>
            {busy === 'reload' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            重新加载
          </button>
        )}
        {p.enabled && p.install_state === 'ready' && (
          <button type="button" className="ui-btn" disabled={!!busy} onClick={() => void restartPlugin(p.id)}>
            <RotateCcw className="h-3.5 w-3.5" />
            重启插件
          </button>
        )}
        <button
          type="button"
          className="ui-btn ml-auto text-tone-error"
          disabled={!!busy}
          onClick={() =>
            confirm({
              title: `卸载插件「${p.name}」？`,
              description: p.source === 'dev' ? '只解除链接，不会删除你的开发目录。' : '会删除本机的安装包；开启同步时，其他设备也会一并卸载。',
              danger: true,
              confirmLabel: '卸载',
              options: [{ id: 'purge', label: '同时删除插件保存的数据', hint: '包括设置与存储（已同步的数据会在所有设备上删除）', danger: true }],
              onConfirm: async (checked) => {
                try {
                  await api(`/api/plugins/${encodeURIComponent(p.id)}${checked.purge ? '?purge_data=true' : ''}`, { method: 'DELETE' })
                  await refreshPlugins()
                  notify(`已卸载 ${p.name}`)
                  onRemoved()
                } catch (e: any) {
                  notify(e.message, true)
                }
              },
            })
          }
        >
          <Trash2 className="h-3.5 w-3.5" />
          卸载
        </button>
      </div>

      <Segmented
        value={tab}
        onChange={setTab}
        options={[
          { value: 'overview', label: '概览' },
          { value: 'permissions', label: '权限' },
          { value: 'settings', label: '设置' },
        ]}
      />
      {tab === 'overview' && (
        <div className="space-y-3 text-[12.5px]">
          <Contributions manifest={p.manifest} />
          <dl className="grid grid-cols-[96px_1fr] gap-y-1.5 text-[12.5px]">
            <dt className="text-muted">运行状态</dt>
            <dd className="text-body">{!p.enabled ? '已停用' : SAFE_MODE ? '安全模式（未加载）' : rt?.status === 'active' ? '运行中' : rt?.status === 'loading' ? '加载中…' : rt?.status === 'error' ? '出错' : '未加载'}</dd>
            <dt className="text-muted">安装时间</dt>
            <dd className="text-body">{formatTime(p.installed_at)}</dd>
            <dt className="text-muted">更新时间</dt>
            <dd className="text-body">{formatTime(p.updated_at)}</dd>
            {p.manifest.homepage && (
              <>
                <dt className="text-muted">主页</dt>
                <dd>
                  <a href={p.manifest.homepage} target="_blank" rel="noopener noreferrer" className="break-all text-primary hover:underline">
                    {p.manifest.homepage}
                  </a>
                </dd>
              </>
            )}
          </dl>
          <p className="text-[11.5px] leading-relaxed text-muted">
            {p.source === 'dev' ? '开发插件只在本机生效，不参与多端同步。' : '安装、启用状态、权限与插件数据会随「插件」同步模块同步到其他设备；其他设备需要点「下载到本机」获取安装包。'}
          </p>
        </div>
      )}
      {tab === 'permissions' && <PermissionsEditor plugin={p} labels={permLabels} />}
      {tab === 'settings' && <SettingsEditor plugin={p} />}
    </div>
  )
}

function ActionNotice({ tone, text, action, icon: Icon, busy, onClick }: { tone: 'info' | 'warn' | 'error'; text: string; action?: string; icon?: any; busy?: boolean; onClick?: () => void }) {
  const cls = { info: 'border-tone-info-line bg-tone-info-soft text-tone-info', warn: 'border-tone-warn-line bg-tone-warn-soft text-tone-warn', error: 'border-tone-error-line bg-tone-error-soft text-tone-error' }[tone]
  return (
    <div className={`flex items-center justify-between gap-3 rounded-lg border px-3 py-2 text-[12.5px] ${cls}`}>
      <span>{text}</span>
      {action && (
        <button type="button" className="ui-btn h-7 shrink-0 px-2.5 text-[12px]" disabled={busy} onClick={onClick}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : Icon ? <Icon className="h-3.5 w-3.5" /> : null}
          {action}
        </button>
      )}
    </div>
  )
}

function PermissionsEditor({ plugin: p, labels }: { plugin: PluginInfo; labels: Record<string, string> }) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  const save = async (body: Record<string, unknown>) => {
    setBusy(true)
    try {
      await api(`/api/plugins/${encodeURIComponent(p.id)}/permissions`, { method: 'PUT', body: JSON.stringify(body) })
      await refreshPlugins()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const togglePerm = (id: string, on: boolean) => save({ granted_perms: on ? [...p.granted_perms, id] : p.granted_perms.filter((x) => x !== id) })
  const toggleHost = (h: string, on: boolean) => save({ granted_hosts: on ? [...p.granted_hosts, h] : p.granted_hosts.filter((x) => x !== h) })
  return (
    <div className="space-y-4">
      <div>
        <div className="mb-1.5 text-[12px] font-medium text-muted">能力</div>
        {p.manifest.permissions.length === 0 && <div className="text-[12px] text-muted-soft">没有申请任何能力</div>}
        <div className="divide-y divide-hairline-soft rounded-xl border border-hairline">
          {p.manifest.permissions.map((id) => (
            <label key={id} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
              <span className="min-w-0">
                <span className="block text-[13px] text-ink">{labels[id] || id}</span>
                <span className="font-mono text-[11px] text-muted">{id}</span>
              </span>
              <Switch checked={p.granted_perms.includes(id)} disabled={busy} label={labels[id] || id} onChange={(v) => togglePerm(id, v)} />
            </label>
          ))}
        </div>
      </div>
      <div>
        <div className="mb-1.5 text-[12px] font-medium text-muted">外部网络</div>
        {p.manifest.host_permissions.length === 0 && <div className="text-[12px] text-muted-soft">不访问外部网络</div>}
        <div className="divide-y divide-hairline-soft rounded-xl border border-hairline empty:hidden">
          {p.manifest.host_permissions.map((h) => (
            <label key={h} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
              <HostPattern h={h} />
              <Switch checked={p.granted_hosts.includes(h)} disabled={busy} label={h} onChange={(v) => toggleHost(h, v)} />
            </label>
          ))}
        </div>
      </div>
      {p.manifest.host_permissions.length > 0 && (
        <label className="flex items-start justify-between gap-3 rounded-xl border border-tone-warn-line px-3.5 py-2.5">
          <span className="min-w-0">
            <span className="block text-[13px] text-ink">允许访问本机与局域网地址</span>
            <span className="block text-[11.5px] leading-relaxed text-muted">
              默认禁止插件请求 127.0.0.1、192.168.x.x 等内网地址以防 SSRF。仅在插件确实需要访问你自己的内网服务时开启；此开关只对本机有效、不同步。
            </span>
          </span>
          <Switch checked={p.allow_local_network} disabled={busy} label="允许访问本机与局域网地址" onChange={(v) => save({ allow_local_network: v })} />
        </label>
      )}
    </div>
  )
}

function SettingsEditor({ plugin: p }: { plugin: PluginInfo }) {
  const { notify } = useShell()
  const { runtime } = usePlugins()
  const custom = runtime[p.id]?.settings
  const [data, setData] = useState<{ schema: SettingField[]; values: Record<string, unknown>; secrets_set: string[] } | null>(null)
  const [draft, setDraft] = useState<Record<string, unknown>>({})
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    api<{ schema: SettingField[]; values: Record<string, unknown>; secrets_set: string[] }>(`/api/plugins/${encodeURIComponent(p.id)}/settings`)
      .then((d) => {
        setData(d)
        setDraft(d.values || {})
      })
      .catch((e) => notify(e.message, true))
  }, [p.id, notify])
  const schema = data?.schema || []
  const save = async () => {
    setBusy(true)
    try {
      const d = await api<typeof data>(`/api/plugins/${encodeURIComponent(p.id)}/settings`, { method: 'PUT', body: JSON.stringify({ values: draft }) })
      setData(d)
      setDraft(d!.values || {})
      notify('设置已保存')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }
  if (!data) return <Loader2 className="h-4 w-4 animate-spin text-muted" />
  return (
    <div className="space-y-4">
      {schema.length === 0 && !custom && <div className="text-[12.5px] text-muted">这个插件没有可配置的选项。</div>}
      {schema.length > 0 && (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault()
            save()
          }}
        >
          {schema.map((f) => (
            <SettingInput
              key={f.key}
              field={f}
              value={draft[f.key]}
              secretSet={data.secrets_set.includes(f.key)}
              onChange={(v) => setDraft((d) => ({ ...d, [f.key]: v }))}
            />
          ))}
          <div className="flex justify-end">
            <button type="submit" className="ui-btn ui-btn-primary" disabled={busy}>
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存设置
            </button>
          </div>
        </form>
      )}
      {custom && p.enabled && (
        <div className="rounded-xl border border-hairline p-3">
          <div className="mb-2 flex items-center gap-1.5 text-[12px] text-muted">
            <Code2 className="h-3.5 w-3.5" /> 插件自定义设置
          </div>
          <PluginMount plugin={p} mount={custom} label={`${p.name} 设置`} />
        </div>
      )}
    </div>
  )
}

function SettingInput({ field: f, value, secretSet, onChange }: { field: SettingField; value: unknown; secretSet: boolean; onChange: (v: unknown) => void }) {
  const id = `plugin-setting-${f.key}`
  const desc = f.description && <p className="mt-1 text-[11.5px] text-muted">{f.description}</p>
  if (f.type === 'boolean') {
    return (
      <div className="flex items-start justify-between gap-3">
        <div>
          <div className="text-[13px] text-ink">{f.label}</div>
          {desc}
        </div>
        <Switch checked={!!value} label={f.label} onChange={onChange} />
      </div>
    )
  }
  return (
    <div>
      <label className="ui-label" htmlFor={id}>
        {f.label}
      </label>
      {f.type === 'select' ? (
        <select id={id} className="ui-select" value={String(value ?? '')} onChange={(e) => onChange(e.target.value)}>
          {(f.options || []).map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      ) : (
        <input
          id={id}
          className={`ui-input ${f.type === 'secret' ? 'font-mono' : ''}`}
          type={f.type === 'number' ? 'number' : f.type === 'secret' ? 'password' : 'text'}
          min={f.min}
          max={f.max}
          value={value === undefined || value === null ? '' : String(value)}
          placeholder={f.type === 'secret' && secretSet ? '已保存（留空则不修改）' : f.placeholder}
          autoComplete={f.type === 'secret' ? 'new-password' : undefined}
          onChange={(e) => onChange(f.type === 'number' ? (e.target.value === '' ? null : Number(e.target.value)) : e.target.value)}
        />
      )}
      {desc}
    </div>
  )
}
