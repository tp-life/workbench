import { useState } from 'react'
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  Cpu,
  Layers,
  Lock,
  Play,
  Puzzle,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Zap,
} from 'lucide-react'
import type { WorkbenchBrokerRuntime } from './broker'
import { useBrokerSnapshot } from './brokerHooks'
import { usePlugins } from './plugins/store'
import { ensurePluginActivated } from './plugins/runtime'
import { useModuleLabel } from './services/components'
import { hostToast } from './services/hostUI'

/** A self-test a distribution offers for one capability: the call's input and how to report its result. */
export interface CapabilityProbe {
  input: unknown
  describe: (result: any) => string
}

export interface CapabilityBusPanelProps {
  runtime: WorkbenchBrokerRuntime
  /** Label of a provider/owner module ID (default: the shell's module label, with the ID). */
  moduleLabel?: (id: string) => string
  /** Capabilities with a 自检调用 button, by capability ID. */
  probes?: Record<string, CapabilityProbe>
  onNotify?: (msg: string, isError?: boolean) => void
}

/**
 * Live capability & slot bus inspector: registered backend/frontend capabilities, 4-gate visibility
 * rules, consumer links, live call counts, typed UI/data extension slots, and Manifest v2 lazy
 * activation states.
 */
export function CapabilityBusPanel({ runtime, moduleLabel, probes, onNotify }: CapabilityBusPanelProps) {
  const topology = useBrokerSnapshot(runtime)
  const pluginsState = usePlugins()
  const shellLabel = useModuleLabel()
  const modLabel =
    moduleLabel ||
    ((id: string) => {
      const l = shellLabel(id)
      return l && l !== id ? `${l} (${id})` : id
    })
  const notify = onNotify || ((msg: string, isError?: boolean) => hostToast({ message: msg, tone: isError ? 'error' : 'ok' }))
  const [subTab, setSubTab] = useState<'capabilities' | 'slots' | 'activation'>('capabilities')
  const [filterMod, setFilterMod] = useState<string>('all')
  const [probingId, setProbingId] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)

  const providers = Array.from(new Set(topology.capabilities.map((c) => c.provider_id))).sort()
  const filteredCaps =
    filterMod === 'all' ? topology.capabilities : topology.capabilities.filter((c) => c.provider_id === filterMod)

  const handleRefresh = async () => {
    setRefreshing(true)
    try {
      await runtime.refreshTopology()
    } finally {
      setRefreshing(false)
    }
  }

  const runProbe = async (capId: string) => {
    setProbingId(capId)
    try {
      const probe = probes?.[capId]
      if (probe) {
        const res = await runtime.call<any>(capId, probe.input, { callerId: 'shell' })
        notify(`能力自检成功：${probe.describe(res)}`)
      }
      await runtime.refreshTopology()
    } catch (e: any) {
      notify(`能力自检失败：${e?.message || String(e)}`, true)
    } finally {
      setProbingId(null)
    }
  }

  const allExtensions = pluginsState.plugins

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden text-xs">
      {/* Top KPI & Architecture Summary Bar */}
      <div className="grid grid-cols-2 gap-2.5 border-b border-hairline-soft bg-surface/45 px-4 py-3 sm:grid-cols-4 sm:px-5">
        <div className="rounded-lg border border-hairline bg-canvas px-3 py-2">
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <Zap className="h-3.5 w-3.5 text-primary" />
            开放模块能力
          </div>
          <div className="mt-1 font-mono text-[16px] font-semibold tabular-nums text-ink">
            {topology.stats.available_capabilities}
            <span className="ml-1 text-[11.5px] font-normal text-muted">/ {topology.stats.total_capabilities} 就绪</span>
          </div>
        </div>
        <div className="rounded-lg border border-hairline bg-canvas px-3 py-2">
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <Layers className="h-3.5 w-3.5 text-primary" />
            类型化扩展插槽
          </div>
          <div className="mt-1 font-mono text-[16px] font-semibold tabular-nums text-ink">
            {topology.stats.total_slots}
            <span className="ml-1 text-[11.5px] font-normal text-muted">个注入点</span>
          </div>
        </div>
        <div className="rounded-lg border border-hairline bg-canvas px-3 py-2">
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <Activity className="h-3.5 w-3.5 text-tone-ok" />
            总线累计路由调用
          </div>
          <div className="mt-1 font-mono text-[16px] font-semibold tabular-nums text-ink">
            {topology.stats.total_calls}
            <span className="ml-1 text-[11.5px] font-normal text-muted">次（含环路保护）</span>
          </div>
        </div>
        <div className="rounded-lg border border-hairline bg-canvas px-3 py-2">
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <ShieldCheck className="h-3.5 w-3.5 text-tone-ok" />
            防越权安全门控
          </div>
          <div className="mt-1 text-[12.5px] font-semibold text-ink">四重校验已开启</div>
          <div className="truncate text-[10.5px] text-muted">开关 · 可见性 · cap:* 授权 · 画像</div>
        </div>
      </div>

      {/* Sub-navigation & Refresh */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-4 py-2.5 sm:px-5">
        <div className="flex items-center gap-1 rounded-lg bg-surface-sunken p-0.5">
          {(
            [
              ['capabilities', `模块能力契约 (${topology.capabilities.length})`],
              ['slots', `扩展插槽拓扑 (${topology.slots.length})`],
              ['activation', `按需懒激活调度 (${allExtensions.length})`],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              onClick={() => setSubTab(id)}
              className={`rounded-md px-2.5 py-1 text-[12px] transition ${
                subTab === id ? 'bg-canvas font-medium text-ink shadow-2xs' : 'text-muted hover:text-ink'
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        <div className="flex items-center gap-2">
          {subTab === 'capabilities' && (
            <select
              aria-label="按提供模块筛选"
              value={filterMod}
              onChange={(e) => setFilterMod(e.target.value)}
              className="ui-select !h-7 !py-0 !text-[12px]"
            >
              <option value="all">全部提供方模块</option>
              {providers.map((p) => (
                <option key={p} value={p}>
                  {modLabel(p)}
                </option>
              ))}
            </select>
          )}
          <button
            type="button"
            onClick={handleRefresh}
            title="刷新总线实时状态"
            className="ui-btn h-7 px-2 text-[11.5px]"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            刷新
          </button>
        </div>
      </div>

      {/* Body */}
      <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-4 sm:p-5">
        {subTab === 'capabilities' && (
          <>
            {filteredCaps.map((cap) => {
              const compiledOnly = cap.visibility === 'compiled_only'
              const canProbe = cap.available && !!probes?.[cap.id]
              return (
                <div
                  key={cap.id}
                  className="rounded-xl border border-hairline bg-surface/55 p-3.5 transition-colors hover:border-hairline-strong"
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <code className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[12px] font-semibold text-primary ring-1 ring-inset ring-hairline">
                          {cap.id}
                        </code>
                        <span className="font-semibold text-ink">{cap.title}</span>
                        <span
                          className={`rounded-full px-2 py-0.5 text-[10.5px] font-medium ${
                            cap.available ? 'bg-tone-ok-soft text-tone-ok' : 'bg-surface-strong text-muted'
                          }`}
                        >
                          {cap.available ? '已就绪' : '模块未启用'}
                        </span>
                        {compiledOnly ? (
                          <span className="inline-flex items-center gap-1 rounded-full bg-tone-warn-soft px-2 py-0.5 text-[10.5px] font-medium text-tone-warn">
                            <Lock className="h-2.5 w-2.5" />
                            compiled_only（仅编译期模块）
                          </span>
                        ) : (
                          <span className="rounded-full bg-primary-soft px-2 py-0.5 text-[10.5px] font-medium text-primary-ink">
                            public · 需授权 cap:{cap.id}
                          </span>
                        )}
                        {cap.effect && (
                          <span className="rounded bg-surface-sunken px-1.5 py-0.5 font-mono text-[10.5px] text-muted">
                            {cap.effect}
                          </span>
                        )}
                      </div>
                      {cap.description && <p className="mt-1.5 text-[12px] leading-relaxed text-muted">{cap.description}</p>}
                    </div>

                    <div className="flex shrink-0 items-center gap-2">
                      <span className="font-mono text-[11px] tabular-nums text-muted" title={cap.last_called_at || '尚未调用'}>
                        调用 {cap.call_count} 次
                      </span>
                      {canProbe && (
                        <button
                          type="button"
                          disabled={probingId === cap.id}
                          onClick={() => void runProbe(cap.id)}
                          className="ui-btn h-6 px-2 text-[11px]"
                        >
                          <Play className="h-3 w-3 text-primary" />
                          自检调用
                        </button>
                      )}
                    </div>
                  </div>

                  <div className="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-hairline-soft pt-2 text-[11.5px] text-muted">
                    <span>
                      提供方：<strong className="font-medium text-body">{modLabel(cap.provider_id)}</strong>
                    </span>
                    <span className="flex flex-wrap items-center gap-1">
                      消费方解耦链路：
                      {cap.consumers && cap.consumers.length > 0 ? (
                        cap.consumers.map((c) => (
                          <span
                            key={c}
                            className="inline-flex items-center gap-1 rounded bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-body ring-1 ring-inset ring-hairline"
                          >
                            {c} <ArrowRight className="h-2.5 w-2.5 text-muted-soft" /> {cap.provider_id}
                          </span>
                        ))
                      ) : (
                        <span className="text-muted-soft">按需动态调用</span>
                      )}
                    </span>
                  </div>
                </div>
              )
            })}
          </>
        )}

        {subTab === 'slots' && (
          <>
            {topology.slots.map((slot) => (
              <div key={slot.id} className="rounded-xl border border-hairline bg-surface/55 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <code className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[12px] font-semibold text-primary ring-1 ring-inset ring-hairline">
                      {slot.id}
                    </code>
                    <span className="font-semibold text-ink">{slot.title}</span>
                    <span className="rounded bg-surface-sunken px-1.5 py-0.5 font-mono text-[10.5px] text-muted">
                      {slot.kind === 'card' ? 'Level 2 · ShadowRoot 卡片槽' : `Level 1 · ${slot.kind}`}
                    </span>
                  </div>
                  <span className="text-[11.5px] text-muted">宿主模块：{modLabel(slot.owner_id)}</span>
                </div>
                {slot.description && <p className="mt-1 text-[12px] text-muted">{slot.description}</p>}

                <div className="mt-2.5 border-t border-hairline-soft pt-2.5">
                  <div className="mb-1.5 text-[11px] font-medium text-muted">已注入此插槽的模块与动作：</div>
                  {slot.contributions.length === 0 ? (
                    <div className="text-[11.5px] text-muted-soft">当前暂无注入项（插件可通过 ctx.slots.contributeAction 动态注入）</div>
                  ) : (
                    <div className="flex flex-wrap gap-2">
                      {slot.contributions.map((it) => (
                        <span
                          key={`${it.contributor_id}:${it.contribution.id}`}
                          className="inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-canvas px-2.5 py-1 text-[12px] text-ink"
                        >
                          <Sparkles className="h-3 w-3 text-primary" />
                          <span className="font-medium">{it.contribution.label}</span>
                          <span className="font-mono text-[10.5px] text-muted">← {it.contributor_id}</span>
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            ))}
          </>
        )}

        {subTab === 'activation' && (
          <div className="space-y-2.5">
            <div className="rounded-xl border border-hairline bg-tone-info-soft/45 p-3 text-[12px] leading-relaxed text-body">
              <strong>Manifest v2 按需懒激活机制：</strong>声明了具体 <code className="font-mono">activation_events</code>（如{' '}
              <code className="font-mono">onPage:*</code>、<code className="font-mono">onWidget:*</code>、
              <code className="font-mono">onSlot:*</code>、<code className="font-mono">onCapability:*</code>）的扩展在面板启动时保持{' '}
              <strong>Registered（零 JS 下载与执行）</strong>，仅当命中事件时才即时唤醒。
            </div>

            {allExtensions.length === 0 ? (
              <div className="rounded-xl border border-dashed border-hairline p-8 text-center text-muted">
                当前尚未安装前端插件或动态连接器（可在「前端插件」标签页安装体验）
              </div>
            ) : (
              allExtensions.map((p) => {
                const rt = pluginsState.runtime[p.id]
                const status = rt?.status || 'idle'
                const events = p.manifest?.activation_events?.length
                  ? p.manifest.activation_events
                  : ['onStartupFinished (v1 默认)']
                return (
                  <div key={p.id} className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline bg-surface/55 p-3.5">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <Puzzle className="h-3.5 w-3.5 text-primary" />
                        <span className="font-semibold text-ink">{p.name}</span>
                        <span className="font-mono text-[11px] text-muted">
                          {p.id} · v{p.version || '1.0.0'} · Manifest v{p.manifest?.manifest_version || 1}
                        </span>
                        {status === 'active' ? (
                          <span className="inline-flex items-center gap-1 rounded-full bg-tone-ok-soft px-2 py-0.5 text-[10.5px] font-medium text-tone-ok">
                            <CheckCircle2 className="h-3 w-3" />
                            已激活{rt?.activatedBy ? ` (${rt.activatedBy})` : ''}
                          </span>
                        ) : status === 'registered' ? (
                          <span className="inline-flex items-center gap-1 rounded-full bg-primary-soft px-2 py-0.5 text-[10.5px] font-medium text-primary-ink">
                            <Cpu className="h-3 w-3" />
                            待唤醒 · 0 JS 开销
                          </span>
                        ) : (
                          <span className="rounded-full bg-surface-strong px-2 py-0.5 text-[10.5px] text-muted">{status}</span>
                        )}
                      </div>
                      <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
                        <span>唤醒事件：</span>
                        {events.map((ev) => (
                          <code key={ev} className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10.5px] ring-1 ring-inset ring-hairline">
                            {ev}
                          </code>
                        ))}
                      </div>
                    </div>
                    {status === 'registered' && p.enabled && (
                      <button
                        type="button"
                        onClick={() => void ensurePluginActivated(p.id, 'manual:inspector')}
                        className="ui-btn h-7 px-2.5 text-[11.5px]"
                      >
                        立即唤醒
                      </button>
                    )}
                  </div>
                )
              })
            )}
          </div>
        )}
      </div>
    </div>
  )
}
