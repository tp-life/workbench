import { useEffect, useMemo, useRef, useState } from 'react'
import { CornerDownLeft, Loader2, Search, X } from 'lucide-react'
import { useEscape, useFocusTrap, useSlidingIndicator } from '@workbench/ui'
import type { ShellCommand as CommandItem, ShellCommandSearch as CommandSearch } from '../services/commands'
import { paletteTags } from './modules'

type ModuleId = string

interface Props {
  open: boolean
  module: ModuleId
  commands: CommandItem[]
  searches: CommandSearch[]
  moduleLabels?: Record<string, string>
  onClose: () => void
  onRun: (item: CommandItem) => void
}


function scoreCommand(it: CommandItem, q: string, terms: string[], currentModule: ModuleId, labels: Record<string, string>): number {
  const title = it.title.toLowerCase()
  const category = it.category.toLowerCase()
  const sub = (it.sub || '').toLowerCase()
  const keywords = (it.keywords || []).map((k) => k.toLowerCase())
  const modLabel = (labels[it.module] || '').toLowerCase()
  const haystack = [title, category, sub, modLabel, ...keywords]

  for (const t of terms) {
    if (!haystack.some((h) => h.includes(t))) return 0
  }

  let score = 0
  if (title === q) score += 1000
  else if (title.startsWith(q)) score += 600
  else if (title.includes(q)) score += 350

  if (keywords.some((k) => k === q)) score += 500
  else if (keywords.some((k) => k.startsWith(q))) score += 260
  else if (keywords.some((k) => k.includes(q))) score += 140

  if (sub.includes(q)) score += 100
  if (category.includes(q) || (modLabel && modLabel.includes(q))) score += 80
  if (score === 0) score = 50

  const isMenu = it.id.startsWith('menu:')
  if (isMenu) score += 120
  else if (it.module === currentModule) score += 30

  return score
}

