import React, { useEffect, useState } from 'react'
import { Layers, RefreshCw, ShieldCheck } from 'lucide-react'
import { EmptyState, Pill } from '@workbench/ui'
import type { BrokerTopologySnapshot } from '@workbench/sdk'
import type { WorkbenchBrokerRuntime } from './broker'

export function CapabilityBusPanel({ runtime }: { runtime: WorkbenchBrokerRuntime }) {
  const [snap, setSnap] = useState<BrokerTopologySnapshot | null>(() => runtime.getTopology())
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    setSnap(runtime.getTopology())
    return runtime.subscribe(() => setSnap(runtime.getTopology()))
  }, [runtime])

  const handleRefresh = async () => {
    setLoading(true)
    try {
      const next = await runtime.refreshTopology()
      setSnap(next)
    } finally {
      setLoading(false)
    }
  }

  const caps = snap?.capabilities || []
  const slots = snap?.slots || []

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <Pill tone="ok" label={`就绪能力 ${snap?.stats.available_capabilities ?? 0}/${snap?.stats.total_capabilities ?? 0}`} />
          <Pill tone="info" label={`扩展插槽 ${snap?.stats.total_slots ?? 0}`} />
          <Pill tone="muted" label={`累计调用 ${snap?.stats.total_calls ?? 0}`} />
        </div>
        <button
          type="button"
          className="ui-btn"
          style={{ height: 28, fontSize: 12 }}
          disabled={loading}
          onClick={() => void handleRefresh()}
        >
          <RefreshCw size={12} />
          <span>{loading ? '同步中…' : '刷新拓扑'}</span>
        </button>
      </div>

      {caps.length === 0 && slots.length === 0 ? (
        <EmptyState
          title="当前暂无跨模块能力或插槽注册"
          hint="当挂载的功能模块通过 Broker 暴露版本化能力或插槽时，四重防越权门控状态与调用计数会实时展示在此。"
        />
      ) : (
        <>
          {caps.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, fontWeight: 600 }}>
                <ShieldCheck size={14} />
                <span>已注册版本化能力（4-Gate 防越权与遥测）</span>
              </div>
              {caps.map((cap) => (
                <div
                  key={cap.id}
                  style={{
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-md)',
                    background: 'var(--color-surface)',
                    border: '1px solid var(--color-hairline)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 5,
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                      <span className="font-mono" style={{ fontSize: 12.5, fontWeight: 600 }}>
                        {cap.id}
                      </span>
                      <Pill tone={cap.available ? 'ok' : 'warn'} label={cap.available ? '就绪' : '已熔断'} />
                      <Pill
                        tone={cap.visibility === 'compiled_only' ? 'warn' : 'muted'}
                        label={cap.visibility === 'compiled_only' ? '仅编译模块' : '公开授权'}
                      />
                      {cap.effect && <Pill tone="info" label={cap.effect} />}
                    </div>
                    <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                      提供方: {cap.provider_id} · 调用 {cap.call_count || 0} 次
                    </span>
                  </div>
                  {(cap.title || cap.description) && (
                    <div style={{ fontSize: 12, color: 'var(--color-muted)' }}>
                      {cap.title}
                      {cap.description ? ` — ${cap.description}` : ''}
                    </div>
                  )}
                  {cap.consumers && cap.consumers.length > 0 && (
                    <div style={{ fontSize: 11.5, color: 'var(--color-subtle)' }}>
                      消费方模块: <span className="font-mono">{cap.consumers.join(', ')}</span>
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

          {slots.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, fontWeight: 600 }}>
                <Layers size={14} />
                <span>声明式扩展插槽拓扑</span>
              </div>
              {slots.map((sl) => (
                <div
                  key={sl.id}
                  style={{
                    padding: '9px 12px',
                    borderRadius: 'var(--radius-md)',
                    background: 'var(--color-surface)',
                    border: '1px solid var(--color-hairline)',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 8,
                    flexWrap: 'wrap',
                  }}
                >
                  <div>
                    <span className="font-mono" style={{ fontSize: 12.5, fontWeight: 600 }}>
                      {sl.id}
                    </span>
                    <span style={{ fontSize: 12, color: 'var(--color-muted)', marginLeft: 8 }}>
                      ({sl.title} · 宿主: {sl.owner_id})
                    </span>
                  </div>
                  <Pill
                    tone={(sl.contributions || []).length > 0 ? 'info' : 'muted'}
                    label={`活跃注入 ${(sl.contributions || []).length} 项`}
                  />
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  )
}
