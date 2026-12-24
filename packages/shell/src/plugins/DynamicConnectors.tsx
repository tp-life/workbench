import { Suspense, useEffect, useMemo, useState, type ReactNode } from 'react'
import { AlertTriangle, ArrowLeft, Check, CheckCircle2, Copy, Download, ExternalLink, FileCode2, Loader2, Play, Plug, RefreshCw, RotateCw, ShieldCheck, Square, Trash2 } from 'lucide-react'
import { api, formatTime } from './host'
import { useShell } from './host'
import { Pill, Tag } from '@workbench/ui'
import type { UIKitTone as Tone } from '@workbench/ui'
import { Switch } from '@workbench/ui'
import { copyText } from './clipboard'
import { putConnector, refreshConnectors, usePlugins } from './store'
import { InstallConfirm, InstallJobLog, useConnectorInstall } from './ConnectorInstaller'
import { ConnectorSourceTabs, ManagedInstallWizard, ManagedPendingPanel, ManagedRuntimePanel, type ConnectorAddSource } from './ManagedConnectors'
import type { ConnectorInstallHints, ConnectorInstallMethod, ConnectorServiceRefInfo, ConnectorServiceSpec, DynamicConnectorInfo } from './types'

/*
 * 扩展中心 · 外部连接器（动态）.
 *
 * External programs that serve their own UI: add one by address (probe → preview → how it runs),
 * enable a registration that came from another device on this one (per-device trust), and manage
 * the portable registration, this device's address / service binding, permissions and removal.
 * Nothing here starts, installs or stops a program implicitly.
 */

const enc = encodeURIComponent

function dyn<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  return api<T>(`/api/connectors/dynamic${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) })
}

const ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/

/** Manifest as returned by the probe / trust preview (connector shape). */
interface ProbedManifest {
  id: string
  name: string
  version: string
  description?: string
  author?: string
  homepage?: string
  ui?: { entry?: string; base_path?: string }
  contributes?: {
    page?: { title: string }
    widgets?: { id: string; title: string }[]
    right_dock?: { title: string }
    note_references?: { kind: string; label: string }[]
  }
  permissions: string[]
  host_permissions: string[]
  services?: ConnectorServiceRefInfo[]
  install?: ConnectorInstallHints['install']
}

// ---------------------------------------------------------------- small pieces

const STATE_META: Record<DynamicConnectorInfo['local_state'], { label: string; tone: Tone }> = {
  pending_local: { label: '待在本机启用', tone: 'info' },
  pending_trust: { label: '待重新确认', tone: 'warn' },
  enabled: { label: '已启用', tone: 'ok' },
  disabled: { label: '已停用', tone: 'neutral' },
}

/** Local state × health in one pill. */
export function DynLocalStatePill({ c }: { c: DynamicConnectorInfo }) {
  if (c.runtime_mode === 'managed') {
    if (c.local_state === 'pending_local') return <Pill tone="info">待在本机安装</Pill>
    const ps = c.managed?.process?.state
    if (c.local_state === 'enabled' && ps === 'crashed') return <Pill tone="error" dot>已熔断</Pill>
    if (c.local_state === 'enabled' && (ps === 'stopped' || !ps)) return <Pill tone="neutral" dot>已停止</Pill>
    if (c.local_state === 'enabled' && (ps === 'starting' || ps === 'backoff')) return <Pill tone="warn" dot>{ps === 'starting' ? '启动中' : '等待重启'}</Pill>
  }
  if (c.local_state === 'enabled') {
    const s = c.status.state
    if (s === 'ok') return <Pill tone="ok" dot>已连接</Pill>
    if (s === 'error') return <Pill tone="error" dot>离线</Pill>
    return <Pill tone="warn" dot>检测中</Pill>
  }
  const m = STATE_META[c.local_state]
  return <Pill tone={m.tone}>{m.label}</Pill>
}

const SCOPE_LABEL = { shared: '共享实例', per_device: '每机一份' } as const

function Section({ title, hint, children, action }: { title: string; hint?: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <section className="space-y-3 rounded-xl border border-hairline-soft bg-surface/40 p-3.5 sm:p-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="text-[13px] font-semibold text-ink">{title}</div>
          {hint && <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{hint}</div>}
        </div>
        {action}
      </div>
      {children}
    </section>
  )
}

function ErrorLine({ msg }: { msg: string }) {
  return (
    <div className="flex items-start gap-2 rounded-lg border border-hairline bg-tone-error-soft p-2.5 text-[12px] text-tone-error">
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
      <span className="min-w-0 break-words">{msg}</span>
    </div>
  )
}

function CopyLine({ text }: { text: string }) {
  const [done, setDone] = useState(false)
  return (
    <div className="flex items-center gap-1.5 rounded-lg border border-hairline bg-canvas pl-2.5">
      <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap py-1.5 font-mono text-[11.5px] text-body">{text}</code>
      <button
        type="button"
        className="ui-icon-btn h-7 w-7 shrink-0"
        aria-label="复制命令"
        onClick={async () => {
          if (await copyText(text)) {
            setDone(true)
            setTimeout(() => setDone(false), 1500)
          }
        }}
      >
        {done ? <Check className="h-3.5 w-3.5 text-tone-ok" /> : <Copy className="h-3.5 w-3.5" />}
      </button>
    </div>
  )
}

function installCommand(id: string, m: ConnectorInstallMethod): { label: string; text?: string; href?: string } {
  switch (m.kind) {
    case 'docker':
      return { label: 'Docker', text: `docker run -d --name ${id} --restart unless-stopped ${(m.ports || []).map((p) => `-p ${p} `).join('')}${m.image}` }
    case 'brew':
      return { label: 'Homebrew', text: `brew install ${m.formula}` }
    case 'github_release':
      return {
        label: 'GitHub Release',
        href: `https://github.com/${m.repo}/releases/latest`,
        text: m.asset ? `下载 ${m.asset}${m.bin ? `，运行 ${[m.bin, ...(m.args || [])].join(' ')}` : ''}` : undefined,
      }
  }
}

/**
 * Install hints from the manifest. With `connector` (a registration that exists), each method also
 * offers 一键安装 (Phase 4): the exact steps are shown first, nothing runs without that click.
 */
export function InstallHintsPanel({ id, hints, connector }: { id: string; hints?: ConnectorInstallHints | null; connector?: DynamicConnectorInfo }) {
  const methods = hints?.install?.methods || []
  if (!hints?.homepage && !hints?.install?.docs && methods.length === 0) return null
  if (connector && methods.length > 0) return <InstallHintsWithInstaller c={connector} hints={hints!} />
  return <InstallHintsList id={id} hints={hints} />
}

