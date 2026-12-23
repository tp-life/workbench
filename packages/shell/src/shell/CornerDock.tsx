import { useEffect, useRef, type ReactNode } from 'react'

/** Bottom-right corner dock for minimized terminals and background players; publishes --corner-dock-h for toasts. */
export function CornerDock({ children }: { children: ReactNode }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const sync = () => {
      const h = Math.ceil(el.getBoundingClientRect().height)
      document.documentElement.style.setProperty('--corner-dock-h', h > 0 ? `${h + 10}px` : '0px')
    }
    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => {
      ro.disconnect()
      document.documentElement.style.setProperty('--corner-dock-h', '0px')
    }
  }, [])
  return (
    <div ref={ref} className="pointer-events-none fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[65] flex max-w-[calc(100vw-1.5rem)] flex-col items-end gap-2 sm:right-[calc(var(--right-dock-w,0px)+1rem)] sm:max-w-[calc(100vw-2rem)]">
      {children}
    </div>
  )
}
