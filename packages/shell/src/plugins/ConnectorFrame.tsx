import { useEffect, useRef, useState } from 'react'
import { ExternalLink, Link2, Loader2, MonitorX, RefreshCw } from 'lucide-react'
import { api } from './host'
import { getShellMediaApi, type MediaTrack, type SfxPreset } from './host'
import { shellBroker } from './host'
import { LOCATION_EVENT, readHash, writeHash } from './host'
import { hostConfirm, hostToast, type HostConfirmOptions, type HostToastOptions } from './host'
import { EmptyState } from '@workbench/ui'
import { currentTheme } from './runtime'
import { TAB_ID } from './runtime'
import type { DynamicConnectorInfo } from './types'

/*
 * iframe-mode external connectors (Architecture Plan §6.5 Hybrid Bridge):
 * The program's own pages are proxied under `/connectors-embed/<id>/<token>/` and rendered in a
 * strict sandbox WITHOUT `allow-same-origin` (`Origin: null`), so they can never reach the panel's
 * cookies, IndexedDB, localStorage, or `/api/*` directly.
 *
 * When an embedded page loads `/sdk/dashbord-embed-sdk.js` and calls `DashbordEmbed.connect()`,
 * `<ConnectorFrame>` establishes a per-frame random `channelNonce` over `postMessage`, syncing:
 *   1. Host `data-theme` ('light' | 'dark') & semantic CSS tokens (`--color-*`, `--radius-*`, `--font-*`);
 *   2. Sub-route synchronization (`#<id>/<subRoute>` <-> `onRouteChange` / `pushRoute`);
 *   3. Permission-gated Host RPC (`ui.confirm`, `ui.toast`, `media.*`, `notify`, `capabilities.call`).
 */

/** Same flags as the server's "Content-Security-Policy: sandbox" (never allow-same-origin). */
const SANDBOX = 'allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals'

const BRIDGE_NS = 'dashbord-embed-v1'
const LEGACY_BRIDGE_NS = 'workbench-embed-v1'

const SEMANTIC_CSS_VARS = [
  '--color-canvas',
  '--color-surface',
  '--color-surface-strong',
  '--color-ink',
  '--color-body',
  '--color-muted',
  '--color-subtle',
  '--color-hairline',
  '--color-hairline-soft',
  '--color-primary',
  '--color-tone-ok-bright',
  '--color-tone-warn-bright',
  '--color-tone-error-bright',
  '--color-tone-info-bright',
  '--radius-md',
  '--radius-lg',
  '--radius-xl',
  '--font-sans',
  '--font-mono',
] as const

function generateChannelNonce(): string {
  if (typeof crypto !== 'undefined' && 'getRandomValues' in crypto) {
    const bytes = new Uint8Array(24)
    crypto.getRandomValues(bytes)
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
  }
  return `${Math.random().toString(36).slice(2)}${Date.now().toString(36)}`
}

function collectSemanticCssVars(): Record<string, string> {
  if (typeof window === 'undefined' || typeof document === 'undefined') return {}
  const computed = window.getComputedStyle(document.documentElement)
  const out: Record<string, string> = {}
  for (const name of SEMANTIC_CSS_VARS) {
    const v = computed.getPropertyValue(name).trim()
    if (v) out[name] = v
  }
  return out
}

function readSubRoute(connectorId: string): string {
  const h = readHash()
  return h.module === connectorId ? h.tab || '' : ''
}