function InstallHintsList({ id, hints, action }: { id: string; hints?: ConnectorInstallHints | null; action?: (i: number) => ReactNode }) {
  const methods = hints?.install?.methods || []
  return (
    <div className="space-y-2">
      {methods.map((m, i) => {
        const cmd = installCommand(id, m)
        return (
          <div key={i} className="space-y-1">
            <div className="flex flex-wrap items-center gap-1.5 text-[12px] font-medium text-body">
              {cmd.label}
              {cmd.href && (
                <a href={cmd.href} target="_blank" rel="noreferrer" className="inline-flex items-center gap-0.5 text-primary hover:underline">
                  发布页 <ExternalLink className="h-3 w-3" />
                </a>
              )}
              {action && <span className="ml-auto">{action(i)}</span>}
            </div>
            {cmd.text && (m.kind === 'github_release' ? <div className="text-[12px] text-muted">{cmd.text}</div> : <CopyLine text={cmd.text} />)}
          </div>
        )
      })}
      <div className="flex flex-wrap gap-3 text-[12px]">
        {hints?.install?.docs && (
          <a href={hints.install.docs} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
            安装文档 <ExternalLink className="h-3 w-3" />
          </a>
        )}
        {hints?.homepage && (
          <a href={hints.homepage} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
            项目主页 <ExternalLink className="h-3 w-3" />
          </a>
        )}
      </div>
      {!action && <div className="text-[11.5px] text-muted-soft">命令仅供复制，Dashbord 不会自动安装或启动外部程序。</div>}
    </div>
  )
}

function InstallHintsWithInstaller({ c, hints }: { c: DynamicConnectorInfo; hints: ConnectorInstallHints }) {
  const { info, job, start } = useConnectorInstall(c)
  const [open, setOpen] = useState<number | null>(null)
  const busy = !!job?.running
  const option = (i: number) => info?.methods.find((o) => o.index === i)
  const action = (i: number) => {
    const o = option(i)
    if (!info || !o || !info.allowed) return null
    if (!o.supported)
      return (
        <span className="text-[11.5px] font-normal text-muted-soft" title={o.reason}>
          {o.reason}
        </span>
      )
    return (
      <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setOpen(open === i ? null : i)}>
        {busy && job?.kind === o.kind ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
        一键安装
      </button>
    )
  }
  const opened = open === null ? undefined : option(open)
  return (
    <div className="space-y-2.5">
      <InstallHintsList id={c.id} hints={hints} action={action} />
      {opened && !busy && (
        <InstallConfirm
          option={opened}
          busy={busy}
          onCancel={() => setOpen(null)}
          onStart={(o) => {
            setOpen(null)
            void start({ index: opened.index, ...o })
          }}
        />
      )}
      {job && <InstallJobLog job={job} />}
      <div className="text-[11.5px] text-muted-soft">
        {info && !info.allowed ? '一键安装需要开启「在本机安装外部工具」能力；也可以复制命令自行安装。' : '只在你点击后、在这台设备上执行；同步不会触发任何安装。'}
      </div>
    </div>
  )
}

function Contributions({ m }: { m: ProbedManifest }) {
  const c = m.contributes || {}
  const items: string[] = []
  if (c.page) items.push(`页面「${c.page.title}」`)
  if (c.widgets?.length) items.push(`${c.widgets.length} 个工作台组件`)
  if (c.right_dock) items.push(`右侧面板「${c.right_dock.title}」`)
  if (c.note_references?.length) items.push(`${c.note_references.length} 种笔记引用`)
  if (items.length === 0) return <span className="text-muted">不提供界面扩展</span>
  return (
    <div className="flex flex-wrap gap-1.5">
      {items.map((t) => (
        <Tag key={t}>{t}</Tag>
      ))}
    </div>
  )
}

function PermChecklist({
  perms,
  hosts,
  labels,
  checked,
  onToggle,
  empty = '不需要额外权限',
}: {
  perms: string[]
  hosts: string[]
  labels: Record<string, string>
  checked: Set<string>
  onToggle: (key: string) => void
  empty?: string
}) {
  if (perms.length === 0 && hosts.length === 0) return <div className="text-[12px] text-muted">{empty}</div>
  return (
    <div className="space-y-1.5">
      {perms.map((p) => (
        <label key={p} className="flex cursor-pointer items-start gap-2 rounded-lg px-1 py-0.5 hover:bg-surface-strong/60">
          <input type="checkbox" className="mt-0.5" checked={checked.has(p)} onChange={() => onToggle(p)} />
          <span className="min-w-0">
            <span className="text-[12.5px] text-ink">{labels[p] || p}</span> <span className="font-mono text-[11px] text-muted-soft">{p}</span>
          </span>
        </label>
      ))}
      {hosts.map((h) => (
        <label key={'h:' + h} className="flex cursor-pointer items-start gap-2 rounded-lg px-1 py-0.5 hover:bg-surface-strong/60">
          <input type="checkbox" className="mt-0.5" checked={checked.has('h:' + h)} onChange={() => onToggle('h:' + h)} />
          <span className="min-w-0 text-[12.5px] text-ink">
            访问第三方网络 <span className="break-all font-mono text-[11px] text-muted">{h}</span>
          </span>
        </label>
      ))}
    </div>
  )
}

const splitChecked = (s: Set<string>) => ({
  perms: [...s].filter((k) => !k.startsWith('h:')),
  hosts: [...s].filter((k) => k.startsWith('h:')).map((k) => k.slice(2)),
})

// ---------------------------------------------------------------- auth & service inputs

interface AuthState {
  auth_type: DynamicConnectorInfo['auth_type']
  username: string
  header_name: string
  secret: string
}

const SECRET_KEY = { none: '', bearer: 'token', basic: 'password', header: 'header_value' } as const

function authBody(a: AuthState) {
  const key = SECRET_KEY[a.auth_type]
  return {
    auth_type: a.auth_type,
    auth_settings: { username: a.username.trim(), header_name: a.header_name.trim() },
    secrets: key && a.secret ? { [key]: a.secret } : {},
  }
}

function AuthFields({ value, onChange, secretSaved }: { value: AuthState; onChange: (v: AuthState) => void; secretSaved?: boolean }) {
  const set = (patch: Partial<AuthState>) => onChange({ ...value, ...patch })
  const secretPh = secretSaved ? '已保存（留空保持不变）' : ''
  return (
    <div className="space-y-3">
      <div>
        <span className="ui-label">认证方式</span>
        <select className="ui-select" value={value.auth_type} onChange={(e) => set({ auth_type: e.target.value as AuthState['auth_type'], secret: '' })}>
          <option value="none">无认证</option>
          <option value="bearer">Bearer Token</option>
          <option value="basic">HTTP Basic（用户名 + 密码）</option>
          <option value="header">自定义请求头（如 X-API-Key）</option>
        </select>
      </div>
      {value.auth_type === 'bearer' && (
        <label className="block">
          <span className="ui-label">Token</span>
          <input className="ui-input" type="password" autoComplete="new-password" value={value.secret} placeholder={secretPh} onChange={(e) => set({ secret: e.target.value })} />
        </label>
      )}
      {value.auth_type === 'basic' && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="block">
            <span className="ui-label">用户名</span>
            <input className="ui-input" value={value.username} onChange={(e) => set({ username: e.target.value })} />
          </label>
          <label className="block">
            <span className="ui-label">密码</span>
            <input className="ui-input" type="password" autoComplete="new-password" value={value.secret} placeholder={secretPh} onChange={(e) => set({ secret: e.target.value })} />
          </label>
        </div>
      )}
      {value.auth_type === 'header' && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="block">
            <span className="ui-label">请求头名称</span>
            <input className="ui-input font-mono" value={value.header_name} placeholder="X-API-Key" onChange={(e) => set({ header_name: e.target.value })} />
          </label>
          <label className="block">
            <span className="ui-label">值</span>
            <input className="ui-input" type="password" autoComplete="new-password" value={value.secret} placeholder={secretPh} onChange={(e) => set({ secret: e.target.value })} />
          </label>
        </div>
      )}
      {value.auth_type !== 'none' && <div className="text-[11.5px] text-muted-soft">凭据只加密保存在 Dashbord 后端，由代理注入，浏览器和连接器界面都拿不到明文。</div>}
    </div>
  )
}

