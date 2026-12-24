import { useEffect } from 'react'

/** Reading themes for rendered prose (ids are the host stylesheet's data-theme values). */
export const PROSE_THEMES: {
  id: string
  label: string
  hint: string
  swatch: [string, string, string]
}[] = [
  {
    id: 'default',
    label: '默认',
    hint: '与面板一致的无衬线排版',
    swatch: ['#ffffff', '#0f1115', '#1f5fd6'],
  },
  {
    id: 'github',
    label: 'GitHub',
    hint: 'README 风格',
    swatch: ['#ffffff', '#1f2328', '#0969da'],
  },
  {
    id: 'notion',
    label: '简约',
    hint: '暖灰文字，留白更多',
    swatch: ['#ffffff', '#37352f', '#eb5757'],
  },
  {
    id: 'serif',
    label: '书卷',
    hint: '衬线正文，适合长文',
    swatch: ['#ffffff', '#222222', '#8a3b12'],
  },
  {
    id: 'paper',
    label: '纸张',
    hint: '米黄底色，护眼',
    swatch: ['#fbf7ef', '#3a3226', '#9a5b13'],
  },
  {
    id: 'dark',
    label: '夜间',
    hint: '深色页面',
    swatch: ['#1e1f22', '#dcdde0', '#6ea8fe'],
  },
]

export const CODE_THEMES: { id: string; label: string; dark?: boolean }[] = [
  { id: 'github', label: 'GitHub' },
  { id: 'atom-one-light', label: 'One Light' },
  { id: 'vs', label: 'Visual Studio' },
  { id: 'github-dark', label: 'GitHub Dark', dark: true },
  { id: 'atom-one-dark', label: 'One Dark', dark: true },
  { id: 'monokai', label: 'Monokai', dark: true },
  { id: 'nord', label: 'Nord', dark: true },
  { id: 'tokyo-night-dark', label: 'Tokyo Night', dark: true },
]

// Static imports so Vite can split each stylesheet into its own small chunk.
const CODE_CSS: Record<string, () => Promise<{ default: string }>> = {
  github: () => import('highlight.js/styles/github.min.css?inline'),
  'github-dark': () => import('highlight.js/styles/github-dark.min.css?inline'),
  'atom-one-light': () => import('highlight.js/styles/atom-one-light.min.css?inline'),
  'atom-one-dark': () => import('highlight.js/styles/atom-one-dark.min.css?inline'),
  monokai: () => import('highlight.js/styles/monokai.min.css?inline'),
  nord: () => import('highlight.js/styles/nord.min.css?inline'),
  'tokyo-night-dark': () => import('highlight.js/styles/tokyo-night-dark.min.css?inline'),
  vs: () => import('highlight.js/styles/vs.min.css?inline'),
}

let applied = ''

/** Loads the highlight.js stylesheet of a code theme into the page (one at a time). */
export function useCodeTheme(theme: string) {
  useEffect(() => {
    const load = CODE_CSS[theme] || CODE_CSS.github
    if (applied === theme) return
    let cancelled = false
    load().then((m) => {
      if (cancelled) return
      let el = document.getElementById('note-code-theme') as HTMLStyleElement | null
      if (!el) {
        el = document.createElement('style')
        el.id = 'note-code-theme'
        document.head.appendChild(el)
      }
      el.textContent = m.default
      applied = theme
    })
    return () => {
      cancelled = true
    }
  }, [theme])
}

