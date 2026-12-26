import type {
  ActionSlotContribution,
  BlockSlotContribution,
  BrokerCapabilityStatus,
  BrokerExtensionPoint,
  BrokerSlotTopology,
  BrokerTopologySnapshot,
  CapabilityBrokerClient,
  CardSlotContribution,
  CleanupFn,
  DeclarationMode,
  DeclaredSlotSpec,
  ModuleFrontendManifest,
  PanelRenderProps,
  PanelSlotContribution,
  SlashSlotContribution,
  SlotKind,
  SlotRegistryClient,
  WorkbenchModuleContext,
} from '@workbench/sdk'
import { createElement } from 'react'
import { shellApi } from './services/host'

/*
 * Frontend capability & slot broker (one per shell). Unifies:
 * 1. Backend capabilities & slots (GET /api/broker/v1/topology, POST /api/broker/v1/call)
 * 2. Frontend / plugin local capabilities (provide)
 * 3. Level 1 action slots and Level 2 card slots (contributeAction / contributeCard)
 * 4. Demand-driven lazy activation (onCapability:<id>, onSlot:<id>) for Manifest v2 plugins.
 *
 * Two faces over the same state: the per-module SDK clients (clientFor / slotsFor, bound to the
 * module's context), and the raw host surface (provide / call / contributeAction / getActions /
 * getSnapshot) a distribution's own shell code and the plugin runtime use directly.
 */

export type RemoteCapabilityInfo = BrokerCapabilityStatus

type LocalHandler = {
  providerId: string
  title?: string
  description?: string
  effect?: 'read' | 'write'
  callCount: number
  lastCalledAt?: string
  lastCaller?: string
  consumers: Set<string>
  fn: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any
}

/** What the broker needs to know about any slot contribution; the rest is the slot host's business. */
export interface SlotEntry<TPayload = any> {
  id: string
  contributorId: string
  target: string
  label?: string
  title?: string
  /** An icon name, or (slash commands) a component: only names reach the topology. */
  icon?: unknown
  when?: (payload: TPayload) => boolean
}

/** Options of a guarded call made on behalf of a sandboxed plugin or connector (callAs). */
export interface BrokerCallAsOptions {
  callerId?: string
  /** Grants of the calling plugin/connector: a local capability needs `cap:<id>` (or `cap:*`). */
  callerGrants?: string[]
  /** Host-guarded endpoint of the caller ("/api/plugin-host/v1/<id>"): backend calls go through it. */
  pluginEndpointBase?: string
  timeoutMs?: number
  signal?: AbortSignal
  _chain?: string[]
}

/** The broker topology as shown by the capability panel: backend and local entries merged. */
export interface BrokerSnapshot extends BrokerTopologySnapshot {
  /** False until the first backend topology load settled (success or failure). */
  loaded: boolean
}

const MAX_CALL_DEPTH = 4

export class WorkbenchBrokerRuntime {
  private localCaps = new Map<string, LocalHandler>()
  private remoteCaps = new Map<string, RemoteCapabilityInfo>()
  private remoteSlots = new Map<string, BrokerSlotTopology>()
  private slotActions = new Map<string, SlotEntry[]>()
  private slotCards = new Map<string, SlotEntry[]>()
  private slotSlash = new Map<string, SlotEntry[]>()
  private slotBlocks = new Map<string, SlotEntry[]>()
  private slotPanels = new Map<string, SlotEntry[]>()
  private declaredSlots = new Map<string, DeclaredSlotSpec>()
  private remoteExtensions: BrokerExtensionPoint[] = []
  private listeners = new Set<() => void>()
  private isEnabledFn: (moduleId: string) => boolean
  private contextResolver: ((moduleId: string) => WorkbenchModuleContext) | null = null
  private frontendManifests = new Map<string, ModuleFrontendManifest>()
  private strictDeclarations: DeclarationMode = 'off'

  registerManifest(manifest: ModuleFrontendManifest): void {
    if (!manifest?.id) return
    this.frontendManifests.set(manifest.id, manifest)
    this.notify()
  }

