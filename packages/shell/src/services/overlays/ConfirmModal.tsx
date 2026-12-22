import { useEffect, useRef, useState } from 'react'
import { AlertOctagon, AlertTriangle, Info, Loader2, X } from 'lucide-react'
import { useEscape, useFocusTrap, useLatest, usePresence } from '@workbench/ui'

/*
 * The shell's confirm dialog (moved from the flagship, kernel v0.4 C3). A distribution can show
 * its own active warnings for the action's scene above the choices (configureHostUI sceneWarnings);
 * a critical one must be acknowledged before the action runs.
 */

/** An active warning shown in the confirm dialog of a scene (e.g. deploy, git_push). */
export interface SceneWarning {
  id: string
  level: 'critical' | 'warning' | 'notice'
  text: string
}

const LEVEL_META: Record<SceneWarning['level'], { label: string; badge: string }> = {
  critical: { label: '严重', badge: 'bg-tone-error-soft text-tone-error' },
  warning: { label: '警示', badge: 'bg-tone-warn-soft text-tone-warn' },
  notice: { label: '提醒', badge: 'bg-surface-strong text-muted' },
}

let loadSceneWarnings: ((scene: string) => Promise<SceneWarning[]>) | null = null

export function setSceneWarningsSource(fn: ((scene: string) => Promise<SceneWarning[]>) | null) {
  loadSceneWarnings = fn
}

/** Active warnings of a scene from the distribution's source (none without one). */
export function listSceneWarnings(scene: string): Promise<SceneWarning[]> {
  return loadSceneWarnings ? loadSceneWarnings(scene) : Promise.resolve([])
}

export interface ConfirmOption {
  id: string
  label: string
  hint?: string
  defaultChecked?: boolean
  danger?: boolean
}

export interface ConfirmState {
  title: string
  description: string
  impactItems?: string[]
  /** Heading of impactItems (default 受影响关联项). */
  impactTitle?: string
  options?: ConfirmOption[]
  confirmLabel?: string
  danger?: boolean
  /** Optional self-warning scene ID (deploy | git_push | host_danger | ...). */
  scene?: string
  onConfirm: (checked: Record<string, boolean>) => Promise<void> | void
  /** Optional cancel/dismiss callback so Promise-based ctx.ui.confirm always settles cleanly. */
  onCancel?: () => void
}

interface Props {
  state: ConfirmState | null
  onClose: () => void
}