interface LaunchState {
  /** generate = 「为它创建服务」: the panel below writes & binds the service itself. */
  mode: 'external' | 'service' | 'generate'
  ref: ConnectorServiceRefInfo
}

/** Initial launch choice from this device's configuration. */
const launchOf = (c: DynamicConnectorInfo): LaunchState => ({
  mode: c.local?.generated ? 'generate' : c.local?.runtime_mode === 'service' ? 'service' : 'external',
  ref: c.local?.service_ref && !c.local.generated ? { ...c.local.service_ref } : c.services?.[0] ? { ...c.services[0] } : c.install_hints?.services?.[0] ? { ...c.install_hints.services[0] } : emptyRef(),
})

const emptyRef = (): ConnectorServiceRefInfo => ({ kind: 'systemd', scope: 'user', ref: '', name: '' })

function LaunchFields({
  value,
  onChange,
  suggestions,
  generate,
}: {
  value: LaunchState
  onChange: (v: LaunchState) => void
  suggestions?: ConnectorServiceRefInfo[]
  /** The 「为它创建服务」 panel; offered only for an existing registration on a supported OS. */
  generate?: ReactNode
}) {
  const set = (patch: Partial<LaunchState>) => onChange({ ...value, ...patch })
  const setRef = (patch: Partial<ConnectorServiceRefInfo>) => set({ ref: { ...value.ref, ...patch } })
  const opt = (mode: LaunchState['mode'], title: string, desc: string) => (
    <label
      className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 transition ${value.mode === mode ? 'border-primary bg-primary-soft/40' : 'border-hairline hover:border-hairline-strong'}`}
    >
      <input type="radio" className="mt-0.5" checked={value.mode === mode} onChange={() => set({ mode })} />
      <span className="min-w-0">
        <span className="block text-[12.5px] font-medium text-ink">{title}</span>
        <span className="mt-0.5 block text-[12px] leading-relaxed text-muted">{desc}</span>
      </span>
    </label>
  )
  return (
    <div className="space-y-2">
      <div className={`grid grid-cols-1 gap-2 sm:grid-cols-2 ${generate ? 'xl:grid-cols-3' : ''}`}>
        {opt('external', '自行管理', '程序由你自己运行（docker compose、NAS、远程服务器…），Dashbord 只做探活。')}
        {opt('service', '绑定本机系统服务', '程序已注册为 systemd / launchd / brew / docker 服务，可在面板里启动、停止、重启。')}
        {generate && opt('generate', '为它创建服务', '本机只有可执行文件：生成 systemd 用户服务 / LaunchAgent 并绑定，进程归系统管理。')}
      </div>
      {value.mode === 'generate' && generate}
      {value.mode === 'service' && (
        <div className="space-y-2 rounded-lg border border-hairline-soft p-3">
          {!!suggestions?.length && (
            <div className="flex flex-wrap gap-1.5">
              {suggestions.map((s) => (
                <button
                  key={s.kind + s.ref}
                  type="button"
                  onClick={() => set({ ref: { ...s } })}
                  className={`rounded-full border px-2.5 py-0.5 text-[11.5px] ${value.ref.ref === s.ref && value.ref.kind === s.kind ? 'border-primary text-primary' : 'border-hairline text-body hover:border-hairline-strong'}`}
                >
                  {s.name || s.ref} · {s.kind}
                </button>
              ))}
            </div>
          )}
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-[110px_100px_1fr]">
            <select className="ui-select" value={value.ref.kind} onChange={(e) => setRef({ kind: e.target.value })} aria-label="服务类型">
              <option value="systemd">systemd</option>
              <option value="launchd">launchd</option>
              <option value="brew">brew</option>
              <option value="docker">docker</option>
            </select>
            <select className="ui-select" value={value.ref.scope} onChange={(e) => setRef({ scope: e.target.value })} aria-label="服务范围">
              <option value="user">用户级</option>
              <option value="system">系统级</option>
            </select>
            <input
              className="ui-input col-span-2 font-mono sm:col-span-1"
              value={value.ref.ref}
              placeholder={value.ref.kind === 'docker' ? '容器名' : value.ref.kind === 'brew' ? 'formula' : value.ref.kind === 'launchd' ? 'com.example.tool' : 'my-tool.service'}
              onChange={(e) => setRef({ ref: e.target.value, name: '' })}
            />
          </div>
        </div>
      )}
    </div>
  )
}

const launchBody = (l: LaunchState) =>
  l.mode === 'generate'
    ? {} // bound by the generator itself
    : l.mode === 'service'
      ? { runtime_mode: 'service', service_ref: { ...l.ref, ref: l.ref.ref.trim() } }
      : { runtime_mode: 'external', clear_service: true }

// ---------------------------------------------------------------- 为它创建服务

interface GenSupport {
  supported: boolean
  kind?: string
  message?: string
}
let genSupport: Promise<GenSupport> | null = null
function useGenSupport(): GenSupport | null {
  const [v, setV] = useState<GenSupport | null>(null)
  useEffect(() => {
    genSupport ||= dyn<GenSupport>('/service-unit').catch(() => ({ supported: false, message: '无法读取本机服务能力' }))
    let live = true
    void genSupport.then((s) => live && setV(s))
    return () => {
      live = false
    }
  }, [])
  return v
}

const linesOf = (s: string) =>
  s
    .split('\n')
    .map((x) => x.trim())
    .filter(Boolean)

/** Prefill from the manifest's github_release hint (bin + args), if any. */
function hintedSpec(c: DynamicConnectorInfo): ConnectorServiceSpec {
  const gr = c.install_hints?.install?.methods?.find((m) => m.kind === 'github_release')
  return { exec: gr?.bin ? `~/.local/bin/${gr.bin}` : '', args: gr?.args || [], autostart: true }
}

/**
 * Generates a service for this connector's program on this device and binds it. The
 * process then belongs to systemd / launchd; Dashbord only starts / stops it on request.
 */
function ServiceGenPanel({ c, onNotify }: { c: DynamicConnectorInfo; onNotify: (msg: string, isError?: boolean) => void }) {
  const support = useGenSupport()
  const { confirm } = useShell()
  const spec = c.local?.service_spec
  const init = spec || hintedSpec(c)
  const [exec, setExec] = useState(init.exec)
  const [args, setArgs] = useState((init.args || []).join('\n'))
  const [workDir, setWorkDir] = useState(init.work_dir || '')
  const [env, setEnv] = useState(
    Object.entries(init.env || {})
      .map(([k, v]) => `${k}=${v}`)
      .join('\n'),
  )
  const [autostart, setAutostart] = useState(init.autostart)
  const [start, setStart] = useState(true)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')

  if (!support) return null
  if (!support.supported) return <div className="rounded-lg border border-hairline-soft p-3 text-[12px] text-muted">{support.message}</div>

  const envMap = () => {
    const out: Record<string, string> = {}
    for (const line of linesOf(env)) {
      const i = line.indexOf('=')
      if (i <= 0) throw new Error(`环境变量格式应为 KEY=VALUE：${line}`)
      out[line.slice(0, i).trim()] = line.slice(i + 1)
    }
    return out
  }
  const save = async () => {
    setBusy('save')
    setError('')
    try {
      const v = await dyn<DynamicConnectorInfo & { note?: string }>(`/${enc(c.id)}/service-unit`, 'PUT', {
        exec: exec.trim(),
        args: args.split('\n').filter((a) => a.trim() !== ''),
        work_dir: workDir.trim(),
        env: envMap(),
        autostart,
        start,
      })
      putConnector(v)
      onNotify(v.note || '已生成服务')
      setTimeout(() => void refreshConnectors(), 2500)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
    }
  }
  const remove = () =>
    confirm({
      title: `删除生成的服务 ${spec?.ref}？`,
      description: '会停止这个服务并删除 Dashbord 生成的服务文件，连接器改为「自行管理」。程序文件和它的数据不受影响。',
      confirmLabel: '停止并删除',
      danger: true,
      onConfirm: async () => {
        try {
          putConnector(await dyn<DynamicConnectorInfo>(`/${enc(c.id)}/service-unit`, 'DELETE'))
          onNotify('已删除生成的服务')
        } catch (e: any) {
          onNotify(e.message, true)
        }
      },
    })

  return (
    <div className="space-y-3 rounded-lg border border-hairline-soft p-3">
      {spec?.ref && (
        <div className="flex flex-wrap items-start justify-between gap-2 rounded-lg bg-surface-strong/50 p-2.5">
          <div className="min-w-0 text-[12px]">
            <div className="flex items-center gap-1.5 font-medium text-ink">
              <FileCode2 className="h-3.5 w-3.5 shrink-0" />
              已生成 {spec.kind === 'launchd' ? 'LaunchAgent' : 'systemd 用户服务'} <span className="truncate font-mono">{spec.ref}</span>
            </div>
            {spec.files?.map((f) => (
              <div key={f} className="mt-0.5 break-all font-mono text-[11px] text-muted">
                {f}
              </div>
            ))}
          </div>
          <button type="button" className="ui-btn text-tone-error hover:bg-tone-error-soft" disabled={!!busy} onClick={remove}>
            <Trash2 className="h-3.5 w-3.5" /> 删除服务
          </button>
        </div>
      )}
      <label className="block">
        <span className="ui-label">可执行文件</span>
        <input className="ui-input font-mono" value={exec} placeholder="~/.local/bin/my-tool" onChange={(e) => setExec(e.target.value)} />
      </label>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label className="block">
          <span className="ui-label">参数（每行一个，不经过 shell）</span>
          <textarea className="ui-input min-h-[76px] font-mono" rows={3} value={args} placeholder={'serve\n--addr\n127.0.0.1:9090'} onChange={(e) => setArgs(e.target.value)} />
        </label>
        <label className="block">
          <span className="ui-label">环境变量（KEY=VALUE，每行一个）</span>
          <textarea className="ui-input min-h-[76px] font-mono" rows={3} value={env} placeholder="MY_TOOL_TOKEN=…" onChange={(e) => setEnv(e.target.value)} />
        </label>
      </div>
      <label className="block">
        <span className="ui-label">工作目录（可选，默认为可执行文件所在目录）</span>
        <input className="ui-input font-mono" value={workDir} onChange={(e) => setWorkDir(e.target.value)} />
      </label>
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[12px] text-body">
        <label className="flex items-center gap-2">
          <Switch checked={autostart} onChange={setAutostart} label="开机自动启动" />
          {support.kind === 'launchd' ? '登录时自动启动' : '开机自动启动'}
        </label>
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={start} onChange={(e) => setStart(e.target.checked)} />
          保存后立即{spec?.ref ? '重启' : '启动'}
        </label>
      </div>
      <div className="text-[11.5px] leading-relaxed text-muted-soft">
        环境变量写入权限为 0600 的独立文件，只保存在这台设备，不会同步。如果程序现在正手动运行，请先停止它，以免端口冲突。
      </div>
      {error && <ErrorLine msg={error} />}
      <div className="flex justify-end">
        <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || !exec.trim()} onClick={save}>
          {busy === 'save' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          {spec?.ref ? '重新生成' : '生成服务'}
        </button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- add wizard

type WizardStep = 'connect' | 'preview' | 'launch'

interface ProbeResult {
  manifest: ProbedManifest
  inferred_scope: 'shared' | 'per_device'
  suggested_id: string
  id_conflict?: string
  perm_labels: Record<string, string>
  base_url: string
}

/** ＋ 添加外部连接器: address & auth → probe → preview (ID, scope, permissions) → how it runs. */
/**
 * 添加外部连接器: install a managed connector (GitHub release / local archive, run by the panel)
 * or connect a program that already runs somewhere (remote address).
 */
export function AddConnectorWizard(props: { onDone: (id: string) => void; onCancel: () => void; onNotify: (msg: string, isError?: boolean) => void }) {
  const [source, setSource] = useState<ConnectorAddSource>('github')
  return (
    <div className="space-y-4 text-xs">
      <Suspense fallback={<Loader2 className="h-4 w-4 animate-spin text-muted" />}>
        <ConnectorSourceTabs value={source} onChange={setSource} />
        {source === 'remote' ? (
          <RemoteConnectorWizard {...props} />
        ) : (
          <div className="space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-ink">
              <Plug className="h-4 w-4 text-primary" /> {source === 'github' ? '从 GitHub 安装托管连接器' : '导入本地压缩包'}
            </div>
            <ManagedInstallWizard key={source} source={source} onDone={props.onDone} onCancel={props.onCancel} onNotify={props.onNotify} />
          </div>
        )}
      </Suspense>
    </div>
  )
}

function RemoteConnectorWizard({ onDone, onCancel, onNotify }: { onDone: (id: string) => void; onCancel: () => void; onNotify: (msg: string, isError?: boolean) => void }) {
  const { privateNet } = usePlugins()
  const [step, setStep] = useState<WizardStep>('connect')
  const [baseURL, setBaseURL] = useState('')
  const [manifestPath, setManifestPath] = useState('')
  const [auth, setAuth] = useState<AuthState>({ auth_type: 'none', username: '', header_name: '', secret: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [probe, setProbe] = useState<ProbeResult | null>(null)
  const [id, setId] = useState('')
  const [scope, setScope] = useState<'shared' | 'per_device'>('shared')
  const [grants, setGrants] = useState<Set<string>>(new Set())
  const [launch, setLaunch] = useState<LaunchState>({ mode: 'external', ref: emptyRef() })

  const connBody = () => ({ base_url: baseURL.trim(), manifest_path: manifestPath.trim() || undefined, ...authBody(auth) })

  const runProbe = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await dyn<ProbeResult>('/probe', 'POST', connBody())
      setProbe(r)
      setId(r.id_conflict ? `${r.suggested_id}-2` : r.suggested_id)
      setScope(r.inferred_scope)
      setGrants(new Set([...r.manifest.permissions, ...r.manifest.host_permissions.map((h) => 'h:' + h)]))
      const svc = r.manifest.services?.[0]
      setLaunch({ mode: 'external', ref: svc ? { ...svc } : emptyRef() })
      setStep('preview')
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  const idError = !ID_RE.test(id) ? 'ID 需为 2–48 位小写字母、数字或短横线' : probe?.id_conflict && id === probe.suggested_id ? probe.id_conflict : ''

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const { perms, hosts } = splitChecked(grants)
      const v = await dyn<DynamicConnectorInfo>('', 'POST', { ...connBody(), id, scope, granted_perms: perms, granted_hosts: hosts, ...launchBody(launch) })
      putConnector(v)
      onNotify(`已添加外部连接器 ${v.name}`)
      onDone(v.id)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  const m = probe?.manifest
  const steps: [WizardStep, string][] = [
    ['connect', '连接'],
    ['preview', '预览'],
    ['launch', '运行方式'],
  ]
  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-sm font-semibold text-ink">
          <Plug className="h-4 w-4 text-primary" /> 添加外部连接器
        </div>
        <ol className="flex items-center gap-1 text-[11.5px]">
          {steps.map(([s, label], i) => {
            const idx = steps.findIndex(([x]) => x === step)
            return (
              <li key={s} className={`flex items-center gap-1 ${i <= idx ? 'text-ink' : 'text-muted-soft'}`}>
                <span className={`flex h-4 w-4 items-center justify-center rounded-full text-[10px] ${i < idx ? 'bg-tone-ok-soft text-tone-ok' : i === idx ? 'bg-primary text-on-primary' : 'bg-surface-strong'}`}>
                  {i < idx ? <Check className="h-2.5 w-2.5" /> : i + 1}
                </span>
                {label}
                {i < steps.length - 1 && <span className="mx-0.5 text-muted-soft">›</span>}
              </li>
            )
          })}
        </ol>
      </div>

      {step === 'connect' && (
        <>
          <div className="text-[12px] leading-relaxed text-muted">
            外部程序自己托管界面与数据，只需提供一份 <code className="font-mono">/.well-known/dashbord-connector.json</code> 清单。面板经同源代理访问它，程序无需开放公网或配置 CORS。只接入你自己运行或信任的程序。
          </div>
          {!privateNet && <ErrorLine msg="当前为服务器模式且未放开内网访问：本机（127.0.0.1 / localhost）与局域网地址会被拒绝。" />}
          <label className="block">
            <span className="ui-label">程序地址</span>
            <input className="ui-input font-mono" autoFocus value={baseURL} placeholder="http://127.0.0.1:9090" onChange={(e) => setBaseURL(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && baseURL.trim() && !busy && runProbe()} />
          </label>
          <AuthFields value={auth} onChange={setAuth} />
          <details className="group">
            <summary className="cursor-pointer select-none text-[12px] text-muted hover:text-ink">高级：自定义清单路径</summary>
            <input className="ui-input mt-2 font-mono" value={manifestPath} placeholder="/.well-known/dashbord-connector.json" onChange={(e) => setManifestPath(e.target.value)} />
          </details>
        </>
      )}

      {step === 'preview' && m && probe && (
        <>
          <div className="rounded-xl border border-hairline p-3.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[14px] font-semibold text-ink">{m.name}</span>
              <Tag mono>v{m.version}</Tag>
              <Tag mono>{m.id}</Tag>
            </div>
            {m.description && <div className="mt-1 text-[12.5px] text-muted">{m.description}</div>}
            <div className="mt-2.5">
              <Contributions m={m} />
            </div>
            <div className="mt-2 break-all font-mono text-[11.5px] text-muted-soft">{probe.base_url}</div>
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="block">
              <span className="ui-label">连接器 ID</span>
              <input className="ui-input font-mono" value={id} onChange={(e) => setId(e.target.value.trim())} />
              <span className={`mt-1 block text-[11.5px] ${idError ? 'text-tone-error' : 'text-muted'}`}>{idError || '用于页面地址与多端同步；同一程序接多个实例时用别名，如 ' + m.id + '-nas'}</span>
            </label>
            <div>
              <span className="ui-label">多端同步方式</span>
              <select className="ui-select" value={scope} onChange={(e) => setScope(e.target.value as typeof scope)}>
                <option value="shared">共享实例：所有设备访问同一个地址</option>
                <option value="per_device">每机一份：每台设备各自运行</option>
              </select>
              <span className="mt-1 block text-[11.5px] text-muted">
                {scope === 'shared' ? '其他设备同步后，确认一次即可使用同一地址。' : '其他设备同步后需要各自安装并填写本机地址。'}
                {probe.inferred_scope === 'per_device' && scope === 'shared' && <span className="text-tone-warn"> 本机地址在其他设备上指向它们自己。</span>}
              </span>
            </div>
          </div>
          <div>
            <span className="ui-label">请求的面板权限</span>
            <PermChecklist
              perms={m.permissions}
              hosts={m.host_permissions}
              labels={probe.perm_labels}
              checked={grants}
              onToggle={(k) => setGrants((s) => (s.has(k) ? new Set([...s].filter((x) => x !== k)) : new Set([...s, k])))}
              empty="不需要额外的面板权限（只访问它自己的程序）"
            />
          </div>
          {(m.install?.methods?.length || m.homepage) && (
            <details>
              <summary className="cursor-pointer select-none text-[12px] text-muted hover:text-ink">安装提示（其他设备会看到）</summary>
              <div className="mt-2">
                <InstallHintsPanel id={id || m.id} hints={{ homepage: m.homepage, install: m.install }} />
              </div>
            </details>
          )}
        </>
      )}

      {step === 'launch' && m && (
        <>
          <div className="text-[12px] leading-relaxed text-muted">程序的进程不归 Dashbord 管：停用或删除连接器只会断开接入，不会停止程序。启停只经你在本机绑定的系统服务。</div>
          <LaunchFields value={launch} onChange={setLaunch} suggestions={m.services} />
        </>
      )}

      {error && <ErrorLine msg={error} />}

      <div className="flex flex-col-reverse gap-2 border-t border-hairline-soft pt-4 sm:flex-row sm:justify-between">
        <button type="button" className="ui-btn" onClick={() => (step === 'connect' ? onCancel() : setStep(step === 'launch' ? 'preview' : 'connect'))}>
          {step === 'connect' ? '取消' : (
            <>
              <ArrowLeft className="h-3.5 w-3.5" /> 上一步
            </>
          )}
        </button>
        {step === 'connect' && (
          <button type="button" className="ui-btn ui-btn-primary" disabled={!baseURL.trim() || busy} onClick={runProbe}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            探测清单
          </button>
        )}
        {step === 'preview' && (
          <button type="button" className="ui-btn ui-btn-primary" disabled={!!idError} onClick={() => setStep('launch')}>
            下一步
          </button>
        )}
        {step === 'launch' && (
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || (launch.mode === 'service' && !launch.ref.ref.trim())} onClick={submit}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            完成添加
          </button>
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- enable on this device / re-confirm trust

interface TrustPreview {
  manifest: ProbedManifest
  effective_url: string
  new_perms: string[]
  new_hosts: string[]
  perm_labels: Record<string, string>
}

/**
 * Enables a registration on this device, or re-confirms trust after its address or identity
 * changed: probe this device's address, check the manifest identity, approve new
 * permissions — nothing loads before the user confirms here.
 */
function TrustFlow({ c, onDone, onNotify }: { c: DynamicConnectorInfo; onDone: () => void; onNotify: (msg: string, isError?: boolean) => void }) {
  const perDevice = c.scope === 'per_device'
  const [override, setOverride] = useState(c.local?.override_base_url || (perDevice ? c.base_url : ''))
  const [useOverride, setUseOverride] = useState(perDevice || !!c.local?.override_base_url)
  const [launch, setLaunch] = useState<LaunchState>(() => launchOf(c))
  const [preview, setPreview] = useState<TrustPreview | null>(null)
  const [grants, setGrants] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const first = c.local_state === 'pending_local'

  const body = (confirm: boolean) => {
    const { perms, hosts } = splitChecked(grants)
    return {
      override_base_url: useOverride ? override.trim() : '',
      ...(first ? launchBody(launch) : {}),
      confirm,
      granted_perms: perms,
      granted_hosts: hosts,
    }
  }
  const check = async () => {
    setBusy(true)
    setError('')
    try {
      const p = await dyn<TrustPreview>(`/${enc(c.id)}/trust`, 'POST', body(false))
      setPreview(p)
      setGrants(new Set([...p.new_perms, ...p.new_hosts.map((h) => 'h:' + h)]))
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }
  const confirm = async () => {
    setBusy(true)
    setError('')
    try {
      const v = await dyn<DynamicConnectorInfo>(`/${enc(c.id)}/trust`, 'POST', body(true))
      putConnector(v)
      onNotify(`已在本机启用 ${v.name}`)
      onDone()
    } catch (e: any) {
      setError(e.message)
      setPreview(null)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-3">
      {perDevice ? (
        <label className="block">
          <span className="ui-label">这台设备上的程序地址</span>
          <input className="ui-input font-mono" value={override} placeholder={c.base_url} onChange={(e) => (setOverride(e.target.value), setPreview(null))} />
          <span className="mt-1 block text-[11.5px] text-muted">每机一份：每台设备各自运行这个程序。已预填登记时的默认地址。</span>
        </label>
      ) : (
        <div className="space-y-2">
          <div className="text-[12px] text-muted">
            共享实例地址 <span className="break-all font-mono text-body">{c.base_url}</span>
          </div>
          <label className="flex items-center gap-2 text-[12px] text-body">
            <input type="checkbox" checked={useOverride} onChange={(e) => (setUseOverride(e.target.checked), setPreview(null))} />
            这台设备用其他地址访问（例如经组网 VPN 或内网域名）
          </label>
          {useOverride && <input className="ui-input font-mono" value={override} placeholder="http://nas.tailnet:9090" onChange={(e) => (setOverride(e.target.value), setPreview(null))} />}
        </div>
      )}
      {first && perDevice && <InstallHintsPanel id={c.id} hints={c.install_hints} connector={c} />}
      {first && (
        <LaunchFields value={launch} onChange={setLaunch} suggestions={c.install_hints?.services} generate={<ServiceGenPanel c={c} onNotify={onNotify} />} />
      )}

      {preview && (
        <div className="space-y-2.5 rounded-lg border border-hairline p-3">
          <div className="flex items-center gap-2 text-[12.5px] text-tone-ok">
            <ShieldCheck className="h-4 w-4" /> 身份核对通过：{preview.manifest.name} <span className="font-mono text-[11.5px]">v{preview.manifest.version}</span>
          </div>
          <div className="break-all font-mono text-[11.5px] text-muted">{preview.effective_url}</div>
          {(preview.new_perms.length > 0 || preview.new_hosts.length > 0) && (
            <div>
              <div className="mb-1 text-[12px] font-medium text-ink">尚未批准的权限</div>
              <PermChecklist
                perms={preview.new_perms}
                hosts={preview.new_hosts}
                labels={preview.perm_labels}
                checked={grants}
                onToggle={(k) => setGrants((s) => (s.has(k) ? new Set([...s].filter((x) => x !== k)) : new Set([...s, k])))}
              />
            </div>
          )}
          <div className="text-[11.5px] text-muted-soft">确认后，这台设备会加载该程序提供的界面代码（与面板同源运行）。</div>
        </div>
      )}
      {error && <ErrorLine msg={error} />}
      <div className="flex flex-wrap justify-end gap-2">
        {!preview ? (
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || (useOverride && !override.trim()) || (first && launch.mode === 'service' && !launch.ref.ref.trim())} onClick={check}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            探测并核对身份
          </button>
        ) : (
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={confirm}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {first ? '在本机启用' : '确认信任'}
          </button>
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- service runtime

const RUNTIME_LABEL: Record<string, { label: string; tone: Tone }> = {
  running: { label: '运行中', tone: 'ok' },
  stopped: { label: '已停止', tone: 'neutral' },
  failed: { label: '失败', tone: 'error' },
  not_installed: { label: '未安装', tone: 'warn' },
  unknown: { label: '未知', tone: 'neutral' },
}

export function ConnectorServiceControls({ c, compact, onNotify }: { c: DynamicConnectorInfo; compact?: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const { confirm } = useShell()
  const [state, setState] = useState<string>('')
  const [busy, setBusy] = useState('')
  const ref = c.local?.runtime_mode === 'service' ? c.local.service_ref : undefined
  const load = () => {
    if (!ref) return
    dyn<{ runtime: { state: string } }>(`/${enc(c.id)}/runtime`)
      .then((r) => setState(r.runtime.state))
      .catch(() => setState('unknown'))
  }
  useEffect(load, [c.id, ref?.ref, c.status.state])
  if (!ref) return null
  const run = async (action: 'start' | 'stop' | 'restart') => {
    setBusy(action)
    try {
      const r = await dyn<{ runtime: { state: string } }>(`/${enc(c.id)}/service`, 'POST', { action })
      setState(r.runtime.state)
      onNotify(`${ref.name || ref.ref}：已${action === 'start' ? '启动' : action === 'stop' ? '停止' : '重启'}`)
      setTimeout(() => void refreshConnectors(), 2500)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const meta = RUNTIME_LABEL[state] || RUNTIME_LABEL.unknown
  const btn = (action: 'start' | 'stop' | 'restart', label: string, Icon: any) => (
    <button
      type="button"
      className="ui-btn"
      disabled={!!busy}
      onClick={() =>
        action === 'stop'
          ? confirm({ title: `停止 ${ref.name || ref.ref}？`, description: '会停止本机上的这个系统服务，连接器随之离线。', confirmLabel: '停止', danger: true, onConfirm: () => run('stop') })
          : run(action)
      }
    >
      {busy === action ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Icon className="h-3.5 w-3.5" />}
      {label}
    </button>
  )
  return (
    <div className={`flex flex-wrap items-center gap-2 ${compact ? 'justify-center' : ''}`}>
      {!compact && (
        <span className="flex min-w-0 items-center gap-2 text-[12px] text-muted">
          <span className="truncate font-mono">{ref.ref}</span>
          {state && <Pill tone={meta.tone}>{meta.label}</Pill>}
        </span>
      )}
      <span className="flex flex-wrap gap-2">
        {state !== 'running' && btn('start', '启动', Play)}
        {btn('restart', '重启', RotateCw)}
        {!compact && state === 'running' && btn('stop', '停止', Square)}
      </span>
    </div>
  )
}

// ---------------------------------------------------------------- detail

export function DynamicConnectorDetail({ c, onRemoved, onNotify }: { c: DynamicConnectorInfo; onRemoved: () => void; onNotify: (msg: string, isError?: boolean) => void }) {
  const { confirm } = useShell()
  const { connectorPermLabels } = usePlugins()
  const [busy, setBusy] = useState('')
  const pending = c.local_state === 'pending_local' || c.local_state === 'pending_trust'
  const managed = c.runtime_mode === 'managed'

  const act = async (key: string, fn: () => Promise<DynamicConnectorInfo | void>, ok?: string) => {
    setBusy(key)
    try {
      const v = await fn()
      if (v) putConnector(v)
      if (ok) onNotify(ok)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy('')
    }
  }

  const setEnabled = (on: boolean) =>
    act('enabled', () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/local`, 'PUT', { enabled: on }), on ? `已在本机启用 ${c.name}` : managed ? `已停用 ${c.name}，托管进程已停止` : `已停用 ${c.name}（程序仍在运行）`)

  const remove = () =>
    confirm({
      title: `删除外部连接器「${c.name}」？`,
      description: managed
        ? '会从所有同步的设备上移除这条登记，并在本机停止托管进程、删除已安装的程序文件和日志。其他设备上已安装的副本在它们下次同步后停止运行。'
        : '会从所有同步的设备上移除这条登记，并清除本机的启用状态与缓存。不会停止或卸载外部程序，它自己的数据也不受影响。',
      options: managed
        ? [{ id: 'purge', label: '同时删除它在本机的专属数据目录', hint: c.managed?.data_dir, defaultChecked: false, danger: true }]
        : c.local?.service_spec?.ref
          ? [{ id: 'service', label: '同时停止并删除这台设备上生成的服务', hint: c.local.service_spec.ref, defaultChecked: false, danger: true }]
          : undefined,
      confirmLabel: '删除',
      danger: true,
      onConfirm: async (checked) => {
        try {
          await dyn(`/${enc(c.id)}${checked.service ? '?remove_service=1' : checked.purge ? '?purge_data=1' : ''}`, 'DELETE')
          await refreshConnectors()
          onNotify(`已删除 ${c.name}`)
          onRemoved()
        } catch (e: any) {
          onNotify(e.message, true)
        }
      },
    })

  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2 text-sm font-semibold text-ink">
            <span className="truncate">{c.name}</span>
            <DynLocalStatePill c={c} />
            <Tag>{SCOPE_LABEL[c.scope]}</Tag>
            {c.version && <Tag mono>v{c.version}</Tag>}
          </div>
          {c.manifest?.description && <div className="mt-1 text-muted">{c.manifest.description}</div>}
          <div className="mt-1 break-all font-mono text-[11.5px] text-muted-soft">
            {managed ? (c.managed?.source === 'github' ? `由面板主进程托管 · github.com/${c.managed?.repo}` : '由面板主进程托管 · 本地压缩包') : c.effective_url || c.base_url}
          </div>
          {c.local_state === 'enabled' && c.status.message && <div className={`mt-1 ${c.status.state === 'error' ? 'text-tone-error' : 'text-muted'}`}>{c.status.message}</div>}
        </div>
        {(c.local_state === 'enabled' || c.local_state === 'disabled') && (
          <label className="flex shrink-0 items-center gap-2 rounded-lg border border-hairline px-3 py-2">
            <Switch checked={c.local_state === 'enabled'} busy={busy === 'enabled'} onChange={setEnabled} label="在本机启用" />
            <span className="font-medium text-ink">在本机启用</span>
          </label>
        )}
      </div>

      {managed && !c.managed?.installed && (
        <Section title="来自其他设备的托管连接器" hint="登记已同步；程序文件、端口与运行时令牌只属于各自的设备">
          <Suspense fallback={<Loader2 className="h-4 w-4 animate-spin text-muted" />}>
            <ManagedPendingPanel c={c} onNotify={onNotify} />
          </Suspense>
        </Section>
      )}

      {pending && !managed && (
        <Section
          title={c.local_state === 'pending_local' ? '来自其他设备的连接器' : '需要重新确认'}
          hint={
            c.local_state === 'pending_local'
              ? c.scope === 'per_device'
                ? '这台设备还没有启用它。它是「每机一份」：请先在本机安装并运行程序，再填写本机地址。'
                : '这台设备还没有启用它。确认地址与身份后才会加载它的界面。'
              : c.trust_reason || '地址或程序身份变化了，为安全起见已暂停加载它的界面。'
          }
        >
          <TrustFlow key={[c.id, c.local_state, c.updated_at, c.local?.service_ref?.ref].join('|')} c={c} onDone={() => void refreshConnectors()} onNotify={onNotify} />
        </Section>
      )}

      {c.local_state === 'enabled' && c.pending_perms.length + c.pending_hosts.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-tone-warn-soft p-3 text-tone-warn">
          <span className="flex items-center gap-2">
            <AlertTriangle className="h-4 w-4 shrink-0" /> 新版本请求了 {c.pending_perms.length + c.pending_hosts.length} 项新权限，批准前这些能力不可用
          </span>
          <button
            type="button"
            className="ui-btn"
            disabled={!!busy}
            onClick={() =>
              act(
                'grant',
                () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/permissions`, 'PUT', { granted_perms: [...c.granted_perms, ...c.pending_perms], granted_hosts: [...c.granted_hosts, ...c.pending_hosts] }),
                '已批准新权限',
              )
            }
          >
            全部批准
          </button>
        </div>
      )}

      {managed && c.managed?.installed && (
        <Section title="本机托管" hint="进程随面板启停；地址、令牌与日志只属于这台设备，不会同步">
          <Suspense fallback={<Loader2 className="h-4 w-4 animate-spin text-muted" />}>
            <ManagedRuntimePanel c={c} onNotify={onNotify} />
          </Suspense>
        </Section>
      )}

      {!managed && c.local_state !== 'pending_local' && c.local && (
        <Section
          title="本机"
          hint="只属于这台设备，不会同步"
          action={
            c.local_state === 'enabled' && (
              <button type="button" className="ui-btn" disabled={!!busy} onClick={() => act('refresh', () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/refresh`, 'POST'), '已刷新清单并重载界面')}>
                {busy === 'refresh' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                刷新清单
              </button>
            )
          }
        >
          <ConnectorServiceControls c={c} onNotify={onNotify} />
          <LocalSettings key={c.local?.service_ref?.ref || ''} c={c} busy={busy} act={act} onNotify={onNotify} />
        </Section>
      )}

      {c.ui_mode === 'iframe' ? (
        <Section title="界面">
          <p className="text-sm text-muted">
            {c.iframe_embeddable
              ? '嵌入它自己的页面。页面运行在隔离的沙箱里，访问不到面板的接口、登录状态和本地数据，所以不需要授予面板权限；它的浏览器本地存储（localStorage、Cookie）也不可用。'
              : '它的清单是 iframe 模式，但没有声明支持在子路径下运行（ui.iframe_base_path_aware），只能直接打开它自己的地址。'}
          </p>
        </Section>
      ) : (
        <Section title="权限" hint="批准结果会同步到其他设备；撤销立即生效">
          <GrantsEditor c={c} labels={connectorPermLabels} busy={busy} act={act} />
        </Section>
      )}

      {!managed && (
        <Section title="连接（同步到所有设备）">
          <PortableSettings key={c.updated_at} c={c} busy={busy} act={act} />
        </Section>
      )}

      {!managed && (c.install_hints?.install || c.install_hints?.homepage) && (
        <Section title="安装提示">
          <InstallHintsPanel id={c.id} hints={c.install_hints} connector={c} />
        </Section>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-4">
        <span className="text-[11.5px] text-muted-soft">
          添加于 {formatTime(c.created_at)}
          {c.local?.manifest_fetched_at && ` · 清单更新于 ${formatTime(c.local.manifest_fetched_at)}`}
        </span>
        <button type="button" className="ui-btn text-tone-error hover:bg-tone-error-soft" onClick={remove}>
          <Trash2 className="h-3.5 w-3.5" /> 删除
        </button>
      </div>
    </div>
  )
}