  getFrontendManifest(id: string): ModuleFrontendManifest | undefined {
    return this.frontendManifests.get(id)
  }

  getFrontendManifests(): ModuleFrontendManifest[] {
    return Array.from(this.frontendManifests.values())
  }

  setStrictDeclarations(mode: DeclarationMode): void {
    this.strictDeclarations = mode
  }

  private enforceDecl(moduleId: string, ok: boolean, message: string): void {
    if (ok || this.strictDeclarations === 'off') return
    if (!this.frontendManifests.has(moduleId)) return
    if (this.strictDeclarations === 'enforce') {
      throw new Error(`ERR_UNDECLARED_DECLARATION: ${message}`)
    }
    console.warn(`[workbench] ${message}`)
  }
  private wakeCapability: ((capId: string) => Promise<void>) | null = null
  private wakeSlot: ((slotId: string) => void) | null = null
  private loaded = false
  private inflight: Promise<BrokerTopologySnapshot | null> | null = null
  private snapCache: BrokerSnapshot | null = null

  constructor(isEnabledFn: (moduleId: string) => boolean = () => true) {
    this.isEnabledFn = isEnabledFn
  }

  setEnabledCheck(fn: (moduleId: string) => boolean) {
    this.isEnabledFn = fn
    this.notify()
  }

  /** Alias of setEnabledCheck (flagship name). */
  setModuleEnabledCheck(fn: (moduleId: string) => boolean) {
    this.setEnabledCheck(fn)
  }

  setContextResolver(fn: (moduleId: string) => WorkbenchModuleContext) {
    this.contextResolver = fn
  }

  /** Lazy activation: wake providers of `onCapability:<id>` before a call, `onSlot:<id>` on slot reads. */
  setLazyWakeHooks(hooks: { onCapability: (capId: string) => Promise<void>; onSlot: (slotId: string) => void }) {
    this.wakeCapability = hooks.onCapability
    this.wakeSlot = hooks.onSlot
  }

  /** The shell itself (and the broker) are always enabled callers and providers. */
  isModuleEnabled(id: string): boolean {
    if (!id || id === 'shell' || id === 'broker') return true
    return this.isEnabledFn(id)
  }

  /** Wakes lazy plugins declaring `onSlot:<slotId>`. */
  touchSlot(slotId: string) {
    try {
      this.wakeSlot?.(slotId)
    } catch {
      // a failing wake hook never breaks slot rendering
    }
  }

  // ---------------------------------------------------------------- capabilities

  /** Registers a local capability with display metadata; IDs are namespaced by the provider. */
  provide(
    providerId: string,
    spec: { id: string; title?: string; description?: string; effect?: 'read' | 'write' },
    handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any,
  ): CleanupFn {
    if (!spec.id.startsWith(`${providerId}.`)) {
      throw new Error(`ERR_CAPABILITY_NAMESPACE: 能力 ${spec.id} 必须以提供方前缀 ${providerId}. 开头`)
    }
    const remOwner = this.remoteCaps.get(spec.id)
    if (remOwner && remOwner.provider_id && remOwner.provider_id !== providerId) {
      throw new Error(`ERR_CAPABILITY_SHADOW: 能力 ${spec.id} 已由后端模块 ${remOwner.provider_id} 持有`)
    }
    const prev = this.localCaps.get(spec.id)
    if (prev && prev.providerId !== providerId) {
      throw new Error(`ERR_CAPABILITY_SHADOW: 能力 ${spec.id} 已由模块 ${prev.providerId} 持有`)
    }
    this.localCaps.set(spec.id, {
      providerId,
      title: spec.title || spec.id,
      description: spec.description,
      effect: spec.effect || 'read',
      callCount: prev?.callCount || 0,
      lastCalledAt: prev?.lastCalledAt,
      lastCaller: prev?.lastCaller,
      consumers: prev?.consumers || new Set(),
      fn: handler,
    })
    this.notify()
    return () => {
      const cur = this.localCaps.get(spec.id)
      if (cur && cur.providerId === providerId) {
        this.localCaps.delete(spec.id)
        this.notify()
      }
    }
  }

