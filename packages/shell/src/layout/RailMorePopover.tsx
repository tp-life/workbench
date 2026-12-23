import { useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { Blocks, Pin, PinOff, Puzzle, RotateCcw, Search, X } from 'lucide-react'
import { useEscape, useFocusTrap, usePresence } from '@workbench/ui'
import { useLive } from '../services/live'
import { extensionGroup, moduleKeywords, shellModuleGroups } from './modules'
import type { SwitcherMeta } from './AppShell'

const TONE_DOT: Record<string, string> = {
  ok: 'bg-tone-ok',
  warn: 'bg-tone-warn',
  error: 'bg-tone-error',
  info: 'bg-tone-info',
  unknown: 'bg-tone-muted',
  muted: 'bg-tone-muted',
}

interface Props {
  open: boolean
  anchorRef: RefObject<HTMLButtonElement | null>
  allModules: SwitcherMeta[]
  pinnedIds: Set<string>
  autoOverflowIds: Set<string>
  activeModule: string
  customized: boolean
  onClose: () => void
  onSelect: (id: string) => void
  onTogglePin: (id: string) => void
  onResetDefault: () => void
  onOpenConnectors: () => void
  onOpenFeatures: () => void
}

function matchesQuery(m: SwitcherMeta, terms: string[]): boolean {
  const haystack = [m.label, m.sub, m.id, m.group || '', ...moduleKeywords(m.id)].map((s) => s.toLowerCase())
  return terms.every((t) => haystack.some((h) => h.includes(t)))
}

/**
 * Popover app launcher anchored to the rail's "更多" button.
 * Lists overflow (unpinned) or all enabled modules grouped by SIDEBAR_GROUPS with live search,
 * alert counts, one-click pinning without closing, and direct links to extensions & feature toggles.
 */
export function RailMorePopover({
  open,
  anchorRef,
  allModules,
  pinnedIds,
  autoOverflowIds,
  activeModule,
  customized,
  onClose,
  onSelect,
  onTogglePin,
  onResetDefault,
  onOpenConnectors,
  onOpenFeatures,
}: Props) {
  const { summary } = useLive()
  const { mounted, state } = usePresence(open, 130)
  const popRef = useRef<HTMLDivElement | null>(null)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const [query, setQuery] = useState('')
  const [view, setView] = useState<'overflow' | 'all'>('overflow')
  const [activeIdx, setActiveIdx] = useState(0)
  const [pos, setPos] = useState({ left: 64, bottom: 12, width: 332, maxHeight: 540 })

  const overflowCount = useMemo(() => allModules.filter((m) => !pinnedIds.has(m.id)).length, [allModules, pinnedIds])
  const pinnedCount = allModules.length - overflowCount

  useEscape(open, onClose)
  useFocusTrap(popRef, open)

  // Reset search & choose sensible initial tab whenever the popover opens.
  useEffect(() => {
    if (!open) return
    setQuery('')
    setActiveIdx(0)
    setView(overflowCount > 0 ? 'overflow' : 'all')
    if (!window.matchMedia?.('(hover: none)').matches) {
      const t = window.setTimeout(() => inputRef.current?.focus(), 20)
      return () => window.clearTimeout(t)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  // Position anchored to the right of the rail button, clamped inside the viewport.
  useEffect(() => {
    if (!open) return
    const place = () => {
      const vw = window.innerWidth
      const vh = window.innerHeight
      const width = Math.min(340, vw - 16)
      const r = anchorRef.current?.getBoundingClientRect()
      if (!r) {
        setPos({ left: 64, bottom: 12, width, maxHeight: Math.min(560, vh - 24) })
        return
      }
      const left = Math.max(8, Math.min(r.right + 10, vw - width - 8))
      const bottom = Math.max(10, Math.min(vh - r.bottom, vh - 240))
      const maxHeight = Math.max(240, Math.min(560, vh - bottom - 16))
      setPos({ left, bottom, width, maxHeight })
    }
    place()
    const onDown = (e: Event) => {
      const t = e.target as Node
      if (popRef.current?.contains(t) || anchorRef.current?.contains(t)) return
      onClose()
    }
    document.addEventListener('mousedown', onDown)
    window.addEventListener('resize', place)
    return () => {
      document.removeEventListener('mousedown', onDown)
      window.removeEventListener('resize', place)
    }
  }, [open, anchorRef, onClose])

  const trimmed = query.trim().toLowerCase()
  const effectiveView = trimmed ? 'all' : view

  // Group items by SIDEBAR_GROUPS for clean browsing inside the popover.
  const grouped = useMemo(() => {
    const terms = trimmed ? trimmed.split(/\s+/).filter(Boolean) : []
    const base = effectiveView === 'overflow' ? allModules.filter((m) => !pinnedIds.has(m.id)) : allModules
    const matched = terms.length ? base.filter((m) => matchesQuery(m, terms)) : base

    const out: { group: string; items: SwitcherMeta[] }[] = []
    const groups = shellModuleGroups()
    const fallback = extensionGroup() || ''
    for (const g of groups) {
      const items = matched.filter((m) => (m.group || fallback) === g)
      if (items.length > 0) out.push({ group: g, items })
    }
    const rest = matched.filter((m) => !groups.includes(m.group || fallback))
    if (rest.length > 0) out.push({ group: '', items: rest })
    return out
  }, [allModules, effectiveView, pinnedIds, trimmed])

  const flatItems = useMemo(() => grouped.flatMap((g) => g.items), [grouped])

  useEffect(() => {
    setActiveIdx(0)
  }, [query, effectiveView])

  const safeIdx = flatItems.length === 0 ? 0 : Math.min(activeIdx, flatItems.length - 1)

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (flatItems.length === 0 ? 0 : (i + 1) % flatItems.length))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (flatItems.length === 0 ? 0 : (i - 1 + flatItems.length) % flatItems.length))
    } else if (e.key === 'Enter' && flatItems[safeIdx]) {
      e.preventDefault()
      const chosen = flatItems[safeIdx]
      onClose()
      onSelect(chosen.id)
    }
  }

  if (!mounted) return null

  let runningIdx = -1

  return createPortal(
    <div
      ref={popRef}
      role="dialog"
      aria-label="更多应用与侧栏管理"
      data-state={state}
      onKeyDown={onKeyDown}
      style={{
        left: pos.left,
        bottom: pos.bottom,
        width: pos.width,
        maxHeight: pos.maxHeight,
        transformOrigin: 'bottom left',
      }}
      className="ui-pop ui-glass-menu fixed z-[75] flex flex-col overflow-hidden rounded-2xl border shadow-2xl"
    >
      {/* Search bar */}
      <div className="flex h-11 shrink-0 items-center gap-2 border-b border-hairline px-3">
        <Search className="h-3.5 w-3.5 shrink-0 text-muted" />
        <input
          ref={inputRef}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="筛选模块或插件…"
          aria-label="筛选模块或插件"
          className="h-full min-w-0 flex-1 bg-transparent text-[13px] text-ink placeholder:text-muted-soft focus:outline-none"
        />
        {query && (
          <button
            type="button"
            onClick={() => setQuery('')}
            aria-label="清除搜索"
            className="flex h-5 w-5 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink"
          >
            <X className="h-3 w-3" />
          </button>
        )}
      </div>

      {/* View tabs & count summary */}
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/60 px-3 py-1.5 text-[11.5px]">
        <div role="tablist" aria-label="视图筛选" className="inline-flex rounded-lg bg-surface-sunken p-0.5">
          <button
            type="button"
            role="tab"
            aria-selected={effectiveView === 'overflow'}
            onClick={() => {
              setQuery('')
              setView('overflow')
            }}
            className={`rounded-md px-2 py-0.5 font-medium transition-colors ${
              effectiveView === 'overflow' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'
            }`}
          >
            未固定 ({overflowCount})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={effectiveView === 'all'}
            onClick={() => setView('all')}
            className={`rounded-md px-2 py-0.5 font-medium transition-colors ${
              effectiveView === 'all' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'
            }`}
          >
            全部 ({allModules.length})
          </button>
        </div>
        <span className="text-[11px] text-muted-soft">侧栏已固定 {pinnedCount}</span>
      </div>

      {/* Grouped module list */}
      <div className="min-h-0 flex-1 overflow-y-auto px-1.5 py-1.5">
        {flatItems.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12.5px] text-muted">
            {trimmed ? (
              '没有匹配的模块或插件'
            ) : (
              <div className="space-y-1">
                <div>全部模块均已固定在侧栏</div>
                <div className="text-[11.5px] text-muted-soft">切换到「全部」或右键侧栏图标即可将低频模块收进这里</div>
              </div>
            )}
          </div>
        ) : (
          grouped.map((g, gi) => (
            <div key={g.group} className={gi > 0 ? 'mt-2' : undefined}>
              <div className="ui-eyebrow px-2.5 pb-1 pt-1">{g.group}</div>
              <div className="space-y-0.5">
                {g.items.map((m) => {
                  runningIdx++
                  const idx = runningIdx
                  const Icon = m.icon
                  const isPinned = pinnedIds.has(m.id)
                  const isCurrent = activeModule === m.id
                  const isHighlighted = idx === safeIdx
                  const isAutoNew = autoOverflowIds.has(m.id)
                  const sum = summary?.summaries.find((s) => s.module_id === m.id)
                  const alerts = sum?.alerts.length || 0
                  const errorish = sum?.state === 'error' || m.state === 'error'

                  return (
                    <div
                      key={m.id}
                      onMouseMove={() => idx !== safeIdx && setActiveIdx(idx)}
                      className={`group flex items-center gap-1 rounded-lg pr-1 transition-colors duration-[var(--duration-fast)] ${
                        isHighlighted ? 'bg-surface-strong/80' : 'hover:bg-surface-strong/60'
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          onClose()
                          onSelect(m.id)
                        }}
                        className="flex min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2 py-1.5 text-left"
                      >
                        <span
                          className={`relative flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border transition-colors ${
                            isCurrent
                              ? 'border-primary/30 bg-primary-soft text-primary'
                              : 'border-hairline-soft bg-canvas text-muted group-hover:text-ink'
                          }`}
                        >
                          <Icon className="h-[16px] w-[16px]" strokeWidth={isCurrent ? 2.1 : 1.85} />
                          {alerts > 0 ? (
                            <span
                              className={`absolute -right-1 -top-1 min-w-4 rounded-full px-1 text-center font-mono text-[9.5px] font-semibold leading-4 text-white ring-2 ring-canvas ${
                                errorish ? 'bg-tone-error-bright' : 'bg-tone-warn-bright'
                              }`}
                            >
                              {alerts > 9 ? '9+' : alerts}
                            </span>
                          ) : m.state && m.state !== 'ok' ? (
                            <span
                              className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full ring-2 ring-canvas ${
                                TONE_DOT[m.state] || 'bg-tone-muted'
                              }`}
                            />
                          ) : null}
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="flex items-center gap-1.5">
                            <span className={`truncate text-[13px] ${isCurrent ? 'font-semibold text-primary' : 'font-medium text-ink'}`}>
                              {m.label}
                            </span>
                            {isCurrent && (
                              <span className="shrink-0 rounded bg-primary-soft px-1 py-px text-[10px] font-medium text-primary-ink">
                                当前
                              </span>
                            )}
                            {isAutoNew && !isCurrent && (
                              <span className="shrink-0 rounded bg-tone-info-soft px-1 py-px text-[10px] font-medium text-tone-info">
                                新
                              </span>
                            )}
                          </span>
                          <span className="block truncate text-[11.5px] text-muted">{m.sub}</span>
                        </span>
                      </button>

                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          onTogglePin(m.id)
                        }}
                        title={isPinned ? '收进「更多」（从侧栏撤下）' : '固定到左侧栏'}
                        aria-label={isPinned ? `将 ${m.label} 收进更多` : `将 ${m.label} 固定到侧栏`}
                        className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-md transition-[color,background-color,transform] duration-[var(--duration-fast)] active:scale-[0.9] ${
                          isPinned
                            ? 'text-primary hover:bg-primary-soft'
                            : 'text-muted-soft hover:bg-canvas hover:text-ink'
                        }`}
                      >
                        {isPinned ? <Pin className="h-3.5 w-3.5 fill-current" strokeWidth={1.9} /> : <PinOff className="h-3.5 w-3.5" strokeWidth={1.8} />}
                      </button>
                    </div>
                  )
                })}
              </div>
            </div>
          ))
        )}
      </div>

      {/* Footer quick links */}
      <div className="flex shrink-0 items-center gap-1 border-t border-hairline bg-surface/85 px-2 py-1.5 text-[12px]">
        <button
          type="button"
          onClick={() => {
            onClose()
            onOpenConnectors()
          }}
          className="flex h-7 items-center gap-1.5 rounded-md px-2 text-body transition-colors hover:bg-surface-strong hover:text-ink"
        >
          <Puzzle className="h-3.5 w-3.5 text-muted" />
          扩展中心
        </button>
        <button
          type="button"
          onClick={() => {
            onClose()
            onOpenFeatures()
          }}
          className="flex h-7 items-center gap-1.5 rounded-md px-2 text-body transition-colors hover:bg-surface-strong hover:text-ink"
        >
          <Blocks className="h-3.5 w-3.5 text-muted" />
          功能模块
        </button>
        {customized && (
          <button
            type="button"
            onClick={onResetDefault}
            title="恢复默认侧栏固定项与顺序"
            className="ml-auto flex h-7 items-center gap-1 rounded-md px-2 text-muted transition-colors hover:bg-surface-strong hover:text-ink"
          >
            <RotateCcw className="h-3 w-3" />
            恢复默认
          </button>
        )}
      </div>
    </div>,
    document.body,
  )
}