export function CommandPalette({ open, module, commands, searches, moduleLabels, onClose, onRun }: Props) {
  const [query, setQuery] = useState('')
  const [activeIdx, setActiveIdx] = useState(0)
  const [remote, setRemote] = useState<CommandItem[]>([])
  const [searching, setSearching] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)
  const indRef = useRef<HTMLDivElement | null>(null)

  const labels = useMemo(() => ({ ...paletteTags(), ...moduleLabels }), [moduleLabels])

  useEscape(open, onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, open)

  useEffect(() => {
    if (!open) return
    setQuery('')
    setActiveIdx(0)
    setRemote([])
    setTimeout(() => inputRef.current?.focus(), 20)
  }, [open])

  // Debounced async search sources (e.g. "installed but not yet managed" local services).
  useEffect(() => {
    const q = query.trim()
    if (!open || q.length < 2 || searches.length === 0) {
      setRemote([])
      setSearching(false)
      return
    }
    const ctrl = new AbortController()
    setSearching(true)
    const timer = setTimeout(async () => {
      const results = await Promise.all(searches.map((fn) => fn(q, ctrl.signal).catch(() => [] as CommandItem[])))
      if (!ctrl.signal.aborted) {
        setRemote(results.flat().slice(0, 20))
        setSearching(false)
      }
    }, 250)
    return () => {
      ctrl.abort()
      clearTimeout(timer)
    }
  }, [query, open, searches])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) {
      const currentOwn = commands
        .filter((c) => c.module === module && !c.id.startsWith('menu:') && c.category !== '面板设置' && c.category !== '外观主题')
        .slice(0, 8)
      const menuItems = commands.filter((c) => c.id.startsWith('menu:'))
      const globalItems = commands.filter((c) => c.category === '面板设置' || c.category === '外观主题')
      return [...currentOwn, ...menuItems, ...globalItems]
    }
    const terms = q.split(/\s+/).filter(Boolean)
    const local = commands
      .map((item) => ({ item, score: scoreCommand(item, q, terms, module, labels) }))
      .filter((x) => x.score > 0)
      .sort((a, b) => b.score - a.score)
      .slice(0, 24)
      .map((x) => x.item)
    return [...local, ...remote]
  }, [commands, labels, module, query, remote])

  useEffect(() => {
    setActiveIdx(0)
  }, [query])

  const safeActiveIdx = filtered.length === 0 ? 0 : Math.min(activeIdx, filtered.length - 1)

  useSlidingIndicator(listRef, indRef, [safeActiveIdx, filtered.length, open])

  const choose = (it: CommandItem) => {
    if (!open) return
    onClose()
    onRun(it)
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i + 1) % filtered.length))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i - 1 + filtered.length) % filtered.length))
    } else if (e.key === 'Enter' && filtered[safeActiveIdx]) {
      e.preventDefault()
      choose(filtered[safeActiveIdx])
    }
  }

  // Group consecutive items by category for section headings.
  let lastCat = ''
  return (
    <div
      ref={layerRef}
      onClick={onClose}
      data-state={open ? 'open' : 'closed'}
      className="ui-overlay fixed inset-0 z-[65] flex items-start justify-center px-3 pt-[max(1rem,env(safe-area-inset-top))] sm:px-4 sm:pt-[14vh]"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        role="dialog"
        aria-modal="true"
        aria-label="快捷搜索与跳转"
        className="ui-glass-menu flex max-h-[82dvh] w-full max-w-[600px] flex-col overflow-hidden rounded-2xl border shadow-2xl sm:max-h-[64vh]"
      >
        <div className="flex h-12 items-center gap-3 border-b border-hairline px-3.5 sm:px-4">
          {searching ? <Loader2 className="h-4 w-4 shrink-0 animate-spin text-primary" /> : <Search className="h-4 w-4 shrink-0 text-muted" />}
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索菜单、页面、服务、终端、日志、操作…"
            role="combobox"
            aria-expanded
            aria-controls="cmd-list"
            className="h-full min-w-0 flex-1 bg-transparent text-[15px] text-ink placeholder:text-muted-soft focus:outline-none sm:text-[14px]"
          />
          <kbd className="ui-kbd max-sm:hidden">Esc</kbd>
          <button type="button" onClick={onClose} aria-label="关闭搜索" className="ui-icon-btn -mr-1.5 sm:hidden">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div id="cmd-list" ref={listRef} role="listbox" className="relative min-h-0 flex-1 overflow-y-auto p-1.5">
          <div
            ref={indRef}
            aria-hidden
            className="pointer-events-none absolute left-1.5 right-1.5 top-0 rounded-lg bg-primary-soft/80 opacity-0 transition-[transform,height,opacity] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)]"
          />
          {filtered.length === 0 ? (
            <div className="py-12 text-center text-[13px] text-muted">{searching ? '正在搜索笔记、日程、收藏与本机服务…' : '没有匹配的结果'}</div>
          ) : (
            filtered.map((it, idx) => {
              const Icon = it.icon
              const active = idx === safeActiveIdx
              const heading = it.category !== lastCat
              lastCat = it.category
              const tag = it.badge ?? (it.module !== module ? labels[it.module] || it.module : '')
              return (
                <div key={it.id} className="relative z-10">
                  {heading && <div className="ui-eyebrow px-2.5 pb-1 pt-2.5">{it.category}</div>}
                  <button
                    type="button"
                    role="option"
                    aria-selected={active}
                    data-active={active}
                    ref={active ? (el) => el?.scrollIntoView({ block: 'nearest' }) : undefined}
                    onMouseMove={() => idx !== safeActiveIdx && setActiveIdx(idx)}
                    onClick={() => choose(it)}
                    className={`flex h-10 w-full items-center justify-between gap-3 rounded-lg px-2.5 text-left text-[13px] transition-colors duration-[var(--duration-fast)] ${
                      active ? 'text-ink' : 'text-body'
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2.5">
                      <Icon className={`h-4 w-4 shrink-0 transition-colors duration-[var(--duration-fast)] ${active ? 'text-primary' : 'text-muted'}`} />
                      <span className="truncate font-medium">{it.title}</span>
                      {it.sub && <span className="truncate font-mono text-[11px] text-muted-soft">{it.sub}</span>}
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5">
                      {tag && <span className="rounded-sm bg-surface-sunken px-1.5 py-px text-[11px] text-muted">{tag}</span>}
                      {active && <CornerDownLeft className="h-3.5 w-3.5 text-primary" />}
                    </span>
                  </button>
                </div>
              )
            })
          )}
        </div>
        <div className="hidden h-9 shrink-0 items-center gap-4 border-t border-hairline bg-surface/80 px-4 text-[11px] text-muted sm:flex">
          <span className="flex items-center gap-1">
            <kbd className="ui-kbd">↑</kbd>
            <kbd className="ui-kbd">↓</kbd> 选择
          </span>
          <span className="flex items-center gap-1">
            <kbd className="ui-kbd">↵</kbd> 打开
          </span>
          <span className="ml-auto">输入两个字以上会同时搜索笔记、日程、收藏与本机服务</span>
        </div>
      </div>
    </div>
  )
}
