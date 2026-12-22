import { useEffect, useRef } from 'react'
import { isPageHidden, subscribePageVisibility } from '../visibility'

/*
 * Shared polling for data refreshes (not for UI clocks/tickers).
 *
 * Differences from a bare setInterval:
 *  - Pauses while the browser tab is hidden; when it becomes visible again an overdue poll runs at
 *    once and the cadence resumes.
 *  - Chains timeouts: the next poll is scheduled only after the previous one settles, so a slow
 *    backend (SSH, remote APIs) never piles up overlapping requests.
 *  - Errors thrown by the poll function are swallowed here; callers keep their own error state.
 */

export interface PollingOptions {
  /** Run once right away (default true). Set false when the caller already loaded. */
  immediate?: boolean
}

const localDay = (ms: number) => {
  const d = new Date(ms)
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`
}

/** Starts polling `fn` every `intervalMs`; returns a stop function. Usable inside an effect. */
export function startPolling(fn: () => unknown, intervalMs: number, opts: PollingOptions = {}): () => void {
  if (!(intervalMs > 0)) {
    // No cadence: behave like a one-shot load.
    if (opts.immediate !== false) void Promise.resolve().then(fn).catch(() => {})
    return () => {}
  }
  let stopped = false
  let timer: number | undefined
  let running = false
  let lastRun = opts.immediate === false ? Date.now() : 0
  let lastDay = lastRun ? localDay(lastRun) : ''

  const clear = () => {
    if (timer !== undefined) window.clearTimeout(timer)
    timer = undefined
  }
  const schedule = (delay: number) => {
    clear()
    if (stopped || isPageHidden()) return
    timer = window.setTimeout(run, Math.max(0, delay))
  }
  const run = async () => {
    timer = undefined
    if (stopped || running) return
    running = true
    const now = Date.now()
    lastRun = now
    lastDay = localDay(now)
    try {
      await fn()
    } catch {
      // the caller owns error reporting
    } finally {
      running = false
    }
    schedule(intervalMs)
  }
  const wakeIfStale = (force = false) => {
    if (stopped || isPageHidden() || running) return
    const now = Date.now()
    if (force || !lastRun || localDay(now) !== lastDay) {
      schedule(0)
      return
    }
    const elapsed = now - lastRun
    if (elapsed >= intervalMs) schedule(0)
    else schedule(intervalMs - elapsed)
  }
  const onVisibility = () => {
    if (stopped) return
    if (isPageHidden()) {
      clear()
      return
    }
    wakeIfStale(false)
  }
  const onOnline = () => wakeIfStale(true)
  const onFocus = () => {
    if (stopped || isPageHidden() || running) return
    const now = Date.now()
    if (!lastRun || now - lastRun >= intervalMs || localDay(now) !== lastDay) {
      schedule(0)
    }
  }

  const unsubVisibility = subscribePageVisibility(onVisibility)
  window.addEventListener('online', onOnline)
  window.addEventListener('focus', onFocus)
  if (opts.immediate === false) schedule(intervalMs)
  else if (!isPageHidden()) void run()

  return () => {
    stopped = true
    clear()
    unsubVisibility()
    window.removeEventListener('online', onOnline)
    window.removeEventListener('focus', onFocus)
  }
}

/**
 * Polls `fn` every `intervalMs` while `enabled`. Like the effects it replaces, a change of
 * `fn` (memoize it with useCallback), `intervalMs` or `enabled` restarts polling — with an immediate
 * run unless `immediate: false`.
 */
export function usePolling(fn: () => unknown, intervalMs: number, enabled = true, opts: PollingOptions = {}): void {
  const immediate = opts.immediate !== false
  const fnRef = useRef(fn)
  fnRef.current = fn
  useEffect(() => {
    if (!enabled || !(intervalMs > 0)) return
    return startPolling(() => fnRef.current(), intervalMs, { immediate })
    // `fn` is a dependency on purpose: a new callback (new filters, new id) means reload now.
  }, [enabled, intervalMs, immediate, fn])
}