  /** Alias of provide (kernel v0.3 name). */
  provideAs(
    providerId: string,
    spec: { id: string; title?: string; description?: string; effect?: 'read' | 'write' },
    handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any,
  ): CleanupFn {
    return this.provide(providerId, spec, handler)
  }

  isAvailable(capabilityId: string): boolean {
    const rem = this.remoteCaps.get(capabilityId)
    if (rem) return Boolean(rem.available && this.isModuleEnabled(rem.provider_id))
    const loc = this.localCaps.get(capabilityId)
    return Boolean(loc && this.isModuleEnabled(loc.providerId))
  }

  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn {
    let last = this.isAvailable(capabilityId)
    return this.subscribe(() => {
      const now = this.isAvailable(capabilityId)
      if (now !== last) {
        last = now
        cb(now)
      }
    })
  }

  /**
   * A guarded call: cycle / depth check, lazy wake of the provider, Gate 3 (`cap:<id>` grant)
   * for local capabilities called by another plugin, and backend calls routed through the
   * caller's host-guarded endpoint so the server-side grants apply.
   */
  async call<Res = any, Req = unknown>(capabilityId: string, input?: Req, opts?: BrokerCallAsOptions): Promise<Res> {
    const callerId = opts?.callerId || 'shell'
    const chain = opts?._chain || []
    if (chain.length >= MAX_CALL_DEPTH || chain.includes(capabilityId)) {
      throw new Error(`ERR_CAPABILITY_CYCLE: ${[...chain, capabilityId].join(' -> ')}`)
    }
    if (!this.localCaps.has(capabilityId) && !this.remoteCaps.has(capabilityId) && this.wakeCapability) {
      await this.wakeCapability(capabilityId)
    }
    const remOwner = this.remoteCaps.get(capabilityId)
    const loc = this.localCaps.get(capabilityId)
    // A local handler never shadows a backend capability owned by a different module.
    if (loc && (!remOwner || remOwner.provider_id === loc.providerId)) {
      if (!this.isModuleEnabled(loc.providerId) || !this.isModuleEnabled(callerId)) {
        throw new Error(`ERR_CAPABILITY_UNAVAILABLE: ${capabilityId}`)
      }
      if (opts?.pluginEndpointBase && callerId !== loc.providerId) {
        const grants = opts.callerGrants || []
        if (!grants.includes(`cap:${capabilityId}`) && !grants.includes('cap:*')) {
          throw new Error(`ERR_CAPABILITY_DENIED: 插件 ${callerId} 未获得调用能力 ${capabilityId} 的授权`)
        }
      }
      const ctl = new AbortController()
      const timer = setTimeout(() => ctl.abort(), opts?.timeoutMs || 10_000)
      opts?.signal?.addEventListener('abort', () => ctl.abort(), { once: true })
      try {
        const res = await loc.fn(input ?? {}, { callerId, signal: ctl.signal })
        loc.callCount++
        loc.lastCalledAt = new Date().toISOString()
        loc.lastCaller = callerId
        if (callerId !== 'shell' && callerId !== loc.providerId) loc.consumers.add(callerId)
        this.notify()
        return res as Res
      } finally {
        clearTimeout(timer)
      }
    }
    // Sandboxed plugins & connectors go through their host-guarded endpoint so server-side grants apply.
    const endpoint = opts?.pluginEndpointBase ? `${opts.pluginEndpointBase}/capabilities/call` : '/api/broker/v1/call'
    const body = opts?.pluginEndpointBase
      ? { capability: capabilityId, input: input ?? {}, timeout_ms: opts?.timeoutMs }
      : { capability: capabilityId, caller_id: callerId, input: input ?? {}, timeout_ms: opts?.timeoutMs }
    const res = await shellApi<{ ok: boolean; result: Res }>(endpoint, { method: 'POST', body: JSON.stringify(body), signal: opts?.signal })
    void this.refreshTopology()
    return res.result
  }

