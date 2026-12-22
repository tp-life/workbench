import { hostKey } from '../host'
/**
 * Shell-level multi-player & cross-tab media coordination bus:
 * 1. Mutual exclusion across foreground streams (`audio` podcast/main, `video`, `listen` narrator)
 *    both within the current window and across same-origin browser tabs (`BroadcastChannel`).
 * 2. Active foreground voice reporting so the `ambient` soundscape channel smoothly auto-ducks
 *    to 28% gain whenever podcast, video, or TTS book/article narration is speaking.
 */

export type MediaOwner = 'audio' | 'video' | 'listen'

interface ClaimDetail {
  owner: MediaOwner
  remoteTab?: boolean
}

// Names under the shell's key prefix (flagship: "dashbord:media-play" etc.), read at use time.
const MEDIA_PLAY_EVENT = () => hostKey(':media-play')
const VOICE_ACTIVITY_EVENT = () => hostKey(':media-voice-activity')
const CHANNEL_NAME = () => hostKey(':media-bus')

const TAB_MEDIA_ID =
  typeof crypto !== 'undefined' && 'randomUUID' in crypto
    ? crypto.randomUUID()
    : `tab-${Math.random().toString(36).slice(2)}`

const localActiveVoices = new Set<MediaOwner>()
const remoteActiveTabs = new Set<string>()

let channel: BroadcastChannel | null = null

function ensureChannel(): BroadcastChannel | null {
  if (typeof window === 'undefined' || typeof BroadcastChannel === 'undefined') return null
  if (channel) return channel
  try {
    const ch = new BroadcastChannel(CHANNEL_NAME())
    ch.onmessage = (ev: MessageEvent) => {
      const msg = ev.data
      if (!msg || typeof msg !== 'object' || msg.tabId === TAB_MEDIA_ID) return
      if (msg.type === 'claim' && msg.owner) {
        window.dispatchEvent(
          new CustomEvent<ClaimDetail>(MEDIA_PLAY_EVENT(), {
            detail: { owner: msg.owner as MediaOwner, remoteTab: true },
          }),
        )
      } else if (msg.type === 'voice' && typeof msg.tabId === 'string') {
        const before = isAnyVoiceActive()
        if (msg.active) remoteActiveTabs.add(msg.tabId)
        else remoteActiveTabs.delete(msg.tabId)
        const after = isAnyVoiceActive()
        if (before !== after) {
          window.dispatchEvent(new CustomEvent<boolean>(VOICE_ACTIVITY_EVENT(), { detail: after }))
        }
      }
    }
    window.addEventListener('pagehide', () => {
      try {
        ch.postMessage({ type: 'voice', tabId: TAB_MEDIA_ID, active: false })
      } catch {
        // ignore closed channel
      }
    })
    channel = ch
  } catch {
    channel = null
  }
  return channel
}

// Initialize cross-tab listener eagerly in browser contexts so background tabs yield immediately.
if (typeof window !== 'undefined') {
  ensureChannel()
}

export function claimMediaPlayback(owner: MediaOwner) {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new CustomEvent<ClaimDetail>(MEDIA_PLAY_EVENT(), { detail: { owner, remoteTab: false } }))
  try {
    ensureChannel()?.postMessage({ type: 'claim', tabId: TAB_MEDIA_ID, owner })
  } catch {
    // ignore BroadcastChannel errors
  }
}

export function onOtherMediaPlay(self: MediaOwner, onYield: () => void): () => void {
  if (typeof window === 'undefined') return () => {}
  ensureChannel()
  const handler = (ev: Event) => {
    const detail = (ev as CustomEvent<ClaimDetail>).detail
    if (!detail?.owner) return
    // Yield if another local media owner started OR any foreground stream started in another tab.
    if (detail.remoteTab || detail.owner !== self) {
      onYield()
    }
  }
  window.addEventListener(MEDIA_PLAY_EVENT(), handler)
  return () => window.removeEventListener(MEDIA_PLAY_EVENT(), handler)
}

/** Reports whether a foreground spoken/main stream is actively playing so ambient audio can auto-duck. */
export function reportVoiceActive(owner: MediaOwner, active: boolean) {
  if (typeof window === 'undefined') return
  const hadLocal = localActiveVoices.size > 0
  const before = isAnyVoiceActive()
  if (active) localActiveVoices.add(owner)
  else localActiveVoices.delete(owner)
  const hasLocal = localActiveVoices.size > 0
  const after = isAnyVoiceActive()

  if (hadLocal !== hasLocal) {
    try {
      ensureChannel()?.postMessage({ type: 'voice', tabId: TAB_MEDIA_ID, active: hasLocal })
    } catch {
      // ignore
    }
  }
  if (before !== after) {
    window.dispatchEvent(new CustomEvent<boolean>(VOICE_ACTIVITY_EVENT(), { detail: after }))
  }
}

export function isAnyVoiceActive(): boolean {
  return localActiveVoices.size > 0 || remoteActiveTabs.size > 0
}

export function onVoiceActivityChange(cb: (active: boolean) => void): () => void {
  if (typeof window === 'undefined') return () => {}
  ensureChannel()
  const handler = () => cb(isAnyVoiceActive())
  window.addEventListener(VOICE_ACTIVITY_EVENT(), handler)
  return () => window.removeEventListener(VOICE_ACTIVITY_EVENT(), handler)
}