export function ConnectorFrame({ c }: { c: DynamicConnectorInfo }) {
  const [url, setUrl] = useState('')
  const [error, setError] = useState('')
  const [n, setN] = useState(0)
  const [bridged, setBridged] = useState(false)

  const iframeRef = useRef<HTMLIFrameElement | null>(null)
  const nonceRef = useRef<string>('')
  const connRef = useRef<DynamicConnectorInfo>(c)
  connRef.current = c

  useEffect(() => {
    let live = true
    setError('')
    setBridged(false)
    nonceRef.current = generateChannelNonce()
    api<{ url: string }>(`/api/connectors/dynamic/${encodeURIComponent(c.id)}/embed`, { method: 'POST' })
      .then((r) => {
        if (live) setUrl(r.url)
      })
      .catch((e: any) => {
        if (live) setError(e.message || String(e))
      })
    return () => {
      live = false
    }
    // A new manifest revision, address or a manual reload opens a fresh embed session + fresh channelNonce.
  }, [c.id, c.ui_nonce, c.effective_url, n])

  useEffect(() => {
    if (!url) return

    const postToFrame = (payload: Record<string, unknown>) => {
      const win = iframeRef.current?.contentWindow
      if (!win) return
      // Sandboxed iframe has an opaque "null" origin; channelNonce authenticates the channel.
      win.postMessage(payload, '*')
    }

    const sendInit = () => {
      const cur = connRef.current
      if (!nonceRef.current) nonceRef.current = generateChannelNonce()
      postToFrame({
        ns: BRIDGE_NS,
        type: 'init',
        channelNonce: nonceRef.current,
        nonce: nonceRef.current,
        connectorId: cur.id,
        connectorName: cur.name,
        theme: currentTheme(),
        cssVars: collectSemanticCssVars(),
        tokens: collectSemanticCssVars(),
        route: readSubRoute(cur.id),
        grantedPerms: cur.granted_perms || [],
      })
    }

    const dispatchRpc = async (method: string, params: Record<string, any>): Promise<unknown> => {
      const cur = connRef.current
      const perms = cur.granted_perms || []
      const requirePerm = (perm: string) => {
        if (!perms.includes(perm)) {
          throw new Error(`外部连接器「${cur.name}」未获授权限 ${perm}`)
        }
      }

      switch (method) {
        case 'ui.confirm': {
          const opts: HostConfirmOptions = {
            title: String(params?.title || '请确认操作'),
            description: String(params?.description || ''),
            impacts: Array.isArray(params?.impacts) ? params.impacts.map(String) : undefined,
            impactTitle: params?.impactTitle ? String(params.impactTitle) : undefined,
            confirmLabel: params?.confirmLabel ? String(params.confirmLabel) : undefined,
            tone: params?.tone === 'primary' ? 'primary' : 'danger',
            scene: `外部连接器 · ${cur.name}`,
          }
          return hostConfirm(opts)
        }
        case 'ui.toast': {
          const rawMsg = String(params?.message || '').trim()
          if (!rawMsg) return { ok: true }
          const opts: HostToastOptions = {
            message: `${cur.name}：${rawMsg}`,
            tone:
              params?.tone === 'error' || params?.tone === 'warn' || params?.tone === 'ok' || params?.tone === 'info'
                ? params.tone
                : 'info',
            duration: typeof params?.duration === 'number' ? params.duration : undefined,
          }
          hostToast(opts)
          return { ok: true }
        }
        case 'media.playMain': {
          requirePerm('media:main')
          const rawTrack = params?.track || {}
          const track: MediaTrack = {
            id: `${cur.id}:${String(rawTrack.id || 'main')}`,
            src: rawTrack.src ? String(rawTrack.src) : undefined,
            synthPreset: rawTrack.synthPreset,
            title: String(rawTrack.title || cur.name),
            subtitle: rawTrack.subtitle ? String(rawTrack.subtitle) : cur.name,
            author: rawTrack.author ? String(rawTrack.author) : undefined,
            image: rawTrack.image ? String(rawTrack.image) : undefined,
            sourceLink: { module: cur.id },
            rememberPosition: Boolean(rawTrack.rememberPosition),
          }
          getShellMediaApi()?.playMain(track, params?.opts)
          return { ok: true }
        }
        case 'media.pauseMain': {
          requirePerm('media:main')
          getShellMediaApi()?.pause()
          return { ok: true }
        }
        case 'media.playAmbient': {
          requirePerm('media:ambient')
          const rawTrack = params?.track || {}
          const track: MediaTrack = {
            id: `${cur.id}:${String(rawTrack.id || 'ambient')}`,
            src: rawTrack.src ? String(rawTrack.src) : undefined,
            synthPreset: rawTrack.synthPreset,
            title: String(rawTrack.title || `${cur.name} 环境音`),
            subtitle: cur.name,
            sourceLink: { module: cur.id },
          }
          getShellMediaApi()?.playAmbient(track)
          return { ok: true }
        }
        case 'media.stopAmbient': {
          requirePerm('media:ambient')
          getShellMediaApi()?.stopAmbient()
          return { ok: true }
        }
        case 'media.playSfx': {
          const preset: SfxPreset = params?.preset === 'done' ? 'done' : 'chime'
          getShellMediaApi()?.playSfx(preset)
          return { ok: true }
        }
        case 'notify': {
          requirePerm('notify')
          const title = String(params?.title || '').trim()
          if (!title) throw new Error('通知标题不能为空')
          await api(`/api/connector-host/v1/${encodeURIComponent(cur.id)}/notify`, {
            method: 'POST',
            headers: { 'X-Dashbord-Tab': TAB_ID },
            body: JSON.stringify({
              severity: params?.severity || 'info',
              title,
              detail: params?.detail ? String(params.detail) : undefined,
              tab: params?.tab ? String(params.tab) : undefined,
              ref: params?.ref ? String(params.ref) : undefined,
            }),
          })
          return { ok: true }
        }
        case 'capabilities.call': {
          const capId = String(params?.capability || '').trim()
          if (!capId) throw new Error('capability 不能为空')
          return shellBroker.call(capId, params?.input ?? {}, {
            callerId: cur.id,
            pluginEndpointBase: `/api/connector-host/v1/${encodeURIComponent(cur.id)}`,
            timeoutMs: typeof params?.timeoutMs === 'number' ? params.timeoutMs : undefined,
          })
        }
        default:
          throw new Error(`不支持的桥接方法: ${method}`)
      }
    }

    const onMessage = (ev: MessageEvent) => {
      const frameWin = iframeRef.current?.contentWindow
      if (!frameWin || ev.source !== frameWin) return
      const msg = ev.data
      if (!msg || typeof msg !== 'object') return
      if (msg.ns !== BRIDGE_NS && msg.ns !== LEGACY_BRIDGE_NS) return

      if (msg.type === 'hello' || msg.type === 'ready') {
        setBridged(true)
        sendInit()
        return
      }

      const incomingNonce = String(msg.channelNonce || msg.nonce || '')
      if (!nonceRef.current || incomingNonce !== nonceRef.current) {
        return
      }

      if (msg.type === 'route.push') {
        const cur = connRef.current
        if (readHash().module === cur.id) {
          const clean = String(msg.route || '').replace(/^[#/]+/, '').slice(0, 120)
          writeHash(cur.id, clean)
        }
        return
      }

      if (msg.type === 'notify' && msg.ns === LEGACY_BRIDGE_NS) {
        void dispatchRpc('notify', { title: msg.title, detail: msg.detail }).catch(() => {})
        return
      }

      if (msg.type === 'call-cap' && msg.ns === LEGACY_BRIDGE_NS && msg.reqId) {
        const reqId = String(msg.reqId)
        void dispatchRpc('capabilities.call', { capability: msg.capabilityId, input: msg.input })
          .then((result) =>
            postToFrame({ ns: LEGACY_BRIDGE_NS, channelNonce: nonceRef.current, type: 'rpc-result', reqId, result }),
          )
          .catch((e: any) =>
            postToFrame({
              ns: LEGACY_BRIDGE_NS,
              channelNonce: nonceRef.current,
              type: 'rpc-result',
              reqId,
              error: e?.message || String(e),
            }),
          )
        return
      }

      if (msg.type === 'rpc' && msg.reqId && typeof msg.method === 'string') {
        const reqId = String(msg.reqId)
        void dispatchRpc(msg.method, (msg.params && typeof msg.params === 'object' ? msg.params : {}) as Record<string, any>)
          .then((result) =>
            postToFrame({
              ns: BRIDGE_NS,
              type: 'rpc-reply',
              channelNonce: nonceRef.current,
              reqId,
              ok: true,
              result,
            }),
          )
          .catch((e: any) =>
            postToFrame({
              ns: BRIDGE_NS,
              type: 'rpc-reply',
              channelNonce: nonceRef.current,
              reqId,
              ok: false,
              error: e?.message || String(e),
            }),
          )
      }
    }

    const obs = new MutationObserver(() => {
      if (!nonceRef.current) return
      const vars = collectSemanticCssVars()
      postToFrame({
        ns: BRIDGE_NS,
        type: 'theme',
        channelNonce: nonceRef.current,
        nonce: nonceRef.current,
        theme: currentTheme(),
        cssVars: vars,
        tokens: vars,
      })
    })
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'class', 'style'] })

    const onRoute = () => {
      if (!nonceRef.current) return
      const cur = connRef.current
      if (readHash().module !== cur.id) return
      postToFrame({
        ns: BRIDGE_NS,
        type: 'route',
        channelNonce: nonceRef.current,
        route: readSubRoute(cur.id),
      })
    }

    window.addEventListener('message', onMessage)
    window.addEventListener('hashchange', onRoute)
    window.addEventListener(LOCATION_EVENT, onRoute)
    return () => {
      obs.disconnect()
      window.removeEventListener('message', onMessage)
      window.removeEventListener('hashchange', onRoute)
      window.removeEventListener(LOCATION_EVENT, onRoute)
    }
  }, [url])

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-9 shrink-0 items-center gap-1.5 border-b border-hairline px-2 text-xs text-muted sm:px-3">
        <span className="min-w-0 flex-1 truncate">{c.name} 自带的页面</span>
        {bridged && (
          <span
            className="inline-flex items-center gap-1 rounded-full bg-surface-strong px-2 py-0.5 text-[11px] text-body"
            title="已通过沙箱 postMessage 桥接同步主题与受控宿主能力（无 allow-same-origin）"
          >
            <Link2 className="h-3 w-3 text-primary" />
            <span className="hidden sm:inline">已桥接</span>
          </span>
        )}
        <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" title="重新加载" aria-label="重新加载" onClick={() => setN((x) => x + 1)}>
          <RefreshCw className="h-3.5 w-3.5" />
          <span className="hidden sm:inline">重新加载</span>
        </button>
        {url && (
          <a className="ui-btn ui-btn-ghost ui-btn-sm" href={url} target="_blank" rel="noopener noreferrer" title="在新标签页打开" aria-label="在新标签页打开">
            <ExternalLink className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">新标签页</span>
          </a>
        )}
      </div>
      <div className="relative min-h-0 flex-1">
        {error ? (
          <div className="mx-auto w-full max-w-3xl px-4 py-8 sm:px-6">
            <EmptyState
              icon={MonitorX}
              title="打不开它的页面"
              description={error}
              action={
                <button type="button" className="ui-btn" onClick={() => setN((x) => x + 1)}>
                  重试
                </button>
              }
            />
          </div>
        ) : url ? (
          <iframe
            ref={iframeRef}
            key={url}
            src={url}
            title={c.name}
            sandbox={SANDBOX}
            referrerPolicy="no-referrer"
            allow="clipboard-write; fullscreen"
            className="absolute inset-0 h-full w-full border-0"
          />
        ) : (
          <div className="flex h-40 items-center justify-center text-muted">
            <Loader2 className="h-5 w-5 animate-spin" />
          </div>
        )}
      </div>
    </div>
  )
}

