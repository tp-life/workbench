import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { ConfirmOptions, HostUIApi, ModalOptions, RouteTarget, ToastOptions } from '@workbench/sdk'
import { Dialog, UIConfirmProvider, type DiscardConfirm } from '@workbench/ui'
import type { MountFn } from '../plugins/store'
import type { PluginInfo } from '../plugins/types'
import { openLink, type UiLink } from './live'
import { ConfirmModal, setSceneWarningsSource, type ConfirmState, type SceneWarning } from './overlays/ConfirmModal'
import { HostDrawer, type HostDrawerState } from './overlays/HostDrawer'
import { ToastStack, type ToastItem } from './overlays/ToastStack'

/*
 * Root-level host UI (kernel v0.4 C3, the flagship's behaviour in the SDK's shape): corner toasts
 * (duration by length, links, buttons, hover pause, exit animation), the confirm dialog (impacts,
 * extra checkbox, scene warnings) and a right slide-over drawer that no overflow or ShadowRoot
 * clips.
 *
 * HostUIProvider owns and renders them; modules use ctx.ui / useHostUI(), the plugin runtime and
 * code outside React use hostConfirm / hostToast / hostOpenReactDrawer / hostOpenPluginDrawer.
 */

export { ConfirmModal, listSceneWarnings, type ConfirmOption, type ConfirmState, type SceneWarning } from './overlays/ConfirmModal'
export type { HostDrawerState } from './overlays/HostDrawer'

/** Toast options of the shell's notify(). */
export interface NotifyOptions {
  isError?: boolean
  /** Destination opened when the user clicks the toast. */
  link?: UiLink
  /** Short cue shown on clickable toasts (default: "前往查看"). */
  actionLabel?: string
  /** Custom click handler (takes precedence over `link` if provided). */
  onClick?: () => void
  /** Extra buttons below the message; using one closes the toast. */
  buttons?: { label: string; onClick: () => void }[]
  /** How long the toast stays, in ms (default: by text length). */
  duration?: number
  /** Second, muted line. */
  detail?: string
}

export interface HostConfirmOptions extends ConfirmOptions {
  extraCheck?: { label: string; hint?: string; riskHint?: string; defaultChecked?: boolean; danger?: boolean }
  /** Shows the distribution's active warnings for this scene (see configureHostUI). */
  scene?: string
}

export interface HostConfirmResult {
  confirmed: boolean
  extraChecked: boolean
}

/** Toast input of ctx.ui.toast: the SDK's options, plus the flagship's `duration` spelling. */
export type HostToastOptions = ToastOptions & { duration?: number }

export interface HostDrawerOptions {
  title: string
  subtitle?: string
  width?: number
  onClose?: () => void
  render: (props: { close: () => void }) => ReactNode
}

export interface HostUIConfig {
  /** Active warnings of a confirm scene (e.g. the flagship's 风险提示 module). */
  sceneWarnings?: (scene: string) => Promise<SceneWarning[]>
}

export function configureHostUI(c: HostUIConfig) {
  if ('sceneWarnings' in c) setSceneWarningsSource(c.sceneWarnings || null)
}

// ---------------------------------------------------------------- delegate (outside React)

interface HostModalState extends ModalOptions {
  id: number
}

interface Delegate {
  setConfirm: (state: ConfirmState | null) => void
  setDrawer: (updater: HostDrawerState | null | ((prev: HostDrawerState | null) => HostDrawerState | null)) => void
  setModals: (updater: (prev: HostModalState[]) => HostModalState[]) => void
  notify: (msg: string, opts?: boolean | NotifyOptions) => void
}

let active: Delegate | null = null
let drawerSeq = 1

function clampDrawerWidth(width?: number): number {
  if (typeof width !== 'number' || !Number.isFinite(width)) return 440
  return Math.min(720, Math.max(320, Math.round(width)))
}

