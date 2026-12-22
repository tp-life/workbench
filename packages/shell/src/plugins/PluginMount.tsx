import { useLayoutEffect, useRef, useState } from 'react'
import { AlertTriangle, RotateCcw } from 'lucide-react'
import { assetURL, currentTheme } from './runtime'
import { getPluginContext, type MountFn } from './store'
import type { PluginInfo } from './types'

/*
 * Mounts a plugin view (page / widget / right dock / settings / note block) into an isolated host
 * element: by default an open ShadowRoot that carries the design tokens (CSS custom properties
 * inherit through the shadow boundary), a small db-* component sheet and the plugin's style.css.
 * The plugin owns everything inside `container`; a throwing mount shows an inline error with retry
 * instead of taking the page down.
 */

const BASE_CSS = `
:host { display: block; min-width: 0; color: var(--color-ink, #0f172a); font-family: var(--font-sans, system-ui, sans-serif); font-size: 13px; line-height: 1.5; }
:host([data-fill]) { height: 100%; }
*, *::before, *::after { box-sizing: border-box; }
.db-root { height: 100%; }
.db-card { background: var(--color-canvas, #fff); border: 1px solid var(--color-hairline, #e2e8f2); border-radius: var(--radius-xl, 12px); padding: 14px 16px; box-shadow: var(--shadow-xs, none); }
.db-title { font-size: 13.5px; font-weight: 600; color: var(--color-ink, #0f172a); margin: 0; }
.db-muted { color: var(--color-muted, #64748b); }
.db-eyebrow { font-size: 11px; font-weight: 600; letter-spacing: .04em; color: var(--color-muted-soft, #94a3b8); text-transform: uppercase; }
.db-row { display: flex; align-items: center; gap: 8px; }
.db-stack { display: flex; flex-direction: column; gap: 8px; }
.db-btn { display: inline-flex; align-items: center; justify-content: center; gap: 6px; height: 30px; padding: 0 12px; border-radius: var(--radius-md, 8px); border: 1px solid var(--color-hairline, #e2e8f2); background: var(--color-canvas, #fff); color: var(--color-body, #334155); font: inherit; font-size: 12.5px; cursor: pointer; transition: background-color .15s, border-color .15s, transform .1s; }
.db-btn:hover { border-color: var(--color-hairline-strong, #cbd5e4); color: var(--color-ink, #0f172a); }
.db-btn:active { transform: scale(.97); }
.db-btn:disabled { opacity: .5; pointer-events: none; }
.db-btn-primary { background: var(--color-primary, #3b6cf6); border-color: transparent; color: var(--color-on-primary, #fff); }
.db-btn-primary:hover { background: var(--color-primary-hover, #2958e8); color: var(--color-on-primary, #fff); }
.db-input { height: 30px; width: 100%; padding: 0 10px; border-radius: var(--radius-md, 8px); border: 1px solid var(--color-hairline, #e2e8f2); background: var(--color-canvas, #fff); color: var(--color-ink, #0f172a); font: inherit; outline: none; }
.db-input:focus { border-color: var(--color-primary, #3b6cf6); box-shadow: 0 0 0 3px var(--color-primary-soft, #ecf2ff); }
.db-chip { display: inline-flex; align-items: center; gap: 4px; padding: 0 8px; height: 22px; border-radius: 999px; background: var(--color-surface-strong, #e3e9f3); color: var(--color-body, #334155); font-size: 11.5px; }
.db-ok { color: var(--color-tone-ok, #057a55); } .db-warn { color: var(--color-tone-warn, #b45309); } .db-error { color: var(--color-tone-error, #cf1f3d); }
.db-mono { font-family: var(--font-mono, ui-monospace, monospace); font-variant-numeric: tabular-nums; }
`

let baseSheet: CSSStyleSheet | null = null
function baseStyles(): CSSStyleSheet | null {
  if (baseSheet) return baseSheet
  try {
    baseSheet = new CSSStyleSheet()
    baseSheet.replaceSync(BASE_CSS)
  } catch {
    baseSheet = null
  }
  return baseSheet
}

/** Light-DOM plugins get their style.css once in the document head (removed when the plugin unloads). */
function ensureGlobalStyle(pluginId: string, href: string) {
  if ([...document.head.querySelectorAll<HTMLLinkElement>('link[data-plugin-id]')].some((l) => l.dataset.pluginId === pluginId && l.getAttribute('href') === href)) return
  const link = document.createElement('link')
  link.rel = 'stylesheet'
  link.href = href
  link.dataset.pluginId = pluginId
  document.head.appendChild(link)
}

