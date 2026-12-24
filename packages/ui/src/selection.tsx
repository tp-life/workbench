// The floating toolbar over selected text in a reading view (articles, snapshots, books) and the AI
// prompts its 翻译 / 解释 actions use.
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

export const SELECTION_PROMPTS = {
  translate: '把选中的这段话翻译成简体中文（已经是中文就翻译成英文），只输出译文。',
  explain: '解释选中的这段话：它在说什么、为什么这么说，结合文章上下文。',
} as const

export interface SelectionAction {
  label: string
  icon: any
  /** range: the selection as it was when the toolbar appeared. */
  run: (text: string, range?: Range) => void
}

/** Floating toolbar above a text selection inside an article body. */
export function useSelectionToolbar(actions: (text: string) => SelectionAction[], lead?: (range: Range, done: () => void) => ReactNode) {
  const [sel, setSel] = useState<{ text: string; x: number; y: number; range: Range } | null>(null)
  const bound = useRef<{ el: HTMLElement; off: () => void } | null>(null)

  const attach = useCallback((el: HTMLElement) => {
    if (bound.current?.el === el) return
    bound.current?.off()
    let touch = false
    let timer = 0
    const show = () => {
      const s = window.getSelection()
      const text = s?.toString().trim() || ''
      if (!s || !text || s.rangeCount === 0 || !el.contains(s.anchorNode)) return setSel(null)
      const range = s.getRangeAt(0).cloneRange()
      const r = range.getBoundingClientRect()
      setSel({ text: text.slice(0, 8000), x: r.left + r.width / 2, y: r.top, range })
    }
    const later = (ms: number) => {
      window.clearTimeout(timer)
      timer = window.setTimeout(show, ms)
    }
    const onDown = (e: PointerEvent) => void (touch = e.pointerType !== 'mouse')
    const onUp = () => later(0)
    // A long press selects without a pointerup, and dragging the handles only reports the selection.
    const onSelection = () => touch && el.contains(window.getSelection()?.anchorNode ?? null) && later(300)
    el.addEventListener('pointerdown', onDown)
    el.addEventListener('pointerup', onUp)
    document.addEventListener('selectionchange', onSelection)
    bound.current = {
      el,
      off: () => {
        window.clearTimeout(timer)
        el.removeEventListener('pointerdown', onDown)
        el.removeEventListener('pointerup', onUp)
        document.removeEventListener('selectionchange', onSelection)
      },
    }
  }, [])
  useEffect(
    () => () => {
      bound.current?.off()
      bound.current = null
    },
    [],
  )

  useEffect(() => {
    if (!sel) return
    const hide = (e: Event) => {
      if ((e.target as HTMLElement)?.closest?.('[data-sel-toolbar]')) return
      setSel(null)
    }
    document.addEventListener('mousedown', hide)
    document.addEventListener('scroll', hide, true)
    window.addEventListener('keydown', hide)
    return () => {
      document.removeEventListener('mousedown', hide)
      document.removeEventListener('scroll', hide, true)
      window.removeEventListener('keydown', hide)
    }
  }, [sel])

  const pad = Math.min(200, Math.max(8, window.innerWidth / 2 - 8))
  const toolbar =
    sel &&
    createPortal(
      <div
        data-sel-toolbar
        role="toolbar"
        aria-label="选中文字操作"
        className="ui-pop fixed z-50 flex max-w-[calc(100vw-16px)] -translate-x-1/2 -translate-y-full flex-wrap items-center justify-center gap-0.5 rounded-lg border border-hairline bg-canvas p-1 shadow-lg"
        style={{ left: Math.max(pad, Math.min(window.innerWidth - pad, sel.x)), top: Math.max(48, sel.y - 8) }}
      >
        {lead?.(sel.range, () => {
          setSel(null)
          window.getSelection()?.removeAllRanges()
        })}
        {actions(sel.text).map((a) => (
          <button
            key={a.label}
            type="button"
            onClick={() => {
              a.run(sel.text, sel.range)
              setSel(null)
              window.getSelection()?.removeAllRanges()
            }}
            className="inline-flex h-7 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-2 text-[12px] text-body hover:bg-surface-strong hover:text-ink"
          >
            <a.icon className="h-3.5 w-3.5" /> {a.label}
          </button>
        ))}
      </div>,
      document.body,
    )
  return { attach, toolbar }
}
