import { Children, cloneElement, isValidElement, useEffect, useLayoutEffect, useRef, type HTMLAttributes, type ReactElement, type ReactNode, type RefObject } from 'react'
import { createPortal } from 'react-dom'

/*
 * Shared modal plumbing (accessibility and focus):
 *
 *  - useFocusTrap: on open, remembers what had focus and moves focus into the layer; Tab / Shift+Tab
 *    cycle inside the topmost layer only; on close, focus returns to where it was. Layers stack in
 *    activation order (like useEscape), so a confirm dialog over a drawer traps on its own.
 *  - ModalShell: the overlay used by the hand-written modals — portal to <body>, and dialog
 *    semantics (role, aria-modal, a label) on its single panel child, plus the focus trap. It does
 *    not handle Esc or backdrop clicks: callers keep their useEscape / useFormGuard as before.
 */

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
  '[contenteditable="true"]',
].join(',')

const TEXT_ENTRY = 'input:not([disabled]):not([type="hidden"]):not([type="checkbox"]):not([type="radio"]):not([type="button"]):not([type="submit"]):not([readonly]),textarea:not([disabled]):not([readonly]),select:not([disabled])'

function visible(el: HTMLElement): boolean {
  return !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length)
}

function focusables(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => visible(el) && !el.closest('[inert]'))
}

const traps: RefObject<HTMLElement | null>[] = []

function onTrapKey(e: KeyboardEvent) {
  if (e.key !== 'Tab' || e.defaultPrevented || e.isComposing) return
  const target = e.target as HTMLElement | null
  // Terminals and editors use Tab themselves.
  if (target?.closest('.xterm, .cm-editor, .ProseMirror, [data-tab-passthrough]')) return
  const root = traps[traps.length - 1]?.current
  if (!root) return
  const items = focusables(root)
  if (items.length === 0) {
    e.preventDefault()
    root.focus()
    return
  }
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement as HTMLElement | null
  if (!active || !root.contains(active)) {
    e.preventDefault()
    ;(e.shiftKey ? last : first).focus()
  } else if (e.shiftKey && active === first) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && active === last) {
    e.preventDefault()
    first.focus()
  }
}

/**
 * Traps focus inside `ref` while `active`. Initial focus: an element marked `data-autofocus` (or one
 * that focused itself via autoFocus) if present; else, with `initial: 'field'` (dialogs, default),
 * the first text field; else the container itself (`'container'`, used by drawers and viewers).
 */
export function useFocusTrap(ref: RefObject<HTMLElement | null>, active: boolean, initial: 'field' | 'container' = 'field') {
  useEffect(() => {
    if (!active) return
    const previous = document.activeElement as HTMLElement | null
    if (traps.length === 0) document.addEventListener('keydown', onTrapKey)
    traps.push(ref)

    // After children mounted (and their own autoFocus ran).
    const raf = window.requestAnimationFrame(() => {
      const root = ref.current
      if (!root || root.contains(document.activeElement)) return
      const preferred =
        root.querySelector<HTMLElement>('[data-autofocus]') ||
        (initial === 'field' ? Array.from(root.querySelectorAll<HTMLElement>(TEXT_ENTRY)).find(visible) : null) ||
        null
      if (preferred) preferred.focus({ preventScroll: true })
      else {
        // The dialog panel itself (the trap root is often its overlay).
        const target = root.matches('[role=dialog],[role=alertdialog]') ? root : root.querySelector<HTMLElement>('[role=dialog],[role=alertdialog]') || root
        if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1')
        target.focus({ preventScroll: true })
      }
    })

    return () => {
      window.cancelAnimationFrame(raf)
      const i = traps.indexOf(ref)
      if (i >= 0) traps.splice(i, 1)
      if (traps.length === 0) document.removeEventListener('keydown', onTrapKey)
      // Give focus back, unless it already moved somewhere meaningful (e.g. into another layer).
      const now = document.activeElement
      const lost = !now || now === document.body || !now.isConnected || ref.current?.contains(now)
      if (lost && previous && previous.isConnected && previous !== document.body) {
        previous.focus({ preventScroll: true })
      }
    }
  }, [active, ref, initial])
}

/** Fills in a missing accessible name from the panel's first heading-like element. */
function useAutoLabel(panel: RefObject<HTMLElement | null>, label?: string) {
  useLayoutEffect(() => {
    const el = panel.current
    if (!el || label || el.hasAttribute('aria-label') || el.hasAttribute('aria-labelledby')) return
    const head = el.querySelector<HTMLElement>('[data-modal-title], h1, h2, h3, .font-semibold')
    const text = head?.textContent?.trim()
    if (text) el.setAttribute('aria-label', text.slice(0, 80))
  })
}

const OVERLAY = {
  center: 'ui-overlay fixed inset-0 flex items-center justify-center p-2.5 sm:p-4',
  drawer: 'ui-overlay ui-overlay-drawer fixed inset-0 flex justify-end',
  /** Bottom sheet (phone layouts). */
  sheet: 'ui-overlay fixed inset-0 flex items-end justify-center',
} as const

export interface ModalShellProps {
  /**
   * The first child is the panel element (div / form …); it receives role, aria-modal and the label.
   * Further children (e.g. a nested picker modal) render after it inside the overlay.
   */
  children: ReactNode
  /** Accessible name; defaults to the panel's first heading / bold title text. */
  label?: string
  variant?: keyof typeof OVERLAY
  /** Stacking class, e.g. z-50 (default) or z-[60] for a modal over a modal. */
  z?: string
  role?: 'dialog' | 'alertdialog'
  /** Extra props for the overlay element (form-guard change listener, backdrop mousedown …). */
  overlayProps?: HTMLAttributes<HTMLDivElement> & Record<`data-${string}`, unknown>
}

export function ModalShell({ children, label, variant = 'center', z = 'z-50', role = 'dialog', overlayProps }: ModalShellProps) {
  const overlayRef = useRef<HTMLDivElement | null>(null)
  const panelRef = useRef<HTMLElement | null>(null)
  useFocusTrap(overlayRef, true, variant === 'drawer' ? 'container' : 'field')
  useAutoLabel(panelRef, label)

  const [first, ...rest] = Children.toArray(children)
  if (!isValidElement(first)) return null
  const childRef = (first as any).props?.ref ?? (first as any).ref
  const panel = cloneElement(first as ReactElement<any>, {
    role,
    'aria-modal': 'true',
    ...(label ? { 'aria-label': label } : {}),
    ref: (el: HTMLElement | null) => {
      panelRef.current = el
      if (typeof childRef === 'function') childRef(el)
      else if (childRef && typeof childRef === 'object') childRef.current = el
    },
  } as any)
  const { className: extraClass, ...overlayRest } = overlayProps || {}
  return createPortal(
    <div ref={overlayRef} className={`${OVERLAY[variant]} ${z}${extraClass ? ` ${extraClass}` : ''}`} {...overlayRest}>
      {panel}
      {rest}
    </div>,
    document.body,
  )
}
