import type {
  ActionSlotContribution,
  CapabilityBrokerClient,
  CleanupFn,
  SlotRegistryClient,
} from '@workbench/sdk'

export interface RemoteCapabilityInfo {
  id: string
  provider_id: string
  title: string
  available: boolean
}

type LocalHandler = {
  providerId: string
  fn: (input: any, meta: { callerId: string }) => Promise<any> | any
}

export class WorkbenchBrokerRuntime {
  private localCaps = new Map<string, LocalHandler>()
  private remoteCaps = new Map<string, RemoteCapabilityInfo>()
  private slotActions = new Map<string, ActionSlotContribution[]>()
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

  subscribe(cb: () => void): CleanupFn {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  private notify() {
    this.listeners.forEach((fn) => fn())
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
      isAvailable: (capabilityId) => {
        if (!this.isEnabledFn(callerId)) return false
        const loc = this.localCaps.get(capabilityId)
        if (loc && this.isEnabledFn(loc.providerId)) return true
        const rem = this.remoteCaps.get(capabilityId)
        return Boolean(rem && rem.available && this.isEnabledFn(rem.provider_id))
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
            caller_kind: 'builtin',
            input: input ?? {},
            timeout_ms: opts?.timeoutMs ?? 5000,
          }),
        })
        const data = await resp.json().catch(() => ({}))
        if (!resp.ok) {
          throw new Error(data.error || `Broker HTTP ${resp.status}`)
        }
        return data.result
      },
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
      subscribe: (cb) => this.subscribe(cb),
    }
  }
}