export function hostConfirm(opts: HostConfirmOptions): Promise<HostConfirmResult> {
  const d = active
  if (!d) return Promise.resolve({ confirmed: false, extraChecked: false })
  return new Promise<HostConfirmResult>((resolve) => {
    let settled = false
    const finish = (res: HostConfirmResult) => {
      if (settled) return
      settled = true
      resolve(res)
    }
    const extra = opts.extraCheck
    d.setConfirm({
      title: opts.title,
      description: opts.description,
      impactItems: opts.impacts,
      impactTitle: opts.impactTitle,
      confirmLabel: opts.confirmLabel,
      danger: opts.tone !== 'primary',
      scene: opts.scene,
      options: extra
        ? [
            {
              id: 'extra',
              label: extra.label,
              hint: extra.hint || extra.riskHint,
              defaultChecked: extra.defaultChecked,
              danger: extra.danger ?? opts.tone !== 'primary',
            },
          ]
        : undefined,
      onConfirm: (checked) => finish({ confirmed: true, extraChecked: Boolean(checked.extra) }),
      onCancel: () => finish({ confirmed: false, extraChecked: false }),
    })
  })
}

function openDrawerState(id: string, state: Omit<HostDrawerState, 'id' | 'onClose'>, onClose?: () => void): () => void {
  const d = active
  if (!d) return () => {}
  let closed = false
  const close = () => {
    if (closed) return
    closed = true
    d.setDrawer((prev) => (prev && prev.id === id ? null : prev))
    onClose?.()
  }
  d.setDrawer({
    ...state,
    id,
    onClose: () => {
      if (closed) return
      closed = true
      onClose?.()
    },
  })
  return close
}

export function hostOpenReactDrawer(opts: HostDrawerOptions): () => void {
  return openDrawerState(`drawer-${drawerSeq++}`, { title: opts.title, subtitle: opts.subtitle, width: clampDrawerWidth(opts.width), render: opts.render }, opts.onClose)
}

let modalSeq = 1

/** ctx.ui.openModal: a centered modal rendered at the root; returns its close function. */
export function hostOpenModal(opts: ModalOptions): () => void {
  const d = active
  if (!d) return () => {}
  const id = modalSeq++
  let closed = false
  const close = () => {
    if (closed) return
    closed = true
    d.setModals((prev) => prev.filter((m) => m.id !== id))
    opts.onClose?.()
  }
  d.setModals((prev) => [...prev, { ...opts, id, onClose: close }])
  return close
}

export function hostOpenPluginDrawer(
  plugin: PluginInfo,
  opts: { title: string; subtitle?: string; width?: number; onClose?: () => void; mount: MountFn<{ close: () => void }> },
): () => void {
  return openDrawerState(
    `plugin-drawer-${plugin.id}-${drawerSeq++}`,
    { title: opts.title, subtitle: opts.subtitle || plugin.name, width: clampDrawerWidth(opts.width), pluginMount: { plugin, mount: opts.mount } },
    opts.onClose,
  )
}

export function hostToast(input: string | HostToastOptions) {
  if (!active) return
  if (typeof input === 'string') {
    active.notify(input)
    return
  }
  active.notify(input.message, {
    isError: input.tone === 'error',
    link: input.link,
    actionLabel: input.actionLabel,
    onClick: input.onAction,
    buttons: input.buttons,
    duration: input.duration ?? input.durationMs,
    detail: input.detail,
  })
}

/** The shell's host UI: the SDK's HostUIApi with the flagship's wider inputs (string toasts, scenes). */
export interface ShellHostUIApi extends HostUIApi {
  confirm(opts: HostConfirmOptions): Promise<HostConfirmResult>
  openDrawer(opts: HostDrawerOptions): () => void
  toast(opts: string | HostToastOptions): void
  openModal(opts: ModalOptions): () => void
}

/** ctx.ui of every module and plugin (stable). */
export const hostUI: ShellHostUIApi = {
  confirm: hostConfirm,
  openDrawer: hostOpenReactDrawer,
  toast: hostToast,
  openModal: hostOpenModal,
}

