import { useEffect, useRef } from 'react'
import type { SettingsBusClient } from '@workbench/sdk'
import { hostKey } from './host'

/*
 * In-window "settings changed" bus: a pane that saved settings of a domain (a shell tab such as
 * 'ai', `module:<id>`, `ext:<id>`) tells the open module views that read them.
 */

/** The settings-center tab of a module's own pane. */
export const moduleSettingsTab = (id: string) => `module:${id}` as const

/** The settings-center tab of an enabled plugin or dynamic connector. */
export const extensionSettingsTab = (id: string) => `ext:${id}` as const

const eventName = () => hostKey(':settings-changed')

/** Notify open module views that a settings domain was updated. */
export function emitSettingsChanged(domain: string) {
  window.dispatchEvent(new CustomEvent<{ domain: string }>(eventName(), { detail: { domain } }))
}

/** Subscribes to in-window settings updates for one or more domains. */
export function useSettingsChanged(domains: string | string[], handler: () => void) {
  const ref = useRef(handler)
  ref.current = handler
  const key = Array.isArray(domains) ? domains.join(',') : domains
  useEffect(() => {
    const allowed = new Set(key.split(','))
    const name = eventName()
    const onEv = (e: Event) => {
      const d = (e as CustomEvent<{ domain?: string }>).detail?.domain
      if (d && allowed.has(d)) ref.current()
    }
    window.addEventListener(name, onEv)
    return () => window.removeEventListener(name, onEv)
  }, [key])
}

/** The settings bus outside React (each module's ctx.settings): every domain, unfiltered. */
export const settingsBusClient: SettingsBusClient = {
  emitChanged: emitSettingsChanged,
  onChanged: (cb) => {
    const name = eventName()
    const onEv = (e: Event) => {
      const d = (e as CustomEvent<{ domain?: string }>).detail?.domain
      if (d) cb(d)
    }
    window.addEventListener(name, onEv)
    return () => window.removeEventListener(name, onEv)
  },
}
