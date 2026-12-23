import { lazy, Suspense, useEffect, useState, type ComponentType } from 'react'
import { useAudioPlayer } from './audio'
import { useVideoPlayer } from './video'

/*
 * The shell's media docks: the audio corner dock (main track + ambient soundscape) and the floating
 * video player. Their code loads on the first track, so a workbench that never plays media does not
 * pay for it. What a track's article supports beyond playback (稍后看, 收藏) is the distribution's
 * business and comes in through configureMediaDocks; without it those buttons are not shown.
 */

export interface DockLaterApi {
  isLater(articleId: string): boolean
  toggleLater(articleId: string, reason?: string): void | Promise<void>
}

export interface MediaDocksConfig {
  /** Hook for the 「稍后看」 toggle on article tracks. */
  useLater?: () => DockLaterApi
  /** Button that saves a track's article (rendered next to the later toggle). */
  CollectButton?: ComponentType<{ articleId: string; className?: string }>
}

const docks: MediaDocksConfig = {}

export function configureMediaDocks(c: MediaDocksConfig) {
  Object.assign(docks, c)
}

const noLater: DockLaterApi & { enabled: boolean } = { isLater: () => false, toggleLater: () => {}, enabled: false }
const noLaterHook = () => noLater

/** The configured later hook (stable for the page's life: configure before mounting). */
export function useDockLater(): DockLaterApi & { enabled: boolean } {
  const api = (docks.useLater || noLaterHook)()
  return docks.useLater ? { isLater: api.isLater, toggleLater: api.toggleLater, enabled: true } : noLater
}

export function DockCollectButton(props: { articleId: string; className?: string }) {
  const C = docks.CollectButton
  return C ? <C {...props} /> : null
}

const AudioDockImpl = /*#__PURE__*/ lazy(() => import('./AudioDock'))
const VideoDockImpl = /*#__PURE__*/ lazy(() => import('./VideoDock'))

/** Becomes true once `on` was true and stays so (the dock then handles its own enter/exit). */
function useLatch(on: boolean): boolean {
  const [latched, setLatched] = useState(on)
  useEffect(() => {
    if (on) setLatched(true)
  }, [on])
  return latched || on
}

/** The audio corner dock (place it in the shell's cornerDock). */
export function AudioFloatingDock() {
  const { track, ambientTrack } = useAudioPlayer()
  if (!useLatch(Boolean(track || ambientTrack))) return null
  return (
    <Suspense fallback={null}>
      <AudioDockImpl />
    </Suspense>
  )
}

/** The persistent video player: inline over the reader's slot, mini, expanded or collapsed (shell `floating`). */
export function VideoFloatingDock() {
  const { track } = useVideoPlayer()
  if (!useLatch(Boolean(track))) return null
  return (
    <Suspense fallback={null}>
      <VideoDockImpl />
    </Suspense>
  )
}