// ---------------------------------------------------------------- provider

interface HostUIContextValue {
  ui: ShellHostUIApi
  notify: (msg: string, opts?: boolean | NotifyOptions) => void
  /** Opens the confirm dialog with a raw state (onConfirm receives the checked options). */
  confirm: (state: ConfirmState) => void
}

const HostUICtx = createContext<HostUIContextValue | null>(null)

/**
 * The ctx.ui.openModal / openDrawer stack for HostModalOutlet. Kept apart from HostUICtx so opening a
 * modal does not re-render every useHostUI() consumer.
 */
interface HostOverlaysValue {
  modals: HostModalState[]
  drawer: HostDrawerState | null
  closeDrawer: () => void
  registerOutlet: () => () => void
}
const HostOverlaysCtx = createContext<HostOverlaysValue | null>(null)

export function useHostUI(): ShellHostUIApi {
  const v = useContext(HostUICtx)
  if (!v) throw new Error('useHostUI must be used inside HostUIProvider')
  return v.ui
}

/** notify() and raw confirm, or null outside a HostUIProvider. */
export function useOptionalHostNotify(): Pick<HostUIContextValue, 'notify' | 'confirm'> | null {
  return useContext(HostUICtx)
}

/** The shell's notify() and raw confirm (flagship ShellApi). */
export function useHostNotify(): Pick<HostUIContextValue, 'notify' | 'confirm'> {
  const v = useContext(HostUICtx)
  if (!v) throw new Error('useHostNotify must be used inside HostUIProvider')
  return v
}

const TOAST_MS = 4500
const TOAST_EXIT_MS = 160

/** How long a toast stays: errors longer, and long messages get time to be read (capped at 20s). */
function toastDuration(msg: string, isError: boolean): number {
  const base = isError ? 8000 : TOAST_MS
  return Math.min(20000, Math.max(base, msg.length * 60))
}

