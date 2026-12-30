import { useEffect, useRef, useState } from 'react'
import { CloudDownload, Loader2, Plug, Puzzle } from 'lucide-react'
import { useShell } from './host'
import { PluginError, PluginMount } from './PluginMount'
import { ensurePluginActivated, restartPlugin } from './runtime'
import { extKey, isConnector, SAFE_MODE, type PluginRuntime } from './store'
import { ConnectorCompactPlaceholder, connectorReady } from './ConnectorPlaceholder'
import type { PluginInfo, PluginManifest } from './types'

type Widget = NonNullable<PluginManifest['contributes']['widgets']>[number]

/** A plugin widget on the 工作台 home (block "plugin:<id>:<widget>"), framed like the builtin panels. */
export function PluginWidget({
  plugin: p,
  widget: w,
  runtime: rt,
  active = true,
  editing,
  span,
  inSide,
}: {
  plugin: PluginInfo
  widget: Widget
  runtime?: PluginRuntime
  active?: boolean
  editing: boolean
  span: number
  inSide: boolean
}) {
  const { openConnectors } = useShell()
  const [inView, setInView] = useState(false)
  const cardRef = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (!active || inView) return
    const el = cardRef.current
    if (!el || typeof IntersectionObserver === 'undefined') {
      setInView(true)
      return
    }
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          setInView(true)
          io.disconnect()
        }
      },
      { rootMargin: '200px 0px' },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [active, inView])
  useEffect(() => {
    if (active && inView && !editing && !SAFE_MODE && p.enabled && p.install_state === 'ready') {
      void ensurePluginActivated(p.id, `onWidget:${w.id}`)
    }
  }, [active, inView, editing, p.enabled, p.id, p.install_state, w.id])
  const mount = rt?.widgets[w.id]
  const conn = isConnector(p) ? p.connector : undefined
  let body: React.ReactNode
  if (editing) {
    body = <div className="px-3 py-6 text-center text-[12px] text-muted">{p.name} · {conn ? '外部连接器组件' : '插件组件'}</div>
  } else if (SAFE_MODE) {
    body = <div className="px-3 py-6 text-center text-[12px] text-muted">安全模式：未加载插件</div>
  } else if (conn && !connectorReady(conn)) {
    body = <ConnectorCompactPlaceholder c={conn} />
  } else if (p.install_state !== 'ready') {
    body = (
      <button
        type="button"
        onClick={() => openConnectors(extKey(p))}
        className="flex w-full flex-col items-center gap-1.5 px-3 py-6 text-center text-[12px] text-muted hover:text-ink"
      >
        <CloudDownload className="h-4 w-4" />
        {p.install_state === 'pending_download' ? '本机还没有安装包，点此下载' : '插件暂时无法加载，点此查看'}
      </button>
    )
  } else if (rt?.status === 'error') {
    body = (
      <div className="p-2">
        <PluginError plugin={p} message={rt.error || '未知错误'} onRetry={() => void restartPlugin(p.id)} />
      </div>
    )
  } else if (!inView || !mount) {
    body =
      inView && rt?.status === 'active' ? (
        <div className="px-3 py-6 text-center text-[12px] text-muted">插件没有注册这个组件</div>
      ) : (
        <div className="flex h-24 items-center justify-center text-muted">
          <Loader2 className="h-4 w-4 animate-spin" />
        </div>
      )
  } else {
    body = <PluginMount plugin={p} mount={mount} data={{ span, inSide }} label={w.title} />
  }
  return (
    <section ref={cardRef} className="ui-card flex h-full min-h-[180px] flex-col overflow-hidden">
      <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/50 px-4">
        <h3 className="flex min-w-0 items-center gap-2 text-[13px]">
          <span className="truncate">{w.title}</span>
        </h3>
        <span className="flex min-w-0 shrink items-center gap-1 truncate text-[11px] text-muted-soft" title={`来自${conn ? '外部连接器' : '插件'} ${p.name}`}>
          {conn ? <Plug className="h-3 w-3 shrink-0" /> : <Puzzle className="h-3 w-3 shrink-0" />}
          {p.name}
        </span>
      </div>
      <div className="min-h-0 flex-1 p-3">{body}</div>
    </section>
  )
}
