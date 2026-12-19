import type {
  ActionSlotContribution,
  BrokerCapabilityStatus,
  BrokerTopologySnapshot,
  CapabilityBrokerClient,
  CardSlotContribution,
  CleanupFn,
  SlotRegistryClient,
} from '@workbench/sdk'

export type RemoteCapabilityInfo = BrokerCapabilityStatus

type LocalHandler = {
  providerId: string
  fn: (input: any, meta: { callerId: string }) => Promise<any> | any
}

export class WorkbenchBrokerRuntime {
  private localCaps = new Map<string, LocalHandler>()
  private remoteCaps = new Map<string, RemoteCapabilityInfo>()
  private topology: BrokerTopologySnapshot | null = null
  private slotActions = new Map<string, ActionSlotContribution[]>()
  private slotCards = new Map<string, CardSlotContribution[]>()
  private listeners = new Set<() => void>()
  private isEnabledFn: (moduleId: string) => boolean

  constructor(isEnabledFn: (moduleId: string) => boolean) {
    this.isEnabledFn = isEnabledFn
  }

  setEnabledCheck(fn: (moduleId: string) => boolean) {
    this.isEnabledFn = fn
    this.notify()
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
    const mergedCaps: BrokerCapabilityStatus[] = [...(this.topology?.capabilities || [])]
    const seen = new Set(mergedCaps.map((c) => c.id))
    this.localCaps.forEach((loc, id) => {
      if (!seen.has(id)) {
        mergedCaps.push({
          id,
          title: id,
          effect: 'read',
          visibility: 'public',
          provider_id: loc.providerId,
          available: this.isEnabledFn(loc.providerId),
          call_count: 0,
          consumers: [],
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
        total_calls: this.topology?.stats?.total_calls || 0,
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
    this.listeners.forEach((fn) => fn())
  }

  private checkAvailableFor(callerId: string, capabilityId: string): boolean {
    if (!this.isEnabledFn(callerId)) return false
    const loc = this.localCaps.get(capabilityId)
    if (loc && this.isEnabledFn(loc.providerId)) return true
    const rem = this.remoteCaps.get(capabilityId)
    return Boolean(rem && rem.available && this.isEnabledFn(rem.provider_id))
  }

  clientFor(callerId: string): CapabilityBrokerClient {
    return {
      provide: (capabilityId, handler) => {
        this.localCaps.set(capabilityId, { providerId: callerId, fn: handler })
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
        const loc = this.localCaps.get(capabilityId)
        if (loc) {
          if (!this.isEnabledFn(loc.providerId)) {
            throw new Error(`ERR_CAPABILITY_UNAVAILABLE: provider ${loc.providerId} is disabled`)
          }
          return await loc.fn(input, { callerId })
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
        return data.result
      },
      getTopology: () => this.getTopology(),
      refreshTopology: () => this.refreshTopology(),
    }
  }

  slotsFor(contributorId: string): SlotRegistryClient {
    return {
      contributeAction: (contribution) => {
        const entry: ActionSlotContribution = {
          ...contribution,
          contributorId: contribution.contributorId || contributorId,
        }
        const prev = this.slotActions.get(entry.target) || []
        this.slotActions.set(entry.target, [...prev.filter((x) => x.id !== entry.id), entry])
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
        const list = this.slotActions.get(targetSlot) || []
        return list.filter((item) => {
          if (!this.isEnabledFn(item.contributorId)) return false
          if (item.when && !item.when(payload)) return false
          return true
        })
      },
      contributeCard: (contribution) => {
        const entry: CardSlotContribution = {
          ...contribution,
          contributorId: contribution.contributorId || contributorId,
        }
        const prev = this.slotCards.get(entry.target) || []
        this.slotCards.set(entry.target, [...prev.filter((x) => x.id !== entry.id), entry])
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
        const list = this.slotCards.get(targetSlot) || []
        return list.filter((item) => {
          if (!this.isEnabledFn(item.contributorId)) return false
          if (item.when && !item.when(payload)) return false
          return true
        })
      },
      subscribe: (cb) => this.subscribe(cb),
    }
  }
}