export function HostUIProvider({ children, onNavigate }: { children: ReactNode; onNavigate?: (target: RouteTarget) => void }) {
  // ---- toasts
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const toastSeqRef = useRef(1)
  // Auto-dismiss timers; hovering the toast stack pauses them so a long error can be read to the end.
  const toastTimers = useRef(new Map<number, { timer?: ReturnType<typeof setTimeout>; due: number; left: number }>())
  const toastsPaused = useRef(false)
  const dismissToast = useCallback((id: number) => {
    const t = toastTimers.current.get(id)
    if (t?.timer) clearTimeout(t.timer)
    toastTimers.current.delete(id)
    setToasts((prev) => prev.map((t) => (t.id === id ? { ...t, leaving: true } : t)))
    setTimeout(() => setToasts((prev) => prev.filter((t) => t.id !== id)), TOAST_EXIT_MS)
  }, [])
  const armToast = useCallback(
    (id: number, ms: number) => {
      const entry = { due: Date.now() + ms, left: ms, timer: undefined as ReturnType<typeof setTimeout> | undefined }
      if (!toastsPaused.current) entry.timer = setTimeout(() => dismissToast(id), ms)
      toastTimers.current.set(id, entry)
    },
    [dismissToast],
  )
  const pauseToasts = useCallback(() => {
    toastsPaused.current = true
    for (const t of toastTimers.current.values()) {
      if (t.timer) clearTimeout(t.timer)
      t.timer = undefined
      t.left = Math.max(0, t.due - Date.now())
    }
  }, [])
  const resumeToasts = useCallback(() => {
    toastsPaused.current = false
    for (const [id, t] of toastTimers.current) {
      const ms = Math.max(t.left, 1500) // leave a moment after the pointer moves away
      t.due = Date.now() + ms
      t.timer = setTimeout(() => dismissToast(id), ms)
    }
  }, [dismissToast])
  useEffect(() => {
    // The stack unmounts when its last toast is closed under the pointer, without a mouseleave.
    if (toasts.length === 0) toastsPaused.current = false
  }, [toasts.length])
  const notify = useCallback(
    (msg: string, opts: boolean | NotifyOptions = false) => {
      const o: NotifyOptions = typeof opts === 'boolean' ? { isError: opts } : opts || {}
      const isError = Boolean(o.isError)
      const id = toastSeqRef.current++
      const duration = o.duration ?? toastDuration(msg, isError)
      setToasts((prev) => [
        ...prev.filter((t) => !t.leaving).slice(-3),
        { id, msg, detail: o.detail, isError, duration, link: o.link, actionLabel: o.actionLabel, onClick: o.onClick, buttons: o.buttons },
      ])
      armToast(id, duration)
    },
    [armToast],
  )
  const navRef = useRef(onNavigate)
  navRef.current = onNavigate
  const openToastLink = useCallback((l: UiLink) => (navRef.current ? navRef.current(l) : openLink(l)), [])

  // ---- confirm & drawer
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  // @workbench/ui's form guard (Dialog / Drawer "discard edits?") asks through the shell's confirm dialog.
  const discardConfirm = useCallback<DiscardConfirm>(
    (o) => new Promise((resolve) => setConfirmState({ ...o, onConfirm: () => resolve(true), onCancel: () => resolve(false) })),
    [],
  )
  const [drawerState, setDrawerState] = useState<HostDrawerState | null>(null)
  const [modals, setModals] = useState<HostModalState[]>([])
  useEffect(() => {
    const d: Delegate = { setConfirm: setConfirmState, setDrawer: setDrawerState, setModals, notify }
    active = d
    return () => {
      if (active === d) active = null
    }
  }, [notify])

  const value = useMemo<HostUIContextValue>(() => ({ ui: hostUI, notify, confirm: setConfirmState }), [notify])
  // A HostModalOutlet inside the shell's providers (live events, features…) renders module modals and
  // drawers there; without one they render here.
  const [outlets, setOutlets] = useState(0)
  const registerOutlet = useCallback(() => {
    setOutlets((n) => n + 1)
    return () => setOutlets((n) => n - 1)
  }, [])
  const closeDrawer = useCallback(() => setDrawerState(null), [])
  const overlays = useMemo<HostOverlaysValue>(() => ({ modals, drawer: drawerState, closeDrawer, registerOutlet }), [modals, drawerState, closeDrawer, registerOutlet])
  return (
    <HostUICtx.Provider value={value}>
      <HostOverlaysCtx.Provider value={overlays}>
        <UIConfirmProvider confirm={discardConfirm}>
          {children}
          <ToastStack toasts={toasts} onDismiss={dismissToast} onOpenLink={openToastLink} onPause={pauseToasts} onResume={resumeToasts} />
          {outlets === 0 && <HostOverlayStack {...overlays} />}
          <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />
        </UIConfirmProvider>
      </HostOverlaysCtx.Provider>
    </HostUICtx.Provider>
  )
}

function HostOverlayStack({ modals, drawer, closeDrawer }: HostOverlaysValue) {
  return (
    <>
      <HostDrawer state={drawer} onClose={closeDrawer} />
      {modals.map((m) => (
        <HostModal key={m.id} state={m} />
      ))}
    </>
  )
}

/**
 * Where ctx.ui.openModal / openDrawer content renders: put it inside the providers module UI relies on
 * (WorkbenchShell does), so a contributed dialog can use live events, feature switches and the like.
 */
export function HostModalOutlet() {
  const v = useContext(HostOverlaysCtx)
  const register = v?.registerOutlet
  useEffect(() => register?.(), [register])
  return v ? <HostOverlayStack {...v} /> : null
}

/** One ctx.ui.openModal modal (its onClose removes it from the stack). */
function HostModal({ state }: { state: HostModalState }) {
  const close = state.onClose || (() => {})
  if (state.chromeless) return <>{state.render({ close })}</>
  return (
    <Dialog title={state.title} description={state.description} maxWidth={state.width ?? 560} onClose={close}>
      {state.render({ close })}
    </Dialog>
  )
}
