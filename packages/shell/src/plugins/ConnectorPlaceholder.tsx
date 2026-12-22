import { lazy, Suspense, useState } from 'react'
import { AlertTriangle, Loader2, Plug, RefreshCw, ShieldAlert, WifiOff } from 'lucide-react'
import { api, formatTime } from './host'
import { useShell } from './host'
import { putConnector } from './store'
import type { DynamicConnectorInfo } from './types'

// Only needed while a connector is pending or offline: keep the connector management UI out of the entry bundle.
const ConnectorServiceControls = lazy(() => import('./DynamicConnectors').then((m) => ({ default: m.ConnectorServiceControls })))
const InstallHintsPanel = lazy(() => import('./DynamicConnectors').then((m) => ({ default: m.InstallHintsPanel })))

/*
 * Host-rendered states of a dynamic external connector: no external code is loaded
 * while a connector is pending on this device, waiting for re-confirmation, or offline.
 */

/** Whether the connector's own UI can be mounted right now. */
export function connectorReady(c?: DynamicConnectorInfo): boolean {
  return !!c && c.local_state === 'enabled' && c.status.state === 'ok' && !!c.manifest
}

function useRetry(c: DynamicConnectorInfo) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  const retry = async () => {
    setBusy(true)
    try {
      putConnector(await api<DynamicConnectorInfo>(`/api/connectors/dynamic/${encodeURIComponent(c.id)}/refresh`, { method: 'POST' }))
    } catch (e: any) {
      notify(`${c.name} 仍不可用：${e.message}`, true)
    } finally {
      setBusy(false)
    }
  }
  return { busy, retry }
}

/** Full-page placeholder; null when the connector's UI should be shown. */
export function ConnectorPagePlaceholder({ c }: { c: DynamicConnectorInfo }) {
  const { openConnectors, notify } = useShell()
  const { busy, retry } = useRetry(c)
  const open = () => openConnectors(`connector:${c.id}`)
  let icon = Plug
  let title = ''
  let body: React.ReactNode = null
  let actions: React.ReactNode = null
  switch (c.local_state) {
    case 'pending_local':
      icon = Plug
      title = '来自其他设备的外部连接器'
      body = (
        <>
          <p>
            「{c.name}」是在另一台设备上添加的（{c.scope === 'shared' ? '共享实例' : '每机一份'}）。这台设备还没有启用它，所以不会访问它的地址、也不会加载它的界面。
          </p>
          {c.scope === 'per_device' && (
            <div className="mt-3 text-left">
              <Suspense fallback={null}><InstallHintsPanel id={c.id} hints={c.install_hints} connector={c} /></Suspense>
            </div>
          )}
        </>
      )
      actions = (
        <button type="button" className="ui-btn ui-btn-primary" onClick={open}>
          在本机启用
        </button>
      )
      break
    case 'pending_trust':
      icon = ShieldAlert
      title = '需要重新确认'
      body = <p>{c.trust_reason || '地址或程序身份发生了变化。'}为安全起见已暂停加载它的界面，请确认后继续。</p>
      actions = (
        <button type="button" className="ui-btn ui-btn-primary" onClick={open}>
          去确认
        </button>
      )
      break
    case 'disabled':
      title = '已在本机停用'
      body = <p>程序本身不受影响。</p>
      actions = (
        <button type="button" className="ui-btn" onClick={open}>
          打开扩展中心
        </button>
      )
      break
    case 'enabled':
      if (c.status.state === 'ok' && c.manifest) return null
      if (c.status.state !== 'error') {
        return (
          <div className="flex h-40 items-center justify-center text-muted">
            <Loader2 className="h-5 w-5 animate-spin" />
          </div>
        )
      }
      icon = WifiOff
      title = `${c.name} 暂时无法连接`
      body = (
        <>
          <p className="break-words">{c.status.message || '程序没有响应。'}</p>
          <p className="mt-1 break-all font-mono text-[12px] text-muted-soft">
            {c.effective_url}
            {c.status.checked_at && ` · ${formatTime(c.status.checked_at)} 检查`}
          </p>
          <p className="mt-1 text-[12px] text-muted-soft">恢复后会自动加载界面。</p>
        </>
      )
      actions = (
        <div className="flex flex-col items-center gap-2">
          <Suspense fallback={null}><ConnectorServiceControls c={c} compact onNotify={(m, err) => notify(m, err)} /></Suspense>
          <div className="flex flex-wrap justify-center gap-2">
            <button type="button" className="ui-btn" disabled={busy} onClick={retry}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              立即重试
            </button>
            <button type="button" className="ui-btn" onClick={open}>
              打开配置
            </button>
          </div>
        </div>
      )
      break
  }
  const Icon = icon
  return (
    <div className="ui-card mx-auto flex max-w-xl flex-col items-center px-5 py-10 text-center sm:px-8 sm:py-12">
      <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-hairline bg-surface text-muted shadow-sm">
        <Icon className="h-5 w-5" strokeWidth={1.8} />
      </div>
      <div className="mt-4 text-sm font-semibold text-ink">{title}</div>
      <div className="mt-1.5 w-full text-[13px] leading-relaxed text-muted">{body}</div>
      {actions && <div className="mt-5">{actions}</div>}
    </div>
  )
}

/** Compact placeholder for a workbench widget / right dock; null when ready. */
export function ConnectorCompactPlaceholder({ c }: { c: DynamicConnectorInfo }) {
  const { openConnectors } = useShell()
  if (connectorReady(c)) return null
  if (c.local_state === 'enabled' && c.status.state !== 'error') {
    return (
      <div className="flex h-24 items-center justify-center text-muted">
        <Loader2 className="h-4 w-4 animate-spin" />
      </div>
    )
  }
  const text =
    c.local_state === 'pending_local'
      ? '来自其他设备，点此在本机启用'
      : c.local_state === 'pending_trust'
        ? '地址或身份变化，点此重新确认'
        : c.local_state === 'disabled'
          ? '已在本机停用'
          : `离线：${c.status.message || '程序没有响应'}`
  const Icon = c.local_state === 'enabled' ? WifiOff : c.local_state === 'pending_trust' ? AlertTriangle : Plug
  return (
    <button
      type="button"
      onClick={() => openConnectors(`connector:${c.id}`)}
      className="flex w-full flex-col items-center gap-1.5 px-3 py-6 text-center text-[12px] text-muted hover:text-ink"
    >
      <Icon className="h-4 w-4" />
      <span className="line-clamp-2 break-words">{text}</span>
    </button>
  )
}
