import { useSyncExternalStore } from 'react'

/**
 * Unified page visibility across normal browsers and desktop shells (e.g. Tauri tray hiding).
 * Mirrors the state onto `<html data-page-hidden="1">` so CSS can pause infinite animations while hidden.
 */
let desktopHidden = false
const listeners = new Set<() => void>()

export function isPageHidden(): boolean {
  return desktopHidden || (typeof document !== 'undefined' && document.hidden)
}

function syncDom() {
  if (typeof document === 'undefined') return
  if (isPageHidden()) document.documentElement.dataset.pageHidden = '1'
  else delete document.documentElement.dataset.pageHidden
}

function emit() {
  syncDom()
  listeners.forEach((fn) => fn())
}

if (typeof document !== 'undefined') {
  syncDom()
  document.addEventListener('visibilitychange', emit)
}

export function setDesktopHidden(hidden: boolean): void {
  if (desktopHidden === hidden) return
  desktopHidden = hidden
  emit()
}

export function subscribePageVisibility(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export function usePageVisible(): boolean {
  return useSyncExternalStore(subscribePageVisibility, () => !isPageHidden())
}