  /** Alias of call (kernel v0.3 name). */
  callAs<Res = any, Req = unknown>(capabilityId: string, input?: Req, opts?: BrokerCallAsOptions): Promise<Res> {
    return this.call<Res, Req>(capabilityId, input, opts)
  }

  // ---------------------------------------------------------------- slots (raw)

  private addEntry(map: Map<string, SlotEntry[]>, entry: SlotEntry): CleanupFn {
    const same = (x: SlotEntry) => x.contributorId === entry.contributorId && x.id === entry.id
    map.set(entry.target, [...(map.get(entry.target) || []).filter((x) => !same(x)), entry])
    this.notify()
    return () => {
      map.set(entry.target, (map.get(entry.target) || []).filter((x) => !same(x)))
      this.notify()
    }
  }

  private entriesOf<T>(map: Map<string, SlotEntry[]>, slotId: string, payload: unknown): T[] {
    return (map.get(slotId) || []).filter((it) => {
      if (!this.isModuleEnabled(it.contributorId)) return false
      if (!it.when) return true
      try {
        return Boolean(it.when(payload))
      } catch {
        return false
      }
    }) as T[]
  }

  /** Adds an action to a slot; the entry's own shape is the slot host's (run, …). */
  contributeAction<T extends SlotEntry>(entry: T): CleanupFn {
    return this.addEntry(this.slotActions, entry)
  }

  /** Enabled actions of a slot whose `when` matches (as contributed: the caller knows their shape). */
  getActions<T = any>(slotId: string, payload?: unknown): T[] {
    return this.entriesOf<T>(this.slotActions, slotId, payload)
  }

  /** Adds a card to a slot; the entry's own shape is the slot host's (mount, …). */
  contributeCard<T extends SlotEntry>(entry: T): CleanupFn {
    return this.addEntry(this.slotCards, entry)
  }

  getCards<T = any>(slotId: string, payload?: unknown): T[] {
    return this.entriesOf<T>(this.slotCards, slotId, payload)
  }

  /** Declares a container slot owned by ownerId (v0.5); its ID must start with `<ownerId>.`. */
  declareSlot(ownerId: string, spec: { id: string; kind: SlotKind; title: string; description?: string }): CleanupFn {
    if (!spec.id.startsWith(`${ownerId}.`)) {
      throw new Error(`ERR_SLOT_NAMESPACE: 插槽 ${spec.id} 必须以所属模块前缀 ${ownerId}. 开头`)
    }
    const prev = this.declaredSlots.get(spec.id)
    if (prev && prev.ownerId !== ownerId) {
      throw new Error(`ERR_SLOT_SHADOW: 插槽 ${spec.id} 已由模块 ${prev.ownerId} 声明`)
    }
    const decl: DeclaredSlotSpec = { ...spec, ownerId }
    this.declaredSlots.set(spec.id, decl)
    this.notify()
    return () => {
      if (this.declaredSlots.get(spec.id) === decl) {
        this.declaredSlots.delete(spec.id)
        this.notify()
      }
    }
  }

  /** The declared spec of a slot (null when its owner has not declared it). */
  getSlot(slotId: string): DeclaredSlotSpec | null {
    return this.declaredSlots.get(slotId) || null
  }

  /** Adds a slash command to a slash-command slot. */
  contributeSlash<T extends SlotEntry>(entry: T): CleanupFn {
    return this.addEntry(this.slotSlash, entry)
  }

  /** Enabled slash commands of a slot whose `when(meta)` matches. */
  getSlash<T = any>(slotId: string, meta?: unknown): T[] {
    return this.entriesOf<T>(this.slotSlash, slotId, meta ?? {})
  }

  /** Adds a content block type to a block slot. */
  contributeBlock<T extends SlotEntry>(entry: T): CleanupFn {
    return this.addEntry(this.slotBlocks, entry)
  }

  /** Enabled block types of a slot. */
  getBlocks<T = any>(slotId: string): T[] {
    return this.entriesOf<T>(this.slotBlocks, slotId, undefined)
  }