type Act = (key: string, fn: () => Promise<DynamicConnectorInfo | void>, ok?: string) => Promise<void>

function LocalSettings({ c, busy, act, onNotify }: { c: DynamicConnectorInfo; busy: string; act: Act; onNotify: (msg: string, isError?: boolean) => void }) {
  const [override, setOverride] = useState(c.local?.override_base_url || '')
  const [launch, setLaunch] = useState<LaunchState>(() => launchOf(c))
  const [dev, setDev] = useState(!!c.local?.dev_mode)
  const curMode = launchOf(c).mode
  const dirty =
    override.trim() !== (c.local?.override_base_url || '') ||
    (launch.mode !== curMode && launch.mode !== 'generate') ||
    (launch.mode === 'service' && launch.ref.ref.trim() !== (c.local?.service_ref?.ref || '')) ||
    (launch.mode === 'service' && launch.ref.kind !== (c.local?.service_ref?.kind || 'systemd'))
  return (
    <div className="space-y-3">
      <label className="block">
        <span className="ui-label">{c.scope === 'per_device' ? '本机地址' : '本机覆盖地址（可选）'}</span>
        <input className="ui-input font-mono" value={override} placeholder={c.scope === 'per_device' ? c.base_url : `留空则使用 ${c.base_url}`} onChange={(e) => setOverride(e.target.value)} />
        <span className="mt-1 block text-[11.5px] text-muted">改地址后会重新核对程序身份；不一致时暂停加载界面。</span>
      </label>
      <LaunchFields value={launch} onChange={setLaunch} suggestions={c.services} generate={<ServiceGenPanel c={c} onNotify={onNotify} />} />
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label className="flex items-center gap-2 text-[12px] text-body">
          <Switch
            checked={dev}
            busy={busy === 'dev'}
            onChange={(v) => {
              setDev(v)
              void act('dev', () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/local`, 'PUT', { dev_mode: v }), v ? '开发模式：界面资源不缓存' : '已关闭开发模式')
            }}
            label="开发模式"
          />
          开发模式（界面资源不缓存）
        </label>
        <button
          type="button"
          className="ui-btn ui-btn-primary"
          disabled={!dirty || !!busy || (launch.mode === 'service' && !launch.ref.ref.trim())}
          onClick={() => act('local', () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/local`, 'PUT', { override_base_url: override.trim(), ...launchBody(launch) }), '已保存本机设置')}
        >
          {busy === 'local' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存本机设置
        </button>
      </div>
    </div>
  )
}

function GrantsEditor({ c, labels, busy, act }: { c: DynamicConnectorInfo; labels: Record<string, string>; busy: string; act: Act }) {
  const declaredPerms = c.manifest?.permissions || c.granted_perms
  const declaredHosts = c.manifest?.host_permissions || c.granted_hosts
  const granted = useMemo(() => new Set([...c.granted_perms, ...c.granted_hosts.map((h) => 'h:' + h)]), [c.granted_perms, c.granted_hosts])
  const toggle = (k: string) => {
    const next = new Set(granted)
    if (next.has(k)) next.delete(k)
    else next.add(k)
    const { perms, hosts } = splitChecked(next)
    void act('grants', () => dyn<DynamicConnectorInfo>(`/${enc(c.id)}/permissions`, 'PUT', { granted_perms: perms, granted_hosts: hosts }), granted.has(k) ? '已撤销权限' : '已批准权限')
  }
  return (
    <div className={busy === 'grants' ? 'pointer-events-none opacity-60' : ''}>
      <PermChecklist perms={declaredPerms} hosts={declaredHosts} labels={labels} checked={granted} onToggle={toggle} empty={c.manifest ? '清单没有请求面板权限' : '本机还没有拉取过清单'} />
    </div>
  )
}

function PortableSettings({ c, busy, act }: { c: DynamicConnectorInfo; busy: string; act: Act }) {
  const [name, setName] = useState(c.name)
  const [scope, setScope] = useState(c.scope)
  const [baseURL, setBaseURL] = useState(c.base_url)
  const [manifestPath, setManifestPath] = useState(c.manifest_path)
  const [auth, setAuth] = useState<AuthState>({ auth_type: c.auth_type, username: c.auth_settings.username || '', header_name: c.auth_settings.header_name || '', secret: '' })
  const save = () =>
    act(
      'portable',
      () =>
        dyn<DynamicConnectorInfo>(`/${enc(c.id)}`, 'PUT', {
          name: name.trim(),
          scope,
          base_url: baseURL.trim(),
          manifest_path: manifestPath.trim(),
          ...authBody(auth),
          auth_settings: { username: auth.username.trim(), header_name: auth.header_name.trim() },
        }),
      '已保存，其他设备会在下次同步时收到',
    )
  return (
    <div className="space-y-3">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label className="block">
          <span className="ui-label">名称</span>
          <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <div>
          <span className="ui-label">同步方式</span>
          <select className="ui-select" value={scope} onChange={(e) => setScope(e.target.value as typeof scope)}>
            <option value="shared">共享实例</option>
            <option value="per_device">每机一份</option>
          </select>
        </div>
      </div>
      <label className="block">
        <span className="ui-label">{scope === 'shared' ? '共享地址' : '默认地址（其他设备预填）'}</span>
        <input className="ui-input font-mono" value={baseURL} onChange={(e) => setBaseURL(e.target.value)} />
        {scope === 'shared' && <span className="mt-1 block text-[11.5px] text-muted">修改后，其他设备需要重新确认才会继续加载它的界面。</span>}
      </label>
      <label className="block">
        <span className="ui-label">清单路径</span>
        <input className="ui-input font-mono" value={manifestPath} onChange={(e) => setManifestPath(e.target.value)} />
      </label>
      <AuthFields value={auth} onChange={setAuth} secretSaved={c.secrets_set.length > 0} />
      <div className="flex justify-end">
        <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || !baseURL.trim()} onClick={save}>
          {busy === 'portable' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存
        </button>
      </div>
    </div>
  )
}

/** Sidebar entry of a dynamic connector in the extension center list. */
export function DynamicConnectorListItem({ c, active, onSelect }: { c: DynamicConnectorInfo; active: boolean; onSelect: () => void }) {
  return (
    <button
      type="button"
      onClick={onSelect}
      className={`shrink-0 rounded-lg px-3 py-2 text-left text-xs transition md:w-full ${active ? 'bg-surface-strong text-ink' : 'text-body hover:bg-surface-strong'}`}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="truncate font-semibold">{c.name}</span>
        <span className="hidden md:inline-flex">
          <DynLocalStatePill c={c} />
        </span>
        <span className="md:hidden">
          {c.local_state === 'enabled' ? (
            c.status.state === 'ok' ? <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" /> : <AlertTriangle className="h-3.5 w-3.5 text-tone-error" />
          ) : c.local_state !== 'disabled' ? (
            <span className="h-2 w-2 rounded-full bg-tone-info-bright" />
          ) : null}
        </span>
      </div>
      <div className="mt-0.5 hidden truncate text-[11px] text-muted md:block">{c.runtime_mode === 'managed' ? `面板托管 · ${c.managed?.source === 'github' ? 'GitHub' : '本地压缩包'}` : `${SCOPE_LABEL[c.scope]} · 外部程序`}</div>
    </button>
  )
}
