import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCheck, Loader2, Trash2, X } from 'lucide-react'
import { Segmented, useEscape, useFocusTrap, usePresence } from '@workbench/ui'
import { shellApi as api } from '../services/host'
import { useShellChrome as useShell } from '../services/chrome'
import { openLink, resolveActivityLink, useLive, useLiveEvent, type ActivityItem } from '../services/live'
import { homeSwitcherMeta, useSwitcherModules } from '../layout/AppShell'
import { ActivityRow, useShellModuleLabel as useModuleLabel } from '../layout/shared'
import { shellHome } from './config'

const PAGE = 30
const ALL_READ = Number.MAX_SAFE_INTEGER

type SeverityFilter = '' | 'error' | 'warn'

interface Page {
  items: ActivityItem[]
  next_before: number
}

function matches(a: ActivityItem, module: string, severity: SeverityFilter) {
  return (!module || a.module === module) && (!severity || a.severity === severity)
}

/** Right-side drawer listing the persisted activity feed (SQLite) with filters and read state. */
export function NotificationCenter() {
  const { centerOpen, setCenterOpen } = useLive()
  const { confirm, notify } = useShell()
  const label = useModuleLabel()
  const modules = useSwitcherModules()
  const Actions = shellHome().ActivityActions
  const [module, setModuleFilter] = useState('')
  const [severity, setSeverity] = useState<SeverityFilter>('')
  const [items, setItems] = useState<ActivityItem[]>([])
  const [next, setNext] = useState(0)
  const [loading, setLoading] = useState(false)
  const reqId = useRef(0)
  const close = useCallback(() => setCenterOpen(false), [setCenterOpen])
  useEscape(centerOpen, close)
  const presence = usePresence(centerOpen, 180)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, centerOpen, 'container')

  const load = useCallback(
    async (before = 0) => {
      const id = ++reqId.current
      setLoading(true)
      try {
        const q = new URLSearchParams({ limit: String(PAGE) })
        if (before) q.set('before', String(before))
        if (module) q.set('module', module)
        if (severity) q.set('severity', severity)
        const page = await api<Page>(`/api/activity?${q}`)
        if (id !== reqId.current) return
        setItems((prev) => (before ? [...prev, ...page.items] : page.items))
        setNext(page.next_before)
      } catch (e: any) {
        notify(`加载通知失败：${e.message}`, true)
      } finally {
        if (id === reqId.current) setLoading(false)
      }
    },
    [module, severity, notify],
  )

  useEffect(() => {
    if (centerOpen) load()
  }, [centerOpen, load])

  useLiveEvent((m) => {
    if (!centerOpen) return
    if (m.activity && m.seq) {
      const a = m.activity
      if (matches(a, module, severity)) setItems((prev) => (prev.some((x) => x.seq === a.seq) ? prev : [a, ...prev]))
    } else if (m.type === 'activity.read' || m.type === 'activity.cleared' || m.type === 'reset') {
      load()
    }
  })

  const markRead = async (body: { upto?: number; ids?: number[] }) => {
    try {
      await api('/api/activity/read', { method: 'POST', body: JSON.stringify(body) })
      setItems((prev) => prev.map((a) => (body.upto || body.ids?.includes(a.seq) ? { ...a, read: true } : a)))
    } catch (e: any) {
      notify(`标记已读失败：${e.message}`, true)
    }
  }

  const clearAll = () =>
    confirm({
      title: '清空全部通知',
      description: '将删除通知中心里的所有记录，此操作不可撤销。',
      confirmLabel: '清空',
      danger: true,
      onConfirm: async () => {
        await api('/api/activity', { method: 'DELETE' })
        setItems([])
        setNext(0)
      },
    })

  if (!presence.mounted) return null

  return (
    <div ref={layerRef} data-state={presence.state} className="ui-overlay ui-overlay-drawer fixed inset-0 z-[60] flex justify-end">
      <div className="absolute inset-0" onClick={close} />
      <aside role="dialog" aria-modal="true" aria-label="通知中心" className="ui-glass-menu relative flex h-full w-full max-w-[440px] flex-col border-l pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)] shadow-2xl">
        <div className="flex h-12 shrink-0 items-center justify-between border-b border-hairline pl-4 pr-2.5 sm:pl-5 sm:pr-3">
          <span className="text-[14px] font-semibold text-ink">通知中心</span>
          <div className="flex items-center gap-0.5">
            <button type="button" onClick={() => markRead({ upto: ALL_READ })} title="全部标为已读" className="ui-btn ui-btn-ghost h-8 px-2 text-[12px]">
              <CheckCheck className="h-4 w-4" /> 全部已读
            </button>
            <button type="button" onClick={clearAll} title="清空全部通知" aria-label="清空全部通知" className="ui-icon-btn hover:!text-tone-error">
              <Trash2 className="h-4 w-4" />
            </button>
            <button type="button" onClick={close} title="关闭 (Esc)" aria-label="关闭" className="ui-icon-btn">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline px-4 py-2.5 sm:px-5">
          <select value={module} onChange={(e) => setModuleFilter(e.target.value)} className="ui-select-sm w-auto" aria-label="按模块筛选">
            <option value="">全部模块</option>
            {[homeSwitcherMeta(), ...modules].filter((m) => m.id !== 'home').map((m) => (
              <option key={m.id} value={m.id}>
                {m.label}
              </option>
            ))}
          </select>
          <Segmented<SeverityFilter>
            value={severity}
            onChange={setSeverity}
            options={[
              { value: '', label: '全部' },
              { value: 'error', label: '错误' },
              { value: 'warn', label: '警告' },
            ]}
          />
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto p-2">
          {items.length === 0 && !loading && <div className="px-3 py-16 text-center text-[13px] text-muted">暂无通知</div>}
          {items.map((a) => {
            const target = resolveActivityLink(a)
            return (
              <div key={a.seq}>
              <ActivityRow
                a={a}
                label={label}
                clickable={Boolean(target)}
                onOpen={() => {
                  if (!a.read) markRead({ ids: [a.seq] })
                  if (target) {
                    openLink(target)
                    close()
                  }
                }}
              />
              {Actions && <Actions item={a} markRead={() => !a.read && void markRead({ ids: [a.seq] })} />}
              </div>
            )
          })}
          {loading && (
            <div className="flex justify-center py-4">
              <Loader2 className="h-4 w-4 animate-spin text-muted" />
            </div>
          )}
          {!loading && next > 0 && (
            <button type="button" onClick={() => load(next)} className="ui-btn ui-btn-ghost mx-auto my-2 flex h-7 text-[12px]">
              加载更早的通知
            </button>
          )}
        </div>
        <div className="shrink-0 border-t border-hairline bg-surface px-5 py-2 text-[11px] text-muted">通知保存在本机数据库中，保留 30 天（最多 5000 条）</div>
      </aside>
    </div>
  )
}

/** Shows a clickable toast for error activity as it happens (wherever the user currently is). */
export function ErrorToasts() {
  const { notify } = useShell()
  useLiveEvent((m) => {
    if (m.seq && m.activity?.severity === 'error') {
      const link = resolveActivityLink(m.activity)
      notify(m.activity.title, { isError: true, link, actionLabel: '去查看' })
    }
  })
  return null
}

/** Shows actionable toasts for sync conflicts and pending proxyd updates. */
export function SyncAlerts() {
  const { notify } = useShell()
  useLiveEvent((m) => {
    if (!m.seq || !m.activity) return
    if (m.type === 'sync.proxyd_pending') {
      notify(m.activity.title, { link: resolveActivityLink(m.activity), actionLabel: '预览并应用' })
    } else if (m.type === 'sync.conflict') {
      notify(m.activity.title, { link: resolveActivityLink(m.activity), actionLabel: '去处理' })
    }
  })
  return null
}