  /** Adds a panel to a panel slot. */
  contributePanel<T extends SlotEntry>(entry: T): CleanupFn {
    return this.addEntry(this.slotPanels, entry)
  }

  /** Enabled panels of a slot whose `when(payload)` matches, by `order` then contributor. */
  getPanels<T = any>(slotId: string, payload?: unknown): T[] {
    const list = this.entriesOf<SlotEntry & { order?: number }>(this.slotPanels, slotId, payload)
    return [...list].sort((a, b) => (a.order ?? 100) - (b.order ?? 100) || a.contributorId.localeCompare(b.contributorId)) as T[]
  }

  /** Backend extension points of the last topology load (v0.5 hosts). */
  getExtensionPoints(): BrokerExtensionPoint[] {
    return this.remoteExtensions
  }

  // ---------------------------------------------------------------- topology

  syncRemoteCapabilities(list: RemoteCapabilityInfo[]) {
    this.remoteCaps.clear()
    for (const item of list) this.remoteCaps.set(item.id, item)
    this.notify()
  }

  syncTopology(snapshot: Partial<BrokerTopologySnapshot>) {
    this.remoteCaps.clear()
    for (const item of snapshot.capabilities || []) this.remoteCaps.set(item.id, item)
    this.remoteSlots.clear()
    for (const s of snapshot.slots || []) this.remoteSlots.set(s.id, s)
    this.remoteExtensions = snapshot.extensions || []
    this.loaded = true
    this.notify()
  }

  /** Re-reads the backend topology (concurrent calls share one request). */
  refreshTopology(): Promise<BrokerTopologySnapshot | null> {
    if (this.inflight) return this.inflight
    this.inflight = shellApi<Partial<BrokerTopologySnapshot>>('/api/broker/v1/topology')
      .then((res) => {
        this.syncTopology(res)
        return this.getTopology()
      })
      .catch(() => {
        if (!this.loaded) {
          this.loaded = true
          this.notify()
        }
        return this.getTopology()
      })
      .finally(() => {
        this.inflight = null
      })
    return this.inflight
  }

  /** The merged topology, or null before anything is known (kernel v0.3 contract). */
  getTopology(): BrokerTopologySnapshot | null {
    if (!this.loaded && this.localCaps.size === 0) return null
    return this.getSnapshot()
  }