export function PluginMount<T>({
  plugin,
  mount,
  data,
  fill,
  className,
  label,
  liveData,
}: {
  plugin: PluginInfo
  mount: MountFn<T>
  data?: T
  /** Stretch to the parent's height (pages, right dock). */
  fill?: boolean
  className?: string
  /** Accessible name of the region. */
  label?: string
  /**
   * Keep the mount when data changes (right dock: width / collapsed): the same data object is
   * updated in place and the container dispatches "db-data-change" with the new values.
   */
  liveData?: boolean
}) {
  const hostRef = useRef<HTMLDivElement | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  const dataJSON = JSON.stringify(data ?? null)
  // Live data never remounts: the effect below only sees the first object, updated in place.
  const dataKey = liveData ? '' : dataJSON
  const liveRef = useRef<{ data: T | undefined; container: HTMLElement | null }>({ data: undefined, container: null })
  const shadow = plugin.manifest.shadow_dom !== false
  const styleHref = plugin.manifest.style ? assetURL(plugin, plugin.manifest.style) : ''

  useLayoutEffect(() => {
    const el = hostRef.current
    if (!el) return
    setError(null)
    let root: ShadowRoot | HTMLElement = el
    if (shadow) {
      root = el.shadowRoot || el.attachShadow({ mode: 'open' })
      root.replaceChildren()
      const sheet = baseStyles()
      if (sheet) (root as ShadowRoot).adoptedStyleSheets = [sheet]
      else {
        const st = document.createElement('style')
        st.textContent = BASE_CSS
        root.appendChild(st)
      }
      if (styleHref) {
        const link = document.createElement('link')
        link.rel = 'stylesheet'
        link.href = styleHref
        root.appendChild(link)
      }
    } else {
      el.replaceChildren()
      if (styleHref) ensureGlobalStyle(plugin.id, styleHref)
    }
    const container = document.createElement('div')
    container.className = !shadow && fill ? 'db-root h-full' : 'db-root'
    container.dataset.theme = currentTheme()
    root.appendChild(container)
    const obs = new MutationObserver(() => (container.dataset.theme = currentTheme()))
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })

    let cleanup: (() => void) | void = undefined
    try {
      const ctx = getPluginContext(plugin.id)
      if (!ctx) throw new Error('插件尚未激活')
      let props = data
      if (liveData && data && typeof data === 'object') {
        props = { ...(data as object) } as T
        liveRef.current = { data: props, container }
      }
      cleanup = mount({ container, ctx, theme: currentTheme(), data: props as T })
    } catch (e: any) {
      console.error(`[plugin ${plugin.id}] mount`, e)
      setError(e?.message || String(e))
    }
    return () => {
      obs.disconnect()
      try {
        if (typeof cleanup === 'function') cleanup()
      } catch (e) {
        console.error(`[plugin ${plugin.id}] unmount`, e)
      }
      container.remove()
      liveRef.current = { data: undefined, container: null }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mount, dataKey, shadow, styleHref, attempt, plugin.id])

  useLayoutEffect(() => {
    const { data: live, container } = liveRef.current
    if (!liveData || !live || !container || !data || typeof data !== 'object') return
    if (JSON.stringify(live) === dataJSON) return
    Object.assign(live as object, data)
    container.dispatchEvent(new CustomEvent('db-data-change', { detail: { ...(data as object) } }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [liveData, dataJSON])

  return (
    <div className={`relative min-w-0 ${fill ? 'h-full' : ''} ${className || ''}`} role="region" aria-label={label || plugin.name}>
      <div ref={hostRef} data-plugin-host={plugin.id} data-fill={fill ? '' : undefined} className={fill ? 'h-full' : undefined} hidden={!!error} />
      {error && <PluginError plugin={plugin} message={error} onRetry={() => setAttempt((n) => n + 1)} />}
    </div>
  )
}

export function PluginError({ plugin, message, onRetry }: { plugin: Pick<PluginInfo, 'name' | 'id'>; message: string; onRetry?: () => void }) {
  return (
    <div className="flex items-start gap-2.5 rounded-xl border border-tone-error-line bg-tone-error-soft/60 px-3.5 py-3 text-[12.5px] text-tone-error">
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
      <div className="min-w-0 flex-1">
        <div className="font-medium">插件「{plugin.name}」出错了</div>
        <div className="mt-0.5 break-words font-mono text-[11.5px] opacity-85">{message}</div>
      </div>
      {onRetry && (
        <button type="button" onClick={onRetry} className="ui-btn h-7 shrink-0 px-2 text-[12px]">
          <RotateCcw className="h-3.5 w-3.5" />
          重试
        </button>
      )}
    </div>
  )
}
