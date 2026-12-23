import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import type { FeatureClient } from '@workbench/sdk'
import { shellApi as api } from './host'
import { useLiveEvent } from './live'

/*
 * Feature switches of this device (GET /api/features), host capabilities (GET /api/capabilities)
 * and host info (GET /api/host). A distribution tells the shell which modules start enabled before
 * the list loads (configureFeatures), so a fresh page does not flash disabled modules.
 */

export interface FeaturesConfig {
  /** Default for a module the backend has not listed yet: undefined means enabled. */
  defaultEnabled?: (id: string) => boolean | undefined
}

let featuresCfg: FeaturesConfig = {}

export function configureFeatures(c: FeaturesConfig) {
  featuresCfg = { ...featuresCfg, ...c }
}

const defaultEnabled = (id: string) => featuresCfg.defaultEnabled?.(id) ?? true

export interface FeatureState {
  id: string
  title: string
  group: string
  desc: string
  locked: boolean
  default_enabled: boolean
  enabled: boolean
  affects?: string[]
  is_new?: boolean
  has_widgets?: boolean
}

/** Host capability (GET /api/capabilities): what the machine running the host allows. */
export interface Capability {
  id: string
  title: string
  status: 'available' | 'unavailable' | 'restricted'
  reason?: string
  hint?: string
  exec?: boolean
}

/** The machine the host runs on (GET /api/host). */
export interface HostInfo {
  profile: 'desktop' | 'server'
  hostname: string
  os: string
  tz: string
  tz_abbr: string
  tz_offset_minute: number
  secure: boolean
  /** The browser runs on the same machine (loopback): "本机" and 127.0.0.1 links refer to it. */
  local_client: boolean
}

interface FeaturesContextValue {
  features: FeatureState[]
  loaded: boolean
  enabled: (id: string) => boolean
  setFeature: (id: string, on: boolean) => Promise<FeatureState | undefined>
  reload: () => Promise<void>
  capability: (id: string) => Capability
  host: HostInfo | null
}

const AVAILABLE = (id: string): Capability => ({ id, title: id, status: 'available' })

const FeaturesContext = createContext<FeaturesContextValue | null>(null)

// The provider's current state for code outside React (ctx.features).
let current: Pick<FeaturesContextValue, 'enabled' | 'capability'> = { enabled: defaultEnabled, capability: AVAILABLE }
const featureListeners = new Set<() => void>()

/** Feature switches and capability gates outside React (each module's ctx.features). */
export const featureClient: FeatureClient = {
  enabled: (id) => current.enabled(id),
  allows: (capability) => current.capability(capability).status === 'available',
  subscribe: (cb) => {
    featureListeners.add(cb)
    return () => {
      featureListeners.delete(cb)
    }
  },
}

export function FeaturesProvider({ children }: { children: ReactNode }) {
  const [features, setFeatures] = useState<FeatureState[]>([])
  const [loaded, setLoaded] = useState(false)
  const [caps, setCaps] = useState<Capability[]>([])
  const [host, setHost] = useState<HostInfo | null>(null)

  // Capabilities and host info only change with a restart (environment / installed tools).
  useEffect(() => {
    api<{ capabilities: Capability[] }>('/api/capabilities')
      .then((r) => setCaps(Array.isArray(r.capabilities) ? r.capabilities : []))
      .catch(() => {})
    api<HostInfo>('/api/host')
      .then(setHost)
      .catch(() => {})
  }, [])
  const capById = useMemo(() => new Map(caps.map((c) => [c.id, c])), [caps])
  const capability = useCallback((id: string) => capById.get(id) || AVAILABLE(id), [capById])

  const reload = useCallback(async () => {
    try {
      const list = await api<FeatureState[]>('/api/features')
      setFeatures(Array.isArray(list) ? list : [])
      setLoaded(true)
    } catch (e: any) {
      // A host without a feature catalog (no App.WithFeatures): every module is on.
      if (e?.status === 404) setLoaded(true)
      // Otherwise keep the previous list (e.g. the session expired).
    }
  }, [])

  useEffect(() => {
    reload()
  }, [reload])

  useLiveEvent((m) => {
    if (m.type === 'features.changed' || m.type === 'reset') {
      reload()
    }
  })

  const byId = useMemo(() => new Map(features.map((f) => [f.id, f])), [features])

  const enabled = useCallback(
    (id: string) => {
      const f = byId.get(id)
      if (f) return f.locked || f.enabled
      return defaultEnabled(id)
    },
    [byId],
  )

  const setFeature = useCallback(async (id: string, on: boolean) => {
    const res = await api<{ ok: boolean; features?: FeatureState[] }>(`/api/features/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify({ enabled: on }),
    })
    if (Array.isArray(res.features)) {
      setFeatures(res.features)
      setLoaded(true)
      return res.features.find((f) => f.id === id)
    }
    await reload()
    return undefined
  }, [reload])

  useEffect(() => {
    current = { enabled, capability }
    featureListeners.forEach((cb) => cb())
  }, [enabled, capability])

  const value = useMemo<FeaturesContextValue>(
    () => ({ features, loaded, enabled, setFeature, reload, capability, host }),
    [features, loaded, enabled, setFeature, reload, capability, host],
  )

  return <FeaturesContext.Provider value={value}>{children}</FeaturesContext.Provider>
}

export function useFeatures(): FeaturesContextValue {
  const ctx = useContext(FeaturesContext)
  if (!ctx) {
    return {
      features: [],
      loaded: false,
      enabled: defaultEnabled,
      setFeature: async () => undefined,
      reload: async () => {},
      capability: AVAILABLE,
      host: null,
    }
  }
  return ctx
}

/** A host capability; unknown or not yet loaded capabilities count as available. */
export function useCapability(id: string): Capability & { available: boolean } {
  const c = useFeatures().capability(id)
  return { ...c, available: c.status === 'available' }
}

export function useHostInfo(): HostInfo | null {
  return useFeatures().host
}

/**
 * How the UI should name the machine the host runs on: "本机" when the browser runs on it,
 * otherwise "服务器 <hostname>" (server profile) or the hostname.
 */
export function useHostLabel(): { label: string; isLocal: boolean } {
  const host = useHostInfo()
  if (!host || host.local_client) return { label: '本机', isLocal: true }
  if (host.profile === 'server') return { label: host.hostname ? `服务器 ${host.hostname}` : '服务器', isLocal: false }
  return { label: host.hostname || '远程主机', isLocal: false }
}
