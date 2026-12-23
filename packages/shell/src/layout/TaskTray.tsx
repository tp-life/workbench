import { useCallback, useEffect, useRef, useState } from 'react'
import { Bell, ListChecks, Loader2 } from 'lucide-react'
import { useEscape, usePresence } from '@workbench/ui'
import { openTask, useLive } from '../services/live'
import { TaskRow, useShellModuleLabel as useModuleLabel } from './shared'

const iconBtn = 'ui-icon-btn relative'

/** Top bar button + popover listing running and recently finished background tasks. */
export function TaskTray() {
  const { tasks } = useLive()
  const label = useModuleLabel()
  const [open, setOpen] = useState(false)
  const { mounted, state } = usePresence(open, 120)
  const ref = useRef<HTMLDivElement | null>(null)
  const close = useCallback(() => setOpen(false), [])
  useEscape(open, close)
  useEffect(() => {
    if (!open) return
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [open])

  const running = tasks.filter((t) => t.status === 'running')
  return (
    <div ref={ref} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        title={running.length ? `${running.length} 个后台任务运行中` : '后台任务'}
        aria-expanded={open}
        className={`${iconBtn} ${running.length ? 'text-tone-info' : ''}`}
      >
        {running.length ? <Loader2 className="h-4 w-4 animate-spin" /> : <ListChecks className="h-4 w-4" />}
        {running.length > 0 && (
          <span className="absolute right-0.5 top-0.5 min-w-4 rounded-full bg-tone-info px-1 text-center font-mono text-[10px] font-semibold leading-4 text-white ring-2 ring-canvas">
            {running.length}
          </span>
        )}
      </button>
      {mounted && (
        <div
          data-state={state}
          data-no-drag
          className="ui-pop ui-glass-menu fixed left-2 right-2 top-[calc(3.25rem+env(safe-area-inset-top))] z-50 overflow-hidden rounded-xl border shadow-xl sm:absolute sm:left-auto sm:right-0 sm:top-full sm:mt-2 sm:w-[380px]"
        >
          <div className="flex items-center justify-between border-b border-hairline px-4 py-2.5">
            <span className="text-[13px] font-semibold text-ink">后台任务</span>
            <span className="text-[12px] text-muted">{running.length ? `${running.length} 个运行中` : '没有运行中的任务'}</span>
          </div>
          <div className="max-h-[60vh] overflow-y-auto p-1.5">
            {tasks.length === 0 ? (
              <div className="px-3 py-8 text-center text-[13px] text-muted">暂无后台任务。部署、初始化、构建和安装任务会显示在这里。</div>
            ) : (
              tasks.map((t) => (
                <TaskRow
                  key={t.id}
                  t={t}
                  label={label}
                  onOpen={() => {
                    setOpen(false)
                    openTask(t)
                  }}
                />
              ))
            )}
          </div>
          <div className="border-t border-hairline bg-surface/80 px-4 py-2 text-[11px] text-muted">已结束的任务保留 10 分钟，结果同时记录在通知中心</div>
        </div>
      )}
    </div>
  )
}

/** Top bar bell with the unread count; opens the notification center drawer. */
export function NotificationBell() {
  const { unread, setCenterOpen } = useLive()
  return (
    <button type="button" onClick={() => setCenterOpen(true)} title={unread ? `${unread} 条未读通知` : '通知中心'} aria-label="通知中心" className={iconBtn}>
      <Bell className="h-4 w-4" />
      {unread > 0 && (
        <span key={unread} className="ui-badge-pop absolute right-0.5 top-0.5 min-w-4 rounded-full bg-tone-error px-1 text-center font-mono text-[10px] font-semibold leading-4 text-white ring-2 ring-canvas">
          {unread > 99 ? '99+' : unread}
        </span>
      )}
    </button>
  )
}