  /** The merged topology (stable between changes: usable with useSyncExternalStore). */
  getSnapshot = (): BrokerSnapshot => {
    if (this.snapCache) return this.snapCache

    const capMap = new Map<string, BrokerCapabilityStatus & { source?: 'backend' | 'frontend' }>()
    for (const [id, c] of this.remoteCaps) capMap.set(id, { ...c, source: 'backend' })
    for (const [id, loc] of this.localCaps) {
      const existing = capMap.get(id)
      if (existing && existing.provider_id && existing.provider_id !== loc.providerId) continue
      capMap.set(id, {
        id,
        title: loc.title || existing?.title || id,
        description: loc.description || existing?.description,
        effect: loc.effect,
        visibility: existing?.visibility || 'public',
        provider_id: loc.providerId,
        available: this.isModuleEnabled(loc.providerId),
        call_count: (existing?.call_count || 0) + loc.callCount,
        last_called_at: loc.lastCalledAt || existing?.last_called_at,
        last_caller: loc.lastCaller || existing?.last_caller,
        consumers: Array.from(new Set([...(existing?.consumers || []), ...loc.consumers])).sort(),
        source: existing ? 'backend' : 'frontend',
      })
    }
    const capabilities = [...capMap.values()].sort((a, b) => a.id.localeCompare(b.id))

    const slotMap = new Map<string, BrokerSlotTopology>()
    for (const [id, s] of this.remoteSlots) slotMap.set(id, { ...s, contributions: [...(s.contributions || [])] })
    for (const [id, d] of this.declaredSlots) {
      const cur = slotMap.get(id)
      slotMap.set(id, {
        id,
        title: d.title || cur?.title || id,
        kind: d.kind,
        description: d.description ?? cur?.description,
        owner_id: d.ownerId,
        owner_available: this.isModuleEnabled(d.ownerId),
        contributions: cur ? [...cur.contributions] : [],
      })
    }
    const mergeLocal = (entries: Map<string, SlotEntry[]>, kind: SlotKind) => {
      for (const [target, list] of entries) {
        const slot = slotMap.get(target) || {
          id: target,
          title: target,
          kind,
          owner_id: target.split('.')[0] || 'shell',
          owner_available: true,
          contributions: [],
        }
        const keys = new Set(slot.contributions.map((c) => `${c.contributor_id}:${c.contribution.id}`))
        for (const e of list) {
          if (!this.isModuleEnabled(e.contributorId)) continue
          const key = `${e.contributorId}:${e.id}`
          if (keys.has(key)) continue
          keys.add(key)
          slot.contributions.push({
            contributor_id: e.contributorId,
            contribution:
              kind === 'action'
                ? { target, id: e.id, label: e.label || e.id, icon: typeof e.icon === 'string' ? e.icon : undefined, kind }
                : { target, id: e.id, label: e.title || e.label || e.id, icon: typeof e.icon === 'string' ? e.icon : undefined, kind },
          })
        }
        slotMap.set(target, slot)
      }
    }
    mergeLocal(this.slotActions, 'action')
    mergeLocal(this.slotCards, 'card')
    mergeLocal(this.slotSlash, 'slash-command')
    mergeLocal(this.slotBlocks, 'block')
    mergeLocal(this.slotPanels, 'panel')
    const slots = [...slotMap.values()].sort((a, b) => a.id.localeCompare(b.id))

    let totalCalls = 0
    let availCaps = 0
    for (const c of capabilities) {
      totalCalls += c.call_count || 0
      if (c.available) availCaps++
    }
    this.snapCache = {
      loaded: this.loaded,
      capabilities,
      slots,
      extensions: this.remoteExtensions,
      stats: {
        total_capabilities: capabilities.length,
        available_capabilities: availCaps,
        total_slots: slots.length,
        total_extension_points: this.remoteExtensions.length,
        total_calls: totalCalls,
      },
    }
    return this.snapCache
  }

  subscribe = (cb: () => void): CleanupFn => {
    this.listeners.add(cb)
    return () => {
      this.listeners.delete(cb)
    }
  }

  private notify() {
    this.snapCache = null
    this.listeners.forEach((fn) => {
      try {
        fn()
      } catch (e) {
        console.error('[broker] listener error', e)
      }
    })
  }

  // ---------------------------------------------------------------- per-module SDK clients

  private checkAvailableFor(callerId: string, capabilityId: string): boolean {
    return this.isModuleEnabled(callerId) && this.isAvailable(capabilityId)
  }

  clientFor(callerId: string): CapabilityBrokerClient {
    return {
      provide: (capabilityId, handler) => {
        const man = this.frontendManifests.get(callerId)
        if (man) {
          const ok = (man.provides || []).some((p) => p.id === capabilityId)
          this.enforceDecl(callerId, ok, `module "${callerId}" provided undeclared frontend capability "${capabilityId}"`)
        }
        return this.provide(callerId, { id: capabilityId }, (input, meta) => handler(input, { callerId: meta.callerId }))
      },
      isAvailable: (capabilityId) => this.checkAvailableFor(callerId, capabilityId),
      onAvailabilityChange: (capabilityId, cb) => {
        let last = this.checkAvailableFor(callerId, capabilityId)
        cb(last)
        return this.subscribe(() => {
          const next = this.checkAvailableFor(callerId, capabilityId)
          if (next !== last) {
            last = next
            cb(next)
          }
        })
      },
      call: async (capabilityId, input, opts) => {
        if (!this.isModuleEnabled(callerId)) throw new Error(`ERR_CAPABILITY_UNAVAILABLE: caller ${callerId} is disabled`)
        const man = this.frontendManifests.get(callerId)
        if (man && !capabilityId.startsWith(`${callerId}.`)) {
          const ok = (man.consumes || []).some((c) => c.id === capabilityId)
          this.enforceDecl(callerId, ok, `module "${callerId}" called undeclared capability "${capabilityId}"`)
        }
        return this.call(capabilityId, input, { callerId, timeoutMs: opts?.timeoutMs ?? 10_000 })
      },
      getTopology: () => this.getTopology(),
      refreshTopology: () => this.refreshTopology(),
    }
  }

