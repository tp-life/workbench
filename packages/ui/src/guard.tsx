import { createContext, useCallback, useContext, useEffect, useRef, type ReactNode } from 'react'

/*
 * Esc closes only the topmost layer: handlers form a stack in activation order, so a confirm
 * dialog opened over another dialog closes alone. One stack per page: every distribution and
 * module shares the copy bundled with @workbench/ui.
 */
const stack: { current: () => void }[] = []

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.isComposing) return
  const top = stack[stack.length - 1]
  if (!top) return
  e.stopPropagation()
  top.current()
}

export function useEscape(active: boolean, onClose: () => void) {
  const ref = useRef(onClose)
  ref.current = onClose
  useEffect(() => {
    if (!active) return
    const entry = { current: () => ref.current() }
    if (stack.length === 0) window.addEventListener('keydown', onKey)
    stack.push(entry)
    return () => {
      const i = stack.indexOf(entry)
      if (i >= 0) stack.splice(i, 1)
      if (stack.length === 0) window.removeEventListener('keydown', onKey)
    }
  }, [active])
}

export interface DiscardConfirmOptions {
  title: string
  description: string
  confirmLabel: string
  danger: boolean
}

/** Asks the user to confirm; resolves true to go ahead. */
export type DiscardConfirm = (opts: DiscardConfirmOptions) => Promise<boolean>

const fallbackConfirm: DiscardConfirm = async (o) => (typeof window === 'undefined' ? true : window.confirm(`${o.title}\n${o.description}`))

const ConfirmContext = createContext<DiscardConfirm>(fallbackConfirm)

/** Lets the shell show its own confirm dialog for useFormGuard (default: window.confirm). */
export function UIConfirmProvider({ confirm, children }: { confirm: DiscardConfirm; children: ReactNode }) {
  return <ConfirmContext.Provider value={confirm}>{children}</ConfirmContext.Provider>
}

/*
 * Esc (and a backdrop click, where a dialog has one) is easy to hit by accident and would throw away
 * a half-filled form. useFormGuard marks the form dirty on the first edit inside the element that
 * spreads `formProps` (React change events bubble), and then asks before such an implicit close.
 * Explicit buttons (取消 / ×) still close right away.
 */
export function useFormGuard(active: boolean, onClose: () => void, escEnabled = active) {
  const confirm = useContext(ConfirmContext)
  const dirty = useRef(false)
  useEffect(() => {
    if (active) dirty.current = false
  }, [active])
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  const requestClose = useCallback(() => {
    if (!dirty.current) return closeRef.current()
    void confirm({
      title: '放弃未保存的内容？',
      description: '表单里填写的内容还没有保存，关闭后会丢失。',
      confirmLabel: '放弃并关闭',
      danger: true,
    }).then((ok) => {
      if (ok) closeRef.current()
    })
  }, [confirm])
  useEscape(escEnabled, requestClose)

  const markDirty = useCallback(() => {
    dirty.current = true
  }, [])
  return { requestClose, formProps: { onChange: markDirty } }
}
