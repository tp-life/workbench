import { ShieldOff, type LucideIcon } from 'lucide-react'
import { EmptyState, Notice } from '@workbench/ui'
import { useCapability, useHostLabel } from './services/features'

/**
 * Placeholder for a page whose host capability is missing (e.g. 本机服务 on a server-profile panel).
 * Unlike ModuleDisabled there is no enable button: the host, not the user's switch, decides.
 */
export function CapabilityUnavailable({ cap, title, icon }: { cap: string; title?: string; icon?: LucideIcon }) {
  const c = useCapability(cap)
  const { label } = useHostLabel()
  return (
    <div className="mx-auto max-w-lg pt-12">
      <EmptyState
        icon={icon || ShieldOff}
        title={`「${title || c.title}」在${label === '本机' ? '此主机' : ` ${label} 上`}不可用`}
        description={
          <>
            {c.reason || '当前运行环境不支持该功能。'}
            {c.hint && <span className="mt-2 block text-[12px] text-muted-soft">{c.hint}</span>}
          </>
        }
      />
    </div>
  )
}

/** Inline band for a single action that the host does not allow; renders nothing when available. */
export function CapabilityNotice({ cap }: { cap: string }) {
  const c = useCapability(cap)
  if (c.available) return null
  return (
    <Notice tone="neutral" icon={ShieldOff}>
      {c.title}在此主机不可用{c.reason ? `：${c.reason}` : ''}
      {c.hint && <span className="ml-1 text-muted-soft">{c.hint}</span>}
    </Notice>
  )
}
