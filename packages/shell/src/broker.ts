import type {
  ActionSlotContribution,
  BrokerCapabilityStatus,
  BrokerTopologySnapshot,
  CapabilityBrokerClient,
  CardSlotContribution,
  CleanupFn,
  SlotRegistryClient,
  WorkbenchModuleContext,
} from '@workbench/sdk'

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
  fn: (input: any, meta: { callerId: string; signal?: AbortSignal }) => Promise<any> | any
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

const MAX_CALL_DEPTH = 4

export class WorkbenchBrokerRuntime {
  private localCaps = new Map<string, LocalHandler>()
  private remoteCaps = new Map<string, RemoteCapabilityInfo>()
  private topology: BrokerTopologySnapshot | null = null
  private slotActions = new Map<string, ActionSlotContribution[]>()
  private slotCards = new Map<string, CardSlotContribution[]>()
  private listeners = new Set<() => void>()
  private isEnabledFn: (moduleId: string) => boolean
  private contextResolver: ((moduleId: string) => WorkbenchModuleContext) | null = null
  private wakeCapability: ((capId: string) => Promise<void>) | null = null
  private wakeSlot: ((slotId: string) => void) | null = null

  constructor(isEnabledFn: (moduleId: string) => boolean) {
    this.isEnabledFn = isEnabledFn
  }

  setEnabledCheck(fn: (moduleId: string) => boolean) {
    this.isEnabledFn = fn
    this.notify()
  }

  setContextResolver(fn: (moduleId: string) => WorkbenchModuleContext) {
    this.contextResolver = fn
  }

  /** Lazy activation: wake providers of `onCapability:<id>` before a call, `onSlot:<id>` on slot reads. */
  setLazyWakeHooks(hooks: { onCapability: (capId: string) => Promise<void>; onSlot: (slotId: string) => void }) {
    this.wakeCapability = hooks.onCapability
    this.wakeSlot = hooks.onSlot
  }

  private touchSlot(slotId: string) {
    try {
      this.wakeSlot?.(slotId)
    } catch {
      // a failing wake hook never breaks slot rendering
    }
  }

  /** Registers a local capability with display metadata (plugins / connectors). */
  provideAs(
    providerId: string,
    spec: { id: string; title?: string; description?: string; effect?: 'read' | 'write' },
    handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any,
  ): CleanupFn {
    const off = this.clientFor(providerId).provide(spec.id, handler as any)
    const loc = this.localCaps.get(spec.id)
    if (loc) {
      loc.title = spec.title
      loc.description = spec.description
      loc.effect = spec.effect
    }
    return off
  }