  /** Slot client of a module: contributions run / mount with the contributing module's context. */
  slotsFor(contributorId: string): SlotRegistryClient {
    const bind = (ownerId: string, fallback: WorkbenchModuleContext) => (this.contextResolver ? this.contextResolver(ownerId) : fallback)
    const checkContrib = (ownerId: string, target: string, id: string) => {
      const man = this.frontendManifests.get(ownerId)
      if (!man) return
      const ok = (man.contributes || []).some((c) => c.target === target && c.id === id)
      this.enforceDecl(ownerId, ok, `module "${ownerId}" contributed undeclared item "${id}" to slot "${target}"`)
    }
    return {
      contributeAction: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        checkContrib(ownerId, contribution.target, contribution.id)
        return this.contributeAction<ActionSlotContribution>({
          ...contribution,
          contributorId: ownerId,
          run: (payload, fallbackCtx) => contribution.run(payload, bind(ownerId, fallbackCtx)),
        })
      },
      getActions: (targetSlot, payload) => {
        this.touchSlot(targetSlot)
        return this.getActions<ActionSlotContribution>(targetSlot, payload)
      },
      contributeCard: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        checkContrib(ownerId, contribution.target, contribution.id)
        return this.contributeCard<CardSlotContribution>({
          ...contribution,
          contributorId: ownerId,
          mount: (shadowRoot, container, payload, fallbackCtx) => contribution.mount(shadowRoot, container, payload, bind(ownerId, fallbackCtx)),
        })
      },
      getCards: (targetSlot, payload) => {
        this.touchSlot(targetSlot)
        return this.getCards<CardSlotContribution>(targetSlot, payload)
      },
      declareSlot: (spec) => {
        const man = this.frontendManifests.get(contributorId)
        if (man) {
          const ok = (man.slots || []).some((s) => s.id === spec.id)
          this.enforceDecl(contributorId, ok, `module "${contributorId}" declared undeclared slot "${spec.id}"`)
        }
        return this.declareSlot(contributorId, spec)
      },
      getSlot: (slotId) => this.getSlot(slotId),
      contributeSlash: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        checkContrib(ownerId, contribution.target, contribution.id)
        return this.contributeSlash<SlashSlotContribution>({
          ...contribution,
          contributorId: ownerId,
          run: (insertCtx, fallbackCtx) => contribution.run(insertCtx, bind(ownerId, fallbackCtx)),
        })
      },
      getSlash: (targetSlot, meta) => {
        this.touchSlot(targetSlot)
        return this.getSlash<SlashSlotContribution>(targetSlot, meta)
      },
      contributeBlock: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        checkContrib(ownerId, contribution.target, contribution.id)
        return this.contributeBlock({ ...(contribution as BlockSlotContribution), contributorId: ownerId })
      },
      getBlocks: (targetSlot) => {
        this.touchSlot(targetSlot)
        return this.getBlocks<BlockSlotContribution>(targetSlot)
      },
      contributePanel: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        checkContrib(ownerId, contribution.target, contribution.id)
        const Inner = contribution.render
        // The panel renders with its contributor's context, whatever the container passes.
        const render = (props: PanelRenderProps) => createElement(Inner, { ...props, ctx: bind(ownerId, props.ctx) })
        return this.contributePanel<PanelSlotContribution>({ ...(contribution as PanelSlotContribution), contributorId: ownerId, render })
      },
      getPanels: (targetSlot, payload) => {
        this.touchSlot(targetSlot)
        return this.getPanels<PanelSlotContribution>(targetSlot, payload)
      },
      subscribe: (cb) => this.subscribe(cb),
    }
  }
}