function isLoopback(host: string): boolean {
  return host === 'localhost' || host === '::1' || host === '[::1]' || host.startsWith('127.')
}

/** iframe-mode program that did not declare sub-path support: offer its own address instead. */
export function ConnectorDirectOpen({ c }: { c: DynamicConnectorInfo }) {
  let href = ''
  let remoteLoopback = false
  try {
    const u = new URL((c.iframe_path || '/').replace(/^\/+/, ''), c.effective_url.replace(/\/*$/, '/'))
    href = u.href
    remoteLoopback = isLoopback(u.hostname) && !isLoopback(window.location.hostname)
  } catch {
    /* no usable address */
  }
  return (
    <EmptyState
      icon={ExternalLink}
      title="这个程序不能嵌进面板"
      description={
        <>
          <p>它没有声明支持在子路径下运行（清单 ui.iframe_base_path_aware），嵌进来页面会出错，可以直接打开它自己的地址。</p>
          {remoteLoopback && <p className="mt-2">注意：它的地址是本机回环地址，只有在运行它的那台机器上才能打开。</p>}
        </>
      }
      action={
        href ? (
          <a className="ui-btn ui-btn-primary" href={href} target="_blank" rel="noopener noreferrer">
            <ExternalLink className="h-3.5 w-3.5" />
            直接打开
          </a>
        ) : undefined
      }
    />
  )
}