  isAvailable(capabilityId: string): boolean {
    const rem = this.remoteCaps.get(capabilityId)
    if (rem) return Boolean(rem.available && this.isEnabledFn(rem.provider_id))
    const loc = this.localCaps.get(capabilityId)
    return Boolean(loc && this.isEnabledFn(loc.providerId))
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
  async callAs<Res = any, Req = unknown>(capabilityId: string, input?: Req, opts?: BrokerCallAsOptions): Promise<Res> {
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
    if (loc && (!remOwner || remOwner.provider_id === loc.providerId)) {
      if (!this.isEnabledFn(loc.providerId) || (callerId !== 'shell' && !this.isEnabledFn(callerId))) {
        throw new Error(`ERR_CAPABILITY_UNAVAILABLE: ${capabilityId}`)
      }
      if (opts?.pluginEndpointBase && callerId !== loc.providerId) {
        const grants = opts.callerGrants || []
        if (!grants.includes(`cap:${capabilityId}`) && !grants.includes('cap:*')) {
          throw new Error(`ERR_CAPABILITY_DENIED: ${callerId} 未获得调用能力 ${capabilityId} 的授权`)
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
    const endpoint = opts?.pluginEndpointBase ? `${opts.pluginEndpointBase}/capabilities/call` : '/api/broker/v1/call'
    const body = opts?.pluginEndpointBase
      ? { capability: capabilityId, input: input ?? {}, timeout_ms: opts?.timeoutMs }
      : { capability: capabilityId, caller_id: callerId, input: input ?? {}, timeout_ms: opts?.timeoutMs }
    const resp = await fetch(endpoint, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal: opts?.signal,
    })
    const data = await resp.json().catch(() => ({}))
    if (!resp.ok) throw new Error(data.error || `Broker HTTP ${resp.status}`)
    void this.refreshTopology()
    return data.result as Res
  }

  syncRemoteCapabilities(list: RemoteCapabilityInfo[]) {
    this.remoteCaps.clear()
    for (const item of list) {
      this.remoteCaps.set(item.id, item)
    }
    this.notify()
  }

  syncTopology(snapshot: BrokerTopologySnapshot) {
    this.topology = snapshot
    this.remoteCaps.clear()
    for (const item of snapshot.capabilities || []) {
      this.remoteCaps.set(item.id, item)
    }
    this.notify()
  }

  getTopology(): BrokerTopologySnapshot | null {
    if (!this.topology && this.localCaps.size === 0) return null
    const mergedCaps: BrokerCapabilityStatus[] = (this.topology?.capabilities || []).map((c) => {
      const loc = this.localCaps.get(c.id)
      if (!loc || loc.providerId !== c.provider_id) return c
      return {
        ...c,
        call_count: (c.call_count || 0) + loc.callCount,
        last_called_at: loc.lastCalledAt || c.last_called_at,
        last_caller: loc.lastCaller || c.last_caller,
        consumers: Array.from(new Set([...(c.consumers || []), ...loc.consumers])).sort(),
      }
    })
    const seen = new Set(mergedCaps.map((c) => c.id))
    let localExtraCalls = 0
    this.localCaps.forEach((loc, id) => {
      localExtraCalls += loc.callCount
      if (!seen.has(id)) {
        mergedCaps.push({
          id,
          title: loc.title || id,
          description: loc.description,
          effect: loc.effect || 'read',
          visibility: 'public',
          provider_id: loc.providerId,
          available: this.isEnabledFn(loc.providerId),
          call_count: loc.callCount,
          last_called_at: loc.lastCalledAt,
          last_caller: loc.lastCaller,
          consumers: Array.from(loc.consumers).sort(),
        })
      }
    })
    const availCount = mergedCaps.filter((c) => c.available && this.isEnabledFn(c.provider_id)).length
    return {
      capabilities: mergedCaps,
      slots: this.topology?.slots || [],
      stats: {
        total_capabilities: mergedCaps.length,
        available_capabilities: availCount,
        total_slots: (this.topology?.slots || []).length,
        total_calls: (this.topology?.stats?.total_calls || 0) + localExtraCalls,
      },
    }
  }

  async refreshTopology(): Promise<BrokerTopologySnapshot | null> {
    try {
      const resp = await fetch('/api/broker/v1/topology')
      if (!resp.ok) return this.getTopology()
      const snap = (await resp.json()) as BrokerTopologySnapshot
      this.syncTopology(snap)
      return this.getTopology()
    } catch {
      return this.getTopology()
    }
  }

  subscribe(cb: () => void): CleanupFn {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  private notify() {
    this.listeners.forEach((fn) => {
      try {
        fn()
      } catch {
        // isolate subscriber errors
      }
    })
  }

  private checkAvailableFor(callerId: string, capabilityId: string): boolean {
    if (!this.isEnabledFn(callerId)) return false
    const rem = this.remoteCaps.get(capabilityId)
    if (rem) return Boolean(rem.available && this.isEnabledFn(rem.provider_id))
    const loc = this.localCaps.get(capabilityId)
    if (loc && this.isEnabledFn(loc.providerId)) return true
    return false
  }

  clientFor(callerId: string): CapabilityBrokerClient {
    return {
      provide: (capabilityId, handler) => {
        if (!capabilityId.startsWith(`${callerId}.`)) {
          throw new Error(`ERR_CAPABILITY_NAMESPACE: capability ${capabilityId} must start with ${callerId}.`)
        }
        const remOwner = this.remoteCaps.get(capabilityId)
        if (remOwner && remOwner.provider_id && remOwner.provider_id !== callerId) {
          throw new Error(`ERR_CAPABILITY_SHADOW: ${capabilityId} is already owned by ${remOwner.provider_id}`)
        }
        const prev = this.localCaps.get(capabilityId)
        if (prev && prev.providerId !== callerId) {
          throw new Error(`ERR_CAPABILITY_SHADOW: ${capabilityId} is already owned by ${prev.providerId}`)
        }
        this.localCaps.set(capabilityId, {
          providerId: callerId,
          callCount: prev?.callCount || 0,
          lastCalledAt: prev?.lastCalledAt,
          lastCaller: prev?.lastCaller,
          consumers: prev?.consumers || new Set(),
          fn: handler,
        })
        this.notify()
        return () => {
          const cur = this.localCaps.get(capabilityId)
          if (cur && cur.providerId === callerId) {
            this.localCaps.delete(capabilityId)
            this.notify()
          }
        }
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
        if (!this.isEnabledFn(callerId)) {
          throw new Error(`ERR_CAPABILITY_UNAVAILABLE: caller ${callerId} is disabled`)
        }
        const remOwner = this.remoteCaps.get(capabilityId)
        const loc = this.localCaps.get(capabilityId)
        if (loc && (!remOwner || remOwner.provider_id === loc.providerId)) {
          if (!this.isEnabledFn(loc.providerId)) {
            throw new Error(`ERR_CAPABILITY_UNAVAILABLE: provider ${loc.providerId} is disabled`)
          }
          const res = await loc.fn(input, { callerId })
          loc.callCount++
          loc.lastCalledAt = new Date().toISOString()
          loc.lastCaller = callerId
          if (callerId && callerId !== loc.providerId) {
            loc.consumers.add(callerId)
          }
          this.notify()
          return res
        }

        const resp = await fetch('/api/broker/v1/call', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            capability: capabilityId,
            caller_id: callerId,
            input: input ?? {},
            timeout_ms: opts?.timeoutMs ?? 10000,
          }),
        })
        const data = await resp.json().catch(() => ({}))
        if (!resp.ok) {
          throw new Error(data.error || `Broker HTTP ${resp.status}`)
        }
        void this.refreshTopology()
        return data.result
      },
      getTopology: () => this.getTopology(),
      refreshTopology: () => this.refreshTopology(),
    }
  }

  slotsFor(contributorId: string): SlotRegistryClient {
    return {
      contributeAction: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        const entry: ActionSlotContribution = {
          ...contribution,
          contributorId: ownerId,
          run: (payload, fallbackCtx) => {
            const boundCtx = this.contextResolver ? this.contextResolver(ownerId) : fallbackCtx
            return contribution.run(payload, boundCtx)
          },
        }
        const prev = this.slotActions.get(entry.target) || []
        this.slotActions.set(
          entry.target,
          [...prev.filter((x) => !(x.id === entry.id && x.contributorId === entry.contributorId)), entry],
        )
        this.notify()
        return () => {
          const list = this.slotActions.get(entry.target) || []
          this.slotActions.set(
            entry.target,
            list.filter((x) => !(x.id === entry.id && x.contributorId === entry.contributorId)),
          )
          this.notify()
        }
      },
      getActions: (targetSlot, payload) => {
        this.touchSlot(targetSlot)
        const list = this.slotActions.get(targetSlot) || []
        return list.filter((item) => {
          if (!this.isEnabledFn(item.contributorId)) return false
          if (item.when) {
            try {
              return Boolean(item.when(payload))
            } catch {
              return false
            }
          }
          return true
        })
      },
      contributeCard: (contribution) => {
        const ownerId = contributorId || contribution.contributorId
        const entry: CardSlotContribution = {
          ...contribution,
          contributorId: ownerId,
          mount: (shadowRoot, container, payload, fallbackCtx) => {
            const boundCtx = this.contextResolver ? this.contextResolver(ownerId) : fallbackCtx
            return contribution.mount(shadowRoot, container, payload, boundCtx)
          },
        }
        const prev = this.slotCards.get(entry.target) || []
        this.slotCards.set(
          entry.target,
          [...prev.filter((x) => !(x.id === entry.id && x.contributorId === entry.contributorId)), entry],
        )
        this.notify()
        return () => {
          const list = this.slotCards.get(entry.target) || []
          this.slotCards.set(
            entry.target,
            list.filter((x) => !(x.id === entry.id && x.contributorId === entry.contributorId)),
          )
          this.notify()
        }
      },
      getCards: (targetSlot, payload) => {
        this.touchSlot(targetSlot)
        const list = this.slotCards.get(targetSlot) || []
        return list.filter((item) => {
          if (!this.isEnabledFn(item.contributorId)) return false
          if (item.when) {
            try {
              return Boolean(item.when(payload))
            } catch {
              return false
            }
          }
          return true
        })
      },
      subscribe: (cb) => this.subscribe(cb),
    }
  }
}
