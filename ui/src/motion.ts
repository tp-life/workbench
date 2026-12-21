import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'

export const EXIT_MS = { fast: 130, base: 190 } as const
export const SPRING_EASE = 'cubic-bezier(0.22, 1.24, 0.36, 1)'
export const SPRING_SNAPPY_EASE = 'cubic-bezier(0.34, 1.42, 0.64, 1)'

const reducedMotion = () =>
  typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

/**
 * Keeps an element mounted for `exitMs` after `open` turns false so its closing animation can run.
 * Re-opening during the exit cancels it.
 */
export function usePresence(
  open: boolean,
  exitMs: number = EXIT_MS.base,
): { mounted: boolean; state: 'open' | 'closed' } {
  const [mounted, setMounted] = useState(open)
  useEffect(() => {
    if (open) {
      setMounted(true)
      return
    }
    if (reducedMotion()) {
      setMounted(false)
      return
    }
    const t = window.setTimeout(() => setMounted(false), exitMs)
    return () => window.clearTimeout(t)
  }, [open, exitMs])
  return { mounted: open || mounted, state: open ? 'open' : 'closed' }
}

/**
 * Remembers the last non-null value while an exit animation plays.
 */
export function useLatest<T>(value: T | null | undefined): T | null {
  const ref = useRef<T | null>(value ?? null)
  if (value != null) ref.current = value
  return ref.current
}

/**
 * Positions an indicator element over the active item inside a container (sidebar nav, rail, command list).
 * Items mark themselves with data-active="true".
 */
export function useSlidingIndicator(
  container: RefObject<HTMLElement | null>,
  indicator: RefObject<HTMLElement | null>,
  deps: unknown[],
) {
  const placed = useRef(false)
  useLayoutEffect(() => {
    const c = container.current
    const ind = indicator.current
    if (!c || !ind) return
    const place = () => {
      const el = c.querySelector<HTMLElement>('[data-active="true"]')
      if (!el) {
        ind.style.opacity = '0'
        placed.current = false
        return
      }
      const cr = c.getBoundingClientRect()
      const r = el.getBoundingClientRect()
      const y = r.top - cr.top + c.scrollTop
      if (!placed.current) {
        ind.style.transition = 'none'
        ind.style.transform = `translateY(${y}px)`
        ind.style.height = `${r.height}px`
        void ind.offsetHeight
        ind.style.transition = ''
        placed.current = true
      } else {
        ind.style.transform = `translateY(${y}px)`
        ind.style.height = `${r.height}px`
      }
      ind.style.opacity = '1'
    }
    place()
    const ro = new ResizeObserver(place)
    ro.observe(c)
    return () => ro.disconnect()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)
}

/** Replays a crisp spring entrance animation on `el` whenever `key` changes. */
export function useEnterOnChange(
  el: RefObject<HTMLElement | null>,
  key: string,
  keyframes: Keyframe[],
  duration = 290,
) {
  const first = useRef(true)
  useLayoutEffect(() => {
    if (first.current) {
      first.current = false
      return
    }
    const node = el.current
    if (!node || reducedMotion() || !node.animate) return
    const a = node.animate(keyframes, { duration, easing: SPRING_EASE })
    return () => a.cancel()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
}

export const ENTER_Y: Keyframe[] = [
  { opacity: 0, transform: 'translateY(8px)' },
  { opacity: 1, transform: 'none' },
]
export const ENTER_X: Keyframe[] = [
  { opacity: 0, transform: 'translateX(-8px)' },
  { opacity: 1, transform: 'none' },
]

/**
 * FLIP reordering: children with data-flip-id glide from their previous position to the new one
 * whenever `key` changes.
 */
export function useFlip(
  container: RefObject<HTMLElement | null>,
  key: string,
  opts?: { skipId?: string | null; resetKey?: unknown },
) {
  const rects = useRef(new Map<string, DOMRect>())
  const prevReset = useRef(opts?.resetKey)
  useLayoutEffect(() => {
    const c = container.current
    if (!c) return
    const cr = c.getBoundingClientRect()
    const els = Array.from(c.querySelectorAll<HTMLElement>('[data-flip-id]'))
    const didReset = prevReset.current !== opts?.resetKey
    prevReset.current = opts?.resetKey
    const next = new Map<string, DOMRect>()
    for (const el of els) {
      const id = el.dataset.flipId!
      const b = el.getBoundingClientRect()
      const r = new DOMRect(b.left - cr.left, b.top - cr.top, b.width, b.height)
      next.set(id, r)
      if (didReset || id === opts?.skipId) continue
      const prev = rects.current.get(id)
      if (!prev || reducedMotion() || !el.animate) continue
      const dx = prev.left - r.left
      const dy = prev.top - r.top
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) continue
      el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], {
        duration: 320,
        easing: SPRING_EASE,
      })
    }
    rects.current = next
  }, [container, key, opts?.resetKey, opts?.skipId])
}