export function ConfirmModal({ state: live, onClose }: Props) {
  const [checked, setChecked] = useState<Record<string, boolean>>({})
  const [sceneWarnings, setSceneWarnings] = useState<SceneWarning[]>([])
  const [ackedCritical, setAckedCritical] = useState(false)
  const [busy, setBusy] = useState(false)
  // Keep showing the last state while the dialog animates out.
  const state = useLatest(live)
  const { mounted, state: phase } = usePresence(Boolean(live), 140)
  const confirmRef = useRef<HTMLButtonElement | null>(null)
  const cancelRef = useRef<HTMLButtonElement | null>(null)

  useEffect(() => {
    if (!live) return
    const init: Record<string, boolean> = {}
    for (const opt of live.options || []) {
      init[opt.id] = Boolean(opt.defaultChecked)
    }
    setChecked(init)
    setBusy(false)
    setSceneWarnings([])
    setAckedCritical(false)
    if (live.scene && loadSceneWarnings) {
      let alive = true
      loadSceneWarnings(live.scene)
        .then((list) => {
          if (alive) setSceneWarnings(list)
        })
        .catch(() => {})
      return () => {
        alive = false
      }
    }
    return undefined
  }, [live])

  useEffect(() => {
    if (!live) return
    // Focus the safe choice: Cancel for destructive actions, Confirm otherwise. Restore focus on close.
    const prev = document.activeElement as HTMLElement | null
    const t = setTimeout(() => (live.danger !== false ? cancelRef.current : confirmRef.current)?.focus(), 30)
    return () => {
      clearTimeout(t)
      prev?.focus?.()
    }
  }, [live])

  const dismissCancel = () => {
    if (busy) return
    live?.onCancel?.()
    onClose()
  }

  useEscape(Boolean(live) && !busy, dismissCancel)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, Boolean(live))

  if (!mounted || !state) return null

  const danger = state.danger !== false
  const hasCriticalSceneWarning = sceneWarnings.some((w) => w.level === 'critical')
  const confirmBlocked = busy || (hasCriticalSceneWarning && !ackedCritical)
  const runConfirm = async () => {
    setBusy(true)
    try {
      await state.onConfirm(checked)
      onClose()
    } finally {
      setBusy(false)
    }
  }

  return (
    <div ref={layerRef} data-state={phase} className="ui-overlay fixed inset-0 z-[70] flex items-center justify-center p-2.5 sm:p-4" onMouseDown={(e) => e.target === e.currentTarget && dismissCancel()}>
      <div role="alertdialog" aria-modal="true" aria-labelledby="confirm-title" className="flex max-h-[92dvh] w-full max-w-[440px] flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl">
        <div className="flex shrink-0 items-start gap-3 px-4 pb-1 pt-4 sm:px-5 sm:pt-5">
          <span className={`mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full ${danger ? 'bg-tone-error-soft text-tone-error' : 'bg-primary-soft text-primary'}`}>
            {danger ? <AlertTriangle className="h-4 w-4" /> : <Info className="h-4 w-4" />}
          </span>
          <div className="min-w-0 flex-1">
            <h2 id="confirm-title" className="text-[15px] leading-6">
              {state.title}
            </h2>
            <p className="mt-1 text-[13px] leading-relaxed text-body">{state.description}</p>
          </div>
          <button type="button" disabled={busy} onClick={dismissCancel} aria-label="关闭" className="ui-icon-btn -mr-1.5 -mt-1 h-7 w-7">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 pb-4 pt-3 text-[13px] sm:px-5 sm:pb-5 sm:pl-16">
          {sceneWarnings.length > 0 && (
            <div className="space-y-1.5">
              {sceneWarnings.map((w) => {
                const lm = LEVEL_META[w.level] || LEVEL_META.notice
                const bar = w.level === 'critical' ? 'before:bg-tone-error-bright' : w.level === 'warning' ? 'before:bg-tone-warn-bright' : 'before:bg-hairline-strong'
                return (
                  <div
                    key={w.id}
                    className={`relative flex items-start gap-2 overflow-hidden rounded-lg border border-hairline bg-surface py-2 pl-4 pr-3 text-[12px] before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${bar}`}
                  >
                    <AlertOctagon className={`mt-0.5 h-3.5 w-3.5 shrink-0 ${w.level === 'critical' ? 'text-tone-error' : 'text-tone-warn'}`} />
                    <div className="min-w-0 flex-1">
                      <span className={`mr-1.5 rounded px-1.5 py-px text-[11px] font-medium ${lm.badge}`}>{lm.label}</span>
                      <span className="font-medium text-ink">{w.text}</span>
                    </div>
                  </div>
                )
              })}
              {hasCriticalSceneWarning && (
                <label className="flex cursor-pointer items-center gap-2 rounded-lg border border-tone-error-line bg-tone-error-soft/50 px-3 py-2 text-[12px] font-medium text-tone-error">
                  <input
                    type="checkbox"
                    checked={ackedCritical}
                    onChange={(e) => setAckedCritical(e.target.checked)}
                    className="h-3.5 w-3.5 accent-[var(--color-tone-error)]"
                  />
                  <span>我已注意上述严重警示，确认继续</span>
                </label>
              )}
            </div>
          )}

          {state.impactItems && state.impactItems.length > 0 && (
            <div className="rounded-md border border-hairline bg-surface px-3 py-2.5">
              <div className="ui-eyebrow mb-1.5">{state.impactTitle || '受影响关联项'}</div>
              <ul className="space-y-1 font-mono text-[12px] text-body">
                {state.impactItems.map((it, idx) => (
                  <li key={idx} className="flex items-center gap-2 truncate">
                    <span className="h-1 w-1 shrink-0 rounded-full bg-muted-soft" />
                    <span className="truncate">{it}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {state.options && state.options.length > 0 && (
            <div className="space-y-1">
              {state.options.map((opt) => (
                <label key={opt.id} className="-mx-2 flex cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 hover:bg-surface">
                  <input
                    type="checkbox"
                    disabled={busy}
                    checked={Boolean(checked[opt.id])}
                    onChange={(e) => setChecked((prev) => ({ ...prev, [opt.id]: e.target.checked }))}
                    className={`mt-[3px] h-3.5 w-3.5 ${opt.danger ? 'accent-[var(--color-tone-error)]' : ''}`}
                  />
                  <div>
                    <div className={`font-medium ${opt.danger ? 'text-tone-error' : 'text-ink'}`}>{opt.label}</div>
                    {opt.hint && <div className="mt-0.5 text-[12px] text-muted">{opt.hint}</div>}
                  </div>
                </label>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 border-t border-hairline bg-surface px-5 py-3">
          <button ref={cancelRef} type="button" disabled={busy} onClick={dismissCancel} className="ui-btn">
            取消
          </button>
          <button ref={confirmRef} type="button" disabled={confirmBlocked} onClick={runConfirm} className={`ui-btn ${danger ? 'ui-btn-danger' : 'ui-btn-primary'}`}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {state.confirmLabel || '确认执行'}
          </button>
        </div>
      </div>
    </div>
  )
}
