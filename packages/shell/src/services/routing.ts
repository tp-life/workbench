import type { RouteClient } from '@workbench/sdk'
import { hostKey } from './host'

/*
 * Hash routing of the shell: "#<module>/<tab>", plus what a distribution adds through
 * configureRouting — address aliases for merged or renamed modules, and rewrites of old addresses.
 *
 * Plugin pages are modules too ("#pomodoro-player/focus"). Their IDs are only known once the
 * plugin list loads, so until setKnownPluginPages is called any plugin-shaped ID is accepted: the
 * first load of a plugin page link must not bounce to the home page before the list arrives.
 */

export interface RouteParts {
  module: string | null
  tab: string
}

export interface RoutingConfig {
  /** Module IDs known up front (built-in modules and connectors). */
  modules?: () => readonly string[]
  /**
   * Addresses that name another module's page (merged modules, legacy pages). Called before the
   * plain parse; return null to fall through.
   */
  resolveAlias?: (first: string, second: string) => { module: string; tab: string } | null
  /** Module IDs hosted by another module (e.g. deploy → projects), for canonicalModule. */
  mergedInto?: Record<string, string>
  /** Rewrites an old address (startup and every hashchange, without a history entry); null keeps it. */
  legacyRedirects?: (hash: string) => string | null
}

let cfg: RoutingConfig = {}

export function configureRouting(c: RoutingConfig) {
  cfg = { ...cfg, ...c }
}

/** A module ID whose pages live in another module: "deploy" → "projects", or with a fixed tab. */
export type RouteAlias = string | { module: string; tab?: string }

/**
 * Addresses of merged or renamed modules (createWorkbenchApp routeAliases): "#<alias>/<tab>" opens
 * the target module (on the alias's tab when "<tab>" is empty) and canonicalModule maps the alias.
 * Resolvers configured before keep precedence.
 */
export function addRouteAliases(aliases: Record<string, RouteAlias>) {
  const prev = cfg.resolveAlias
  const target = (a: RouteAlias) => (typeof a === 'string' ? { module: a, tab: '' } : { module: a.module, tab: a.tab || '' })
  cfg = {
    ...cfg,
    mergedInto: { ...cfg.mergedInto, ...Object.fromEntries(Object.entries(aliases).map(([k, a]) => [k, target(a).module])) },
    resolveAlias: (first, second) => {
      const hit = prev?.(first, second)
      if (hit) return hit
      const a = aliases[first]
      if (!a) return null
      const t = target(a)
      return { module: t.module, tab: second || t.tab }
    },
  }
}

const knownModules = (): readonly string[] => cfg.modules?.() ?? []

/** Whether the distribution told the router its module IDs. */
export function routingHasModules(): boolean {
  return !!cfg.modules
}

/** Normalizes a module ID that was merged into another one. */
export function canonicalModule(id: string): string {
  return cfg.mergedInto?.[id] || id
}

let pluginIds: Set<string> | null = null
const PLUGIN_ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/

export function setKnownPluginPages(ids: string[]) {
  pluginIds = new Set(ids)
}

export function isPluginModule(id: string): boolean {
  if (id === SETTINGS_ROUTE) return false
  if (knownModules().includes(id) || (cfg.mergedInto && id in cfg.mergedInto) || cfg.resolveAlias?.(id, '')) return false
  return pluginIds ? pluginIds.has(id) : PLUGIN_ID_RE.test(id)
}

export function isKnownModule(id: string): boolean {
  return knownModules().includes(id) || isPluginModule(id)
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}

/** First segment of settings center addresses: "#settings/<tab>[/<focus>]". */
export const SETTINGS_ROUTE = 'settings'

/** The settings center address, if the current one is "#settings/…" (tab '' means the default tab). */
export function readSettingsRoute(): { tab: string; focus?: string } | null {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [first, second = '', ...rest] = raw.split('/')
  if (first !== SETTINGS_ROUTE) return null
  const focus = rest.join('/')
  return { tab: safeDecode(second), focus: focus ? safeDecode(focus) : undefined }
}

/** Address of a settings tab ("#settings/sync", "#settings/module:notes"). */
export function settingsHref(tab: string, focus?: string): string {
  return `#${SETTINGS_ROUTE}/${encodeURIComponent(tab).replace(/%3A/gi, ':')}${focus ? '/' + encodeURIComponent(focus) : ''}`
}

/** Parses the address: "#local/services" → whatever the distribution's alias says, "#notes/abc" → notes, "abc". */
export function readHash(): RouteParts {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [first, second = ''] = raw.split('/')
  // The settings center is a dialog over the current module, not a module.
  if (first === SETTINGS_ROUTE) return { module: null, tab: '' }
  const alias = cfg.resolveAlias?.(first, second)
  if (alias) return alias
  if (knownModules().includes(first)) return { module: first, tab: second }
  if (isPluginModule(first)) return { module: first, tab: safeDecode(second) }
  return { module: null, tab: '' }
}

/** Window event fired when writeHash changes the address (replaceState fires no hashchange). */
export function locationEvent(): string {
  return hostKey(':location')
}

export function writeHash(module: string, tab: string) {
  const next = `#${module}/${tab}`
  if (window.location.hash === next) return
  // While the settings center is open it owns the address (it restores the module's on close): a
  // module mounting or switching pages underneath it, e.g. on a cold "#settings/…" load, must not
  // overwrite it.
  if (module !== SETTINGS_ROUTE && readSettingsRoute()) return
  window.history.replaceState(null, '', next)
  window.dispatchEvent(new Event(locationEvent()))
}

/** The current route outside React (each module's ctx.route), following hash and in-app changes. */
export const routeClient: RouteClient = {
  current: () => {
    const h = readHash()
    return { module: h.module || '', tab: h.tab || undefined }
  },
  subscribe: (cb) => {
    const on = () => cb(routeClient.current())
    window.addEventListener('hashchange', on)
    window.addEventListener(locationEvent(), on)
    return () => {
      window.removeEventListener('hashchange', on)
      window.removeEventListener(locationEvent(), on)
    }
  },
}

/** Tab state for a module, persisted in the URL hash. */
export function initialTab<T extends string>(module: string, valid: readonly T[], fallback: T): T {
  const h = readHash()
  if (h.module === module && valid.includes(h.tab as T)) return h.tab as T
  return fallback
}

/** Hash of a UI link (#module/tab); the module reads the tab from the hash when it activates. */
export function linkHref(l: { module: string; tab?: string }): string {
  return `#${l.module}${l.tab ? '/' + l.tab : ''}`
}

function applyLegacyRedirect() {
  const next = cfg.legacyRedirects?.(window.location.hash)
  if (next) window.history.replaceState(null, '', next)
}

let redirectsInstalled = false

/**
 * Rewrites the current address and keeps rewriting on hashchange. Call before the app renders: the
 * listener must run ahead of the shell's own hashchange handlers, which then read the new address.
 */
export function installLegacyRedirects() {
  if (redirectsInstalled) return
  redirectsInstalled = true
  applyLegacyRedirect()
  window.addEventListener('hashchange', applyLegacyRedirect)
}
