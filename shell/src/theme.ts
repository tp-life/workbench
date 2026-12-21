import { useCallback, useEffect, useState } from 'react'

export type ThemePreference = 'system' | 'light' | 'dark'
export type ResolvedTheme = 'light' | 'dark'

const DEFAULT_STORAGE_KEY = 'workbench_theme'
const LIGHT_META = '#f4f6fa'
const DARK_META = '#0d1017'

function readStoredPreference(storageKey: string): ThemePreference {
  try {
    const v = localStorage.getItem(storageKey)
    if (v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    // ignore
  }
  return 'system'
}

export function getSystemTheme(): ResolvedTheme {
  if (typeof window === 'undefined') return 'light'
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

export function resolveTheme(pref: ThemePreference): ResolvedTheme {
  return pref === 'system' ? getSystemTheme() : pref
}

let switchTimer: ReturnType<typeof setTimeout> | undefined

/** Applies the resolved theme to <html data-theme> and updates <meta name="theme-color">. */
export function applyThemeToDom(resolved: ResolvedTheme, animate = false) {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  const prev = root.dataset.theme
  if (animate && prev && prev !== resolved) {
    root.classList.add('theme-switching')
    if (switchTimer) clearTimeout(switchTimer)
    switchTimer = setTimeout(() => root.classList.remove('theme-switching'), 260)
  }
  root.dataset.theme = resolved
  root.style.colorScheme = resolved
  const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (meta) meta.content = resolved === 'dark' ? DARK_META : LIGHT_META
}

/** Manages theme preference (system / light / dark), persisted to localStorage and synced with OS changes. */
export function useThemeController(storageKey: string = DEFAULT_STORAGE_KEY) {
  const [preference, setPreferenceState] = useState<ThemePreference>(() => readStoredPreference(storageKey))
  const [system, setSystem] = useState<ResolvedTheme>(getSystemTheme)
  const resolved: ResolvedTheme = preference === 'system' ? system : preference

  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-color-scheme: dark)')
    if (!mq) return
    const onChange = () => setSystem(mq.matches ? 'dark' : 'light')
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  const initial = useState(true)
  useEffect(() => {
    const isFirst = initial[0]
    if (isFirst) initial[1](false)
    applyThemeToDom(resolved, !isFirst)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resolved])

  const setTheme = useCallback(
    (next: ThemePreference) => {
      setPreferenceState(next)
      try {
        localStorage.setItem(storageKey, next)
      } catch {
        // ignore
      }
    },
    [storageKey],
  )

  const cycleTheme = useCallback(() => {
    setPreferenceState((cur) => {
      const next: ThemePreference = cur === 'system' ? 'light' : cur === 'light' ? 'dark' : 'system'
      try {
        localStorage.setItem(storageKey, next)
      } catch {
        // ignore
      }
      return next
    })
  }, [storageKey])

  return { theme: preference, resolvedTheme: resolved, setTheme, cycleTheme }
}
