import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { CloudRain, FastForward, Headphones, Pause, Play, Rewind, Waves, X } from 'lucide-react'
import { useRegisterCommands, type ShellCommand as CommandItem } from '../commands'
import { hostKey } from '../host'
import { openLink, type UiLink } from '../live'
import { claimMediaPlayback, isAnyVoiceActive, onOtherMediaPlay, onVoiceActivityChange, reportVoiceActive } from './mediaBus'

export type SynthPreset = 'rain' | 'brown' | 'white' | 'waves' | 'focus-tone'
export type SfxPreset = 'chime' | 'done'

export interface AudioTrack {
  articleId: string
  audioUrl: string
  title: string
  feedTitle: string
  feedId?: string
  author?: string
  image?: string
  articleUrl?: string
  /** Generic navigation target (eliminates reverse dependency on RSS module internals). */
  sourceLink?: UiLink
  sourceHref?: string
  onOpenSource?: () => void
  /** True when started through the generic MediaService API rather than an RSS podcast article. */
  generic?: boolean
  synthPreset?: SynthPreset
  rememberPosition?: boolean
}

export interface MediaTrack {
  id: string
  src?: string
  /** Built-in zero-asset WebAudio procedural generator for offline white noise or focus tones. */
  synthPreset?: SynthPreset
  title: string
  subtitle?: string
  author?: string
  image?: string
  articleUrl?: string
  sourceLink?: UiLink
  sourceHref?: string
  onOpenSource?: () => void
  rememberPosition?: boolean
}

export type AudioStatus = 'idle' | 'loading' | 'playing' | 'paused' | 'error'

export interface AudioProgress {
  currentTime: number
  duration: number
  buffered: number
}

export interface SavedAudioPosition {
  time: number
  duration: number
  updatedAt: number
}

export const PLAYBACK_RATES = [0.75, 1, 1.25, 1.5, 1.75, 2] as const
export const AUTO_DUCK_RATIO = 0.28

// Local storage keys under the shell's prefix (flagship: "dashbord_audio_positions" etc.).
const POSITIONS_KEY = () => hostKey('_audio_positions')
const LAST_TRACK_KEY = () => hostKey('_audio_last')
const PREFS_KEY = () => hostKey('_audio_prefs')
const MAX_POSITIONS = 100
const COMPLETED_TAIL_SEC = 10

interface AudioPrefs {
  rate: number
  volume: number
  muted: boolean
  collapsed: boolean
  ambientVolume: number
  autoDuck: boolean
}

const DEFAULT_PREFS: AudioPrefs = {
  rate: 1,
  volume: 1,
  muted: false,
  collapsed: false,
  ambientVolume: 0.65,
  autoDuck: true,
}

function readJSON<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return fallback
    return JSON.parse(raw) as T
  } catch {
    return fallback
  }
}

function writeJSON(key: string, val: unknown) {
  try {
    if (val === null || val === undefined) localStorage.removeItem(key)
    else localStorage.setItem(key, JSON.stringify(val))
  } catch {
    // ignore quota / privacy errors
  }
}

function readPositions(): Record<string, SavedAudioPosition> {
  const map = readJSON<Record<string, SavedAudioPosition>>(POSITIONS_KEY(), {})
  return map && typeof map === 'object' ? map : {}
}

function savePosition(articleId: string, time: number, duration: number) {
  if (!articleId || !Number.isFinite(time) || time < 0) return
  const map = readPositions()
  if (duration > 0 && time >= Math.max(0, duration - COMPLETED_TAIL_SEC)) {
    delete map[articleId]
  } else if (time < 2) {
    delete map[articleId]
  } else {
    map[articleId] = { time, duration: Number.isFinite(duration) ? duration : 0, updatedAt: Date.now() }
    const entries = Object.entries(map)
    if (entries.length > MAX_POSITIONS) {
      entries.sort((a, b) => b[1].updatedAt - a[1].updatedAt)
      writeJSON(POSITIONS_KEY(), Object.fromEntries(entries.slice(0, MAX_POSITIONS)))
      return
    }
  }
  writeJSON(POSITIONS_KEY(), map)
}

export function getSavedAudioPosition(articleId: string): SavedAudioPosition | null {
  const p = readPositions()[articleId]
  return p && Number.isFinite(p.time) && p.time > 0 ? p : null
}

function readPrefs(): AudioPrefs {
  const raw = readJSON<Partial<AudioPrefs>>(PREFS_KEY(), {})
  const rate = typeof raw.rate === 'number' && raw.rate >= 0.5 && raw.rate <= 3 ? raw.rate : DEFAULT_PREFS.rate
  const volume = typeof raw.volume === 'number' && raw.volume >= 0 && raw.volume <= 1 ? raw.volume : DEFAULT_PREFS.volume
  const ambientVolume =
    typeof raw.ambientVolume === 'number' && raw.ambientVolume >= 0 && raw.ambientVolume <= 1
      ? raw.ambientVolume
      : DEFAULT_PREFS.ambientVolume
  return {
    rate,
    volume,
    muted: Boolean(raw.muted),
    collapsed: Boolean(raw.collapsed),
    ambientVolume,
    autoDuck: raw.autoDuck !== false,
  }
}

function readLastTrack(): AudioTrack | null {
  const t = readJSON<AudioTrack | null>(LAST_TRACK_KEY(), null)
  if (!t || !t.articleId || (!t.audioUrl && !t.synthPreset)) return null
  return t
}

export function formatAudioTime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '00:00'
  const total = Math.floor(sec)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

let articleHref: ((articleId: string) => string) | null = null

/** Address of an article track's source (tracks with an articleId and no other source link). */
export function configureMedia(c: { articleHref?: (articleId: string) => string }) {
  if (c.articleHref) articleHref = c.articleHref
}

/** Navigates back to the origin of an audio track without importing any domain module API. */
export function openAudioTrackSource(track: AudioTrack | null | undefined) {
  if (!track) return
  if (track.onOpenSource) {
    track.onOpenSource()
    return
  }
  if (track.sourceLink) {
    openLink(track.sourceLink)
    return
  }
  if (track.sourceHref) {
    window.location.hash = track.sourceHref
    return
  }
  if (!track.generic && track.articleId && articleHref) {
    window.location.hash = articleHref(track.articleId)
  }
}

/** Opens an article (a video's or podcast episode's page) at the configured articleHref. */
export function openArticleSource(articleId: string) {
  if (articleHref && articleId) window.location.hash = articleHref(articleId)
}

export function canOpenAudioTrackSource(track: AudioTrack | null | undefined): boolean {
  if (!track) return false
  return Boolean(track.onOpenSource || track.sourceLink || track.sourceHref || (!track.generic && track.articleId && articleHref))
}

// ---------------- WebAudio Procedural Soundscape & Chime Synthesis ----------------

interface SynthHandle {
  gainNode: GainNode
  stop: () => void
}

function createProceduralSynth(audioCtx: AudioContext, preset: SynthPreset, initialGain: number): SynthHandle {
  const gainNode = audioCtx.createGain()
  gainNode.gain.setValueAtTime(Math.max(0.0001, initialGain), audioCtx.currentTime)
  gainNode.connect(audioCtx.destination)

  if (preset === 'focus-tone') {
    const osc1 = audioCtx.createOscillator()
    const osc2 = audioCtx.createOscillator()
    osc1.type = 'sine'
    osc2.type = 'sine'
    osc1.frequency.value = 220
    osc2.frequency.value = 224 // gentle 4 Hz theta/alpha binaural pulse
    const sub = audioCtx.createGain()
    sub.gain.value = 0.16
    osc1.connect(sub)
    osc2.connect(sub)
    sub.connect(gainNode)
    osc1.start()
    osc2.start()
    return {
      gainNode,
      stop: () => {
        try {
          osc1.stop()
          osc2.stop()
          gainNode.disconnect()
        } catch {
          // ignore already stopped
        }
      },
    }
  }

  const bufferSize = audioCtx.sampleRate * 2
  const buffer = audioCtx.createBuffer(1, bufferSize, audioCtx.sampleRate)
  const data = buffer.getChannelData(0)
  if (preset === 'white') {
    for (let i = 0; i < bufferSize; i++) {
      data[i] = (Math.random() * 2 - 1) * 0.14
    }
  } else if (preset === 'brown') {
    let last = 0
    for (let i = 0; i < bufferSize; i++) {
      const white = Math.random() * 2 - 1
      last = (last + 0.02 * white) / 1.02
      data[i] = last * 0.45
    }
  } else {
    // Pink-filtered noise base for rain & ocean waves
    let b0 = 0
    let b1 = 0
    let b2 = 0
    for (let i = 0; i < bufferSize; i++) {
      const white = Math.random() * 2 - 1
      b0 = 0.99765 * b0 + white * 0.099046
      b1 = 0.963 * b1 + white * 0.2965164
      b2 = 0.57 * b2 + white * 1.0526913
      data[i] = (b0 + b1 + b2 + white * 0.1848) * 0.055
    }
  }

  const noise = audioCtx.createBufferSource()
  noise.buffer = buffer
  noise.loop = true

  const filter = audioCtx.createBiquadFilter()
  filter.type = 'lowpass'
  filter.frequency.value = preset === 'waves' ? 420 : preset === 'brown' ? 520 : preset === 'white' ? 3200 : 1200

  let lfo: OscillatorNode | null = null
  if (preset === 'waves') {
    lfo = audioCtx.createOscillator()
    const lfoGain = audioCtx.createGain()
    lfo.frequency.value = 0.13
    lfoGain.gain.value = 260
    lfo.connect(lfoGain)
    lfoGain.connect(filter.frequency)
    lfo.start()
  }

  noise.connect(filter)
  filter.connect(gainNode)
  noise.start()

  return {
    gainNode,
    stop: () => {
      try {
        noise.stop()
        lfo?.stop()
        gainNode.disconnect()
      } catch {
        // ignore
      }
    },
  }
}

function playProceduralChime(audioCtx: AudioContext, preset: SfxPreset, masterVolume: number) {
  const notes = preset === 'done' ? [523.25, 659.25, 783.99] : [587.33, 880]
  notes.forEach((freq, idx) => {
    const osc = audioCtx.createOscillator()
    const g = audioCtx.createGain()
    const start = audioCtx.currentTime + idx * 0.11
    osc.type = 'sine'
    osc.frequency.setValueAtTime(freq, start)
    g.gain.setValueAtTime(0.0008, start)
    g.gain.exponentialRampToValueAtTime(Math.max(0.015, masterVolume * 0.28), start + 0.02)
    g.gain.exponentialRampToValueAtTime(0.0001, start + 0.55)
    osc.connect(g)
    g.connect(audioCtx.destination)
    osc.start(start)
    osc.stop(start + 0.6)
  })
}

/** Tiny external store isolating high-frequency playback time ticks from low-frequency React context. */
class ProgressStore {
  private snap: AudioProgress = { currentTime: 0, duration: 0, buffered: 0 }
  private listeners = new Set<() => void>()

  subscribe = (fn: () => void) => {
    this.listeners.add(fn)
    return () => {
      this.listeners.delete(fn)
    }
  }

  getSnapshot = () => this.snap

  set(next: Partial<AudioProgress>) {
    const currentTime = next.currentTime ?? this.snap.currentTime
    const duration = next.duration ?? this.snap.duration
    const buffered = next.buffered ?? this.snap.buffered
    if (
      Math.abs(currentTime - this.snap.currentTime) < 0.05 &&
      Math.abs(duration - this.snap.duration) < 0.05 &&
      Math.abs(buffered - this.snap.buffered) < 0.5
    ) {
      return
    }
    this.snap = { currentTime, duration, buffered }
    this.listeners.forEach((fn) => fn())
  }

  reset(time = 0, duration = 0) {
    this.snap = { currentTime: time, duration, buffered: 0 }
    this.listeners.forEach((fn) => fn())
  }
}

export interface AudioPlayerApi {
  track: AudioTrack | null
  status: AudioStatus
  error: string
  playbackRate: number
  volume: number
  muted: boolean
  collapsed: boolean
  /** True when the active track's inline player card is currently visible on screen. */
  inlineVisible: boolean
  /** startAt (seconds) starts a new track at that point instead of the saved position. */
  playTrack: (track: AudioTrack, opts?: { fromStart?: boolean; startAt?: number }) => void
  /** Generic main-channel entry point for modules and plugins (supports URL streams and synthPreset). */
  playMain: (track: MediaTrack, opts?: { fromStart?: boolean; startAt?: number }) => void
  toggle: () => void
  pause: () => void
  seek: (seconds: number) => void
  skip: (deltaSeconds: number) => void
  setRate: (rate: number) => void
  cycleRate: () => void
  setVolume: (volume: number) => void
  toggleMute: () => void
  setCollapsed: (collapsed: boolean) => void
  retry: () => void
  close: () => void
  reportInlineVisible: (articleId: string, visible: boolean) => void
  // ---- Channel 2: Ambient white-noise / soundscape loop with Auto-Ducking ----
  ambientTrack: MediaTrack | null
  ambientPlaying: boolean
  ambientVolume: number
  autoDuck: boolean
  /** True while ambient soundscape is smoothly ducked to 28% because a foreground voice stream is playing. */
  ducked: boolean
  playAmbient: (track: MediaTrack) => void
  toggleAmbient: () => void
  stopAmbient: () => void
  setAmbientVolume: (volume: number) => void
  setAutoDuck: (enabled: boolean) => void
  // ---- Channel 3: Transient SFX chimes (never interrupts main or ambient) ----
  playSfx: (input?: SfxPreset | { src?: string; preset?: SfxPreset }) => void
  /** Internal progress store for useAudioProgress(). */
  _progress: ProgressStore
}

// ---------------- Module-level bridge for non-React callers (Plugin Runtime ctx.media) ----------------

export interface ShellMediaSnapshot {
  mainTrack: MediaTrack | null
  mainStatus: AudioStatus
  ambientTrack: MediaTrack | null
  ambientPlaying: boolean
  ambientVolume: number
  autoDuck: boolean
  ducked: boolean
  volume: number
  muted: boolean
}

let activeMediaApi: AudioPlayerApi | null = null
const mediaBridgeListeners = new Set<() => void>()

export function getShellMediaApi(): AudioPlayerApi | null {
  return activeMediaApi
}

export function getShellMediaSnapshot(): ShellMediaSnapshot {
  if (!activeMediaApi) {
    return {
      mainTrack: null,
      mainStatus: 'idle',
      ambientTrack: null,
      ambientPlaying: false,
      ambientVolume: DEFAULT_PREFS.ambientVolume,
      autoDuck: true,
      ducked: false,
      volume: 1,
      muted: false,
    }
  }
  const t = activeMediaApi.track
  return {
    mainTrack: t
      ? {
          id: t.articleId,
          src: t.audioUrl || undefined,
          synthPreset: t.synthPreset,
          title: t.title,
          subtitle: t.feedTitle,
          author: t.author,
          image: t.image,
          articleUrl: t.articleUrl,
          sourceLink: t.sourceLink,
          sourceHref: t.sourceHref,
        }
      : null,
    mainStatus: activeMediaApi.status,
    ambientTrack: activeMediaApi.ambientTrack,
    ambientPlaying: activeMediaApi.ambientPlaying,
    ambientVolume: activeMediaApi.ambientVolume,
    autoDuck: activeMediaApi.autoDuck,
    ducked: activeMediaApi.ducked,
    volume: activeMediaApi.volume,
    muted: activeMediaApi.muted,
  }
}

export function subscribeShellMedia(cb: () => void): () => void {
  mediaBridgeListeners.add(cb)
  return () => {
    mediaBridgeListeners.delete(cb)
  }
}

const AudioPlayerContext = createContext<AudioPlayerApi | null>(null)

export function useAudioPlayer(): AudioPlayerApi {
  const ctx = useContext(AudioPlayerContext)
  if (!ctx) throw new Error('useAudioPlayer must be used inside <AudioPlayerProvider>')
  return ctx
}

export function useAudioProgress(): AudioProgress {
  const { _progress } = useAudioPlayer()
  return useSyncExternalStore(_progress.subscribe, _progress.getSnapshot, _progress.getSnapshot)
}

function calcBuffered(el: HTMLAudioElement): number {
  try {
    if (el.buffered.length === 0) return 0
    return el.buffered.end(el.buffered.length - 1)
  } catch {
    return 0
  }
}

/**
 * Shell-level singleton 3-track media provider (`main` + `ambient` + `sfx`).
 * Keeps persistent audio elements + WebAudio synth nodes mounted across all module switches,
 * coordinates cross-tab playback via mediaBus, and smoothly auto-ducks `ambient` to 28% gain
 * whenever `main`, `video`, or `listen` (TTS narrator) is actively playing.
 */
export function AudioPlayerProvider({
  children,
  activeModule: module = '',
  articleModule = 'rss',
}: {
  children: ReactNode
  /** The module on screen: the player's palette commands run there (no module switch). */
  activeModule?: string
  /** Module of non-generic (article) tracks, whose palette commands open it. */
  articleModule?: string
}) {
  const initialTrack = useMemo(() => readLastTrack(), [])
  const initialPrefs = useMemo(() => readPrefs(), [])

  const [track, setTrack] = useState<AudioTrack | null>(initialTrack)
  const [status, setStatus] = useState<AudioStatus>(initialTrack ? 'paused' : 'idle')
  const [error, setError] = useState('')
  const [playbackRate, setPlaybackRateState] = useState(initialPrefs.rate)
  const [volume, setVolumeState] = useState(initialPrefs.volume)
  const [muted, setMutedState] = useState(initialPrefs.muted)
  const [collapsed, setCollapsedState] = useState(initialPrefs.collapsed)
  const [inlineVisibleMap, setInlineVisibleMap] = useState<Record<string, boolean>>({})

  // Channel 2 (`ambient`) state
  const [ambientTrack, setAmbientTrack] = useState<MediaTrack | null>(null)
  const [ambientPlaying, setAmbientPlaying] = useState(false)
  const [ambientVolume, setAmbientVolumeState] = useState(initialPrefs.ambientVolume)
  const [autoDuck, setAutoDuckState] = useState(initialPrefs.autoDuck)
  const [busVoiceActive, setBusVoiceActive] = useState<boolean>(() => isAnyVoiceActive())

  const progressRef = useRef<ProgressStore | null>(null)
  if (!progressRef.current) {
    const store = new ProgressStore()
    if (initialTrack && initialTrack.rememberPosition !== false) {
      const saved = getSavedAudioPosition(initialTrack.articleId)
      if (saved) store.reset(saved.time, saved.duration)
    }
    progressRef.current = store
  }
  const progress = progressRef.current

  const audioRef = useRef<HTMLAudioElement | null>(null)
  const ambientAudioRef = useRef<HTMLAudioElement | null>(null)
  const webAudioRef = useRef<AudioContext | null>(null)
  const mainSynthRef = useRef<SynthHandle | null>(null)
  const ambientSynthRef = useRef<SynthHandle | null>(null)

  const trackRef = useRef<AudioTrack | null>(track)
  trackRef.current = track
  const pendingSeekRef = useRef<number | null>(
    initialTrack && initialTrack.rememberPosition !== false ? (getSavedAudioPosition(initialTrack.articleId)?.time ?? null) : null,
  )
  const lastSavedAtRef = useRef(0)

  const ensureAudioContext = useCallback((): AudioContext => {
    if (!webAudioRef.current) {
      const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
      webAudioRef.current = new Ctor()
    }
    if (webAudioRef.current.state === 'suspended') {
      void webAudioRef.current.resume()
    }
    return webAudioRef.current
  }, [])

  const stopMainSynth = useCallback(() => {
    if (mainSynthRef.current) {
      mainSynthRef.current.stop()
      mainSynthRef.current = null
    }
  }, [])

  const persistPrefs = useCallback((patch: Partial<AudioPrefs>) => {
    const cur = readPrefs()
    writeJSON(PREFS_KEY(), { ...cur, ...patch })
  }, [])

  const flushPosition = useCallback(
    (force = false) => {
      const t = trackRef.current
      const el = audioRef.current
      if (!t || !el || t.synthPreset || t.rememberPosition === false) return
      const now = Date.now()
      if (!force && now - lastSavedAtRef.current < 5000) return
      lastSavedAtRef.current = now
      const time = pendingSeekRef.current ?? el.currentTime
      const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : progress.getSnapshot().duration
      savePosition(t.articleId, time, dur)
    },
    [progress],
  )

  // Report main channel voice activity to mediaBus and observe other foreground streams (video / listen / remote tabs).
  useEffect(() => {
    reportVoiceActive('audio', status === 'playing')
    return () => reportVoiceActive('audio', false)
  }, [status])

  useEffect(() => {
    return onVoiceActivityChange((active) => setBusVoiceActive(active))
  }, [])

  const foregroundSpeaking = status === 'playing' || busVoiceActive
  const ducked = Boolean(ambientTrack && ambientPlaying && autoDuck && foregroundSpeaking)

  // Sync main element / synth volume, mute, and rate whenever preferences change.
  useEffect(() => {
    const el = audioRef.current
    if (el) {
      el.playbackRate = playbackRate
      el.volume = volume
      el.muted = muted
    }
    if (mainSynthRef.current && webAudioRef.current) {
      const target = muted ? 0.0001 : Math.max(0.0001, volume)
      mainSynthRef.current.gainNode.gain.setTargetAtTime(target, webAudioRef.current.currentTime, 0.08)
    }
  }, [playbackRate, volume, muted, track?.audioUrl])

  // Real-time smooth Auto-Ducking (28% gain) on Channel 2 (`ambient`) whenever foreground voice speaks.
  useEffect(() => {
    const factor = autoDuck && foregroundSpeaking ? AUTO_DUCK_RATIO : 1
    const effective = muted ? 0 : Math.max(0, Math.min(1, ambientVolume * factor))
    if (ambientAudioRef.current) {
      ambientAudioRef.current.volume = effective
      ambientAudioRef.current.muted = muted
    }
    if (ambientSynthRef.current && webAudioRef.current) {
      ambientSynthRef.current.gainNode.gain.setTargetAtTime(
        Math.max(0.0001, effective),
        webAudioRef.current.currentTime,
        0.18,
      )
    }
  }, [ambientVolume, autoDuck, foregroundSpeaking, muted])

  // Persist current position on page unload.
  useEffect(() => {
    const onUnload = () => flushPosition(true)
    window.addEventListener('beforeunload', onUnload)
    window.addEventListener('pagehide', onUnload)
    return () => {
      window.removeEventListener('beforeunload', onUnload)
      window.removeEventListener('pagehide', onUnload)
    }
  }, [flushPosition])

  const updateMediaPosition = useCallback((el: HTMLAudioElement) => {
    try {
      if (!('mediaSession' in navigator) || !navigator.mediaSession.setPositionState) return
      if (!Number.isFinite(el.duration) || el.duration <= 0) return
      navigator.mediaSession.setPositionState({
        duration: el.duration,
        playbackRate: el.playbackRate || 1,
        position: Math.min(el.currentTime, el.duration),
      })
    } catch {
      // ignore unsupported browsers
    }
  }, [])

  // Pause main audio automatically when video, listen narrator, or another browser tab claims playback.
  useEffect(() => {
    return onOtherMediaPlay('audio', () => {
      if (mainSynthRef.current) {
        stopMainSynth()
        setStatus((s) => (s === 'playing' ? 'paused' : s))
      }
      const el = audioRef.current
      if (el && !el.paused) {
        el.pause()
      }
    })
  }, [stopMainSynth])

  const startPlayback = useCallback(async (el: HTMLAudioElement) => {
    claimMediaPlayback('audio')
    setError('')
    setStatus('loading')
    try {
      if (pendingSeekRef.current !== null && el.readyState >= 1) {
        const target = pendingSeekRef.current
        pendingSeekRef.current = null
        el.currentTime = Number.isFinite(el.duration) && el.duration > 0 ? Math.min(target, Math.max(0, el.duration - 1)) : target
      }
      await el.play()
    } catch (e: any) {
      if (e?.name === 'AbortError') return
      setStatus('paused')
      if (e?.name === 'NotAllowedError') {
        setError('浏览器阻止了自动播放，请再次点击播放')
      } else {
        setError(e?.message || '音频无法播放')
      }
    }
  }, [])

  const playTrack = useCallback(
    (next: AudioTrack, opts?: { fromStart?: boolean; startAt?: number }) => {
      const el = audioRef.current
      const cur = trackRef.current

      // Procedural WebAudio synth on main channel (e.g. focus tone)
      if (next.synthPreset && !next.audioUrl) {
        flushPosition(true)
        if (el && !el.paused) el.pause()
        stopMainSynth()
        claimMediaPlayback('audio')
        setTrack(next)
        setError('')
        progress.reset(0, 0)
        try {
          const ctx = ensureAudioContext()
          mainSynthRef.current = createProceduralSynth(ctx, next.synthPreset, muted ? 0.0001 : volume)
          setStatus('playing')
        } catch (e: any) {
          setStatus('error')
          setError(e?.message || '合成音频启动失败')
        }
        return
      }

      stopMainSynth()
      if (
        cur &&
        cur.articleId === next.articleId &&
        cur.audioUrl === next.audioUrl &&
        !opts?.fromStart &&
        opts?.startAt === undefined
      ) {
        if (!el) return
        if (el.paused) void startPlayback(el)
        else el.pause()
        return
      }
      flushPosition(true)
      const remember = next.rememberPosition !== false
      const saved = !remember || opts?.fromStart || opts?.startAt !== undefined ? null : getSavedAudioPosition(next.articleId)
      const resumeAt = opts?.startAt !== undefined ? Math.max(0, opts.startAt) : saved ? saved.time : 0
      pendingSeekRef.current = resumeAt > 0 ? resumeAt : null
      progress.reset(resumeAt, saved?.duration ?? 0)
      setTrack(next)
      setError('')
      setStatus('loading')
      if (remember) writeJSON(LAST_TRACK_KEY(), next)
      if (!el) return
      el.src = next.audioUrl
      el.load()
      el.playbackRate = playbackRate
      el.volume = volume
      el.muted = muted
      void startPlayback(el)
    },
    [ensureAudioContext, flushPosition, muted, playbackRate, progress, startPlayback, stopMainSynth, volume],
  )

  const playMain = useCallback(
    (item: MediaTrack, opts?: { fromStart?: boolean; startAt?: number }) => {
      const adapted: AudioTrack = {
        articleId: item.id,
        audioUrl: item.src || '',
        synthPreset: item.synthPreset,
        title: item.title,
        feedTitle: item.subtitle || item.author || '工作台媒体',
        author: item.author,
        image: item.image,
        articleUrl: item.articleUrl,
        sourceLink: item.sourceLink,
        sourceHref: item.sourceHref,
        onOpenSource: item.onOpenSource,
        rememberPosition: item.rememberPosition,
        generic: true,
      }
      playTrack(adapted, opts)
    },
    [playTrack],
  )

  const toggle = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    if (cur.synthPreset && !cur.audioUrl) {
      if (status === 'playing') {
        stopMainSynth()
        setStatus('paused')
      } else {
        playTrack(cur)
      }
      return
    }
    const el = audioRef.current
    if (!el) return
    if (el.paused) {
      if (!el.getAttribute('src') || el.src !== cur.audioUrl) {
        el.src = cur.audioUrl
        el.load()
      }
      void startPlayback(el)
    } else {
      el.pause()
    }
  }, [playTrack, startPlayback, status, stopMainSynth])

  const pause = useCallback(() => {
    if (mainSynthRef.current) {
      stopMainSynth()
      setStatus('paused')
    }
    audioRef.current?.pause()
  }, [stopMainSynth])

  const seek = useCallback(
    (seconds: number) => {
      const el = audioRef.current
      if (!el || !trackRef.current || trackRef.current.synthPreset) return
      const snap = progress.getSnapshot()
      const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : snap.duration
      const clamped = dur > 0 ? Math.min(Math.max(0, seconds), dur) : Math.max(0, seconds)
      if (el.readyState >= 1) {
        pendingSeekRef.current = null
        el.currentTime = clamped
      } else {
        pendingSeekRef.current = clamped
      }
      progress.set({ currentTime: clamped })
      flushPosition(true)
      updateMediaPosition(el)
    },
    [progress, flushPosition, updateMediaPosition],
  )

  const skip = useCallback(
    (delta: number) => {
      const snap = progress.getSnapshot()
      seek(snap.currentTime + delta)
    },
    [progress, seek],
  )

  const setRate = useCallback(
    (rate: number) => {
      setPlaybackRateState(rate)
      persistPrefs({ rate })
      if (audioRef.current) {
        audioRef.current.playbackRate = rate
        updateMediaPosition(audioRef.current)
      }
    },
    [persistPrefs, updateMediaPosition],
  )

  const cycleRate = useCallback(() => {
    const idx = PLAYBACK_RATES.findIndex((r) => Math.abs(r - playbackRate) < 0.01)
    const next = PLAYBACK_RATES[(idx + 1) % PLAYBACK_RATES.length]
    setRate(next)
  }, [playbackRate, setRate])

  const setVolume = useCallback(
    (v: number) => {
      const clamped = Math.min(1, Math.max(0, v))
      setVolumeState(clamped)
      if (clamped > 0 && muted) {
        setMutedState(false)
        persistPrefs({ volume: clamped, muted: false })
      } else {
        persistPrefs({ volume: clamped })
      }
    },
    [muted, persistPrefs],
  )

  const toggleMute = useCallback(() => {
    setMutedState((prev) => {
      const next = !prev
      persistPrefs({ muted: next })
      return next
    })
  }, [persistPrefs])

  const setCollapsed = useCallback(
    (next: boolean) => {
      setCollapsedState(next)
      persistPrefs({ collapsed: next })
    },
    [persistPrefs],
  )

  const retry = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    if (cur.synthPreset && !cur.audioUrl) {
      playTrack(cur)
      return
    }
    const el = audioRef.current
    if (!el) return
    const snap = progress.getSnapshot()
    if (snap.currentTime > 0) pendingSeekRef.current = snap.currentTime
    el.src = cur.audioUrl
    el.load()
    void startPlayback(el)
  }, [playTrack, progress, startPlayback])

  const close = useCallback(() => {
    flushPosition(true)
    stopMainSynth()
    const el = audioRef.current
    if (el) {
      el.pause()
      el.removeAttribute('src')
      el.load()
    }
    pendingSeekRef.current = null
    setTrack(null)
    setStatus('idle')
    setError('')
    progress.reset(0, 0)
    writeJSON(LAST_TRACK_KEY(), null)
  }, [flushPosition, progress, stopMainSynth])

  const reportInlineVisible = useCallback((articleId: string, visible: boolean) => {
    setInlineVisibleMap((prev) => {
      if (Boolean(prev[articleId]) === visible) return prev
      const next = { ...prev }
      if (visible) next[articleId] = true
      else delete next[articleId]
      return next
    })
  }, [])

  // ---- Channel 2: Ambient Soundscape Controls ----
  const stopAmbientNodes = useCallback(() => {
    if (ambientSynthRef.current) {
      ambientSynthRef.current.stop()
      ambientSynthRef.current = null
    }
    if (ambientAudioRef.current) {
      ambientAudioRef.current.pause()
      ambientAudioRef.current.removeAttribute('src')
      ambientAudioRef.current.load()
    }
  }, [])

  const stopAmbient = useCallback(() => {
    stopAmbientNodes()
    setAmbientTrack(null)
    setAmbientPlaying(false)
  }, [stopAmbientNodes])

  const playAmbient = useCallback(
    (next: MediaTrack) => {
      stopAmbientNodes()
      setAmbientTrack(next)
      const factor = autoDuck && foregroundSpeaking ? AUTO_DUCK_RATIO : 1
      const effective = muted ? 0 : Math.max(0.001, Math.min(1, ambientVolume * factor))

      if (next.synthPreset || !next.src) {
        try {
          const ctx = ensureAudioContext()
          const preset: SynthPreset = next.synthPreset || 'rain'
          ambientSynthRef.current = createProceduralSynth(ctx, preset, effective)
          setAmbientPlaying(true)
        } catch {
          setAmbientPlaying(false)
        }
        return
      }

      const el = ambientAudioRef.current
      if (!el) return
      el.src = next.src
      el.loop = true
      el.volume = effective
      el.muted = muted
      void el
        .play()
        .then(() => setAmbientPlaying(true))
        .catch(() => setAmbientPlaying(false))
    },
    [ambientVolume, autoDuck, ensureAudioContext, foregroundSpeaking, muted, stopAmbientNodes],
  )

  const toggleAmbient = useCallback(() => {
    if (!ambientTrack) return
    if (ambientPlaying) {
      if (ambientSynthRef.current) {
        ambientSynthRef.current.stop()
        ambientSynthRef.current = null
      }
      ambientAudioRef.current?.pause()
      setAmbientPlaying(false)
    } else {
      playAmbient(ambientTrack)
    }
  }, [ambientPlaying, ambientTrack, playAmbient])

  const setAmbientVolume = useCallback(
    (v: number) => {
      const clamped = Math.min(1, Math.max(0, v))
      setAmbientVolumeState(clamped)
      persistPrefs({ ambientVolume: clamped })
    },
    [persistPrefs],
  )

  const setAutoDuck = useCallback(
    (enabled: boolean) => {
      setAutoDuckState(enabled)
      persistPrefs({ autoDuck: enabled })
    },
    [persistPrefs],
  )

  // ---- Channel 3: Transient SFX Controls ----
  const playSfx = useCallback(
    (input: SfxPreset | { src?: string; preset?: SfxPreset } = 'chime') => {
      if (muted || volume <= 0) return
      if (typeof input === 'object' && input.src) {
        try {
          const cue = new Audio(input.src)
          cue.volume = Math.min(1, Math.max(0.05, volume * 0.85))
          void cue.play().catch(() => {})
        } catch {
          // ignore
        }
        return
      }
      const preset: SfxPreset = typeof input === 'string' ? input : input.preset || 'chime'
      try {
        const ctx = ensureAudioContext()
        playProceduralChime(ctx, preset, volume)
      } catch {
        // ignore WebAudio restrictions before user gesture
      }
    },
    [ensureAudioContext, muted, volume],
  )

  // Clean up WebAudio nodes if provider unmounts.
  useEffect(() => {
    return () => {
      stopMainSynth()
      stopAmbientNodes()
      void webAudioRef.current?.close().catch(() => {})
    }
  }, [stopAmbientNodes, stopMainSynth])

  // Bind native <audio> DOM events once.
  useEffect(() => {
    const el = audioRef.current
    if (!el) return
    if (initialTrack && initialTrack.audioUrl) {
      el.src = initialTrack.audioUrl
      el.playbackRate = initialPrefs.rate
      el.volume = initialPrefs.volume
      el.muted = initialPrefs.muted
    }

    const onLoadedMetadata = () => {
      const dur = Number.isFinite(el.duration) ? el.duration : 0
      if (pendingSeekRef.current !== null) {
        const target = pendingSeekRef.current
        pendingSeekRef.current = null
        el.currentTime = dur > 0 ? Math.min(target, Math.max(0, dur - 1)) : target
      }
      progress.set({ currentTime: el.currentTime, duration: dur, buffered: calcBuffered(el) })
      updateMediaPosition(el)
    }
    const onTimeUpdate = () => {
      const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : progress.getSnapshot().duration
      progress.set({ currentTime: el.currentTime, duration: dur, buffered: calcBuffered(el) })
      flushPosition(false)
    }
    const onProgress = () => {
      progress.set({ buffered: calcBuffered(el) })
    }
    const onPlaying = () => {
      setError('')
      setStatus('playing')
      updateMediaPosition(el)
    }
    const onPause = () => {
      if (!el.ended && !mainSynthRef.current) setStatus((s) => (s === 'idle' || s === 'error' ? s : 'paused'))
      flushPosition(true)
    }
    const onWaiting = () => {
      if (!mainSynthRef.current) setStatus((s) => (s === 'idle' || s === 'error' ? s : 'loading'))
    }
    const onCanPlay = () => {
      if (!mainSynthRef.current) setStatus((s) => (s === 'loading' ? (el.paused ? 'paused' : 'playing') : s))
    }
    const onEnded = () => {
      const cur = trackRef.current
      if (cur && cur.rememberPosition !== false) {
        const dur = Number.isFinite(el.duration) ? el.duration : 0
        savePosition(cur.articleId, dur || 999999, dur || 999999)
      }
      writeJSON(LAST_TRACK_KEY(), null)
      setStatus('paused')
      progress.set({ currentTime: Number.isFinite(el.duration) ? el.duration : progress.getSnapshot().duration })
    }
    const onError = () => {
      if (!trackRef.current || trackRef.current.synthPreset) return
      const code = el.error?.code
      const msg =
        code === MediaError.MEDIA_ERR_NETWORK
          ? '音频网络加载中断'
          : code === MediaError.MEDIA_ERR_DECODE
            ? '音频解码失败'
            : code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED
              ? '音频地址不可用或格式不受支持'
              : '音频加载失败'
      setError(msg)
      setStatus('error')
    }

    el.addEventListener('loadedmetadata', onLoadedMetadata)
    el.addEventListener('durationchange', onLoadedMetadata)
    el.addEventListener('timeupdate', onTimeUpdate)
    el.addEventListener('progress', onProgress)
    el.addEventListener('playing', onPlaying)
    el.addEventListener('pause', onPause)
    el.addEventListener('waiting', onWaiting)
    el.addEventListener('canplay', onCanPlay)
    el.addEventListener('ended', onEnded)
    el.addEventListener('error', onError)
    return () => {
      el.removeEventListener('loadedmetadata', onLoadedMetadata)
      el.removeEventListener('durationchange', onLoadedMetadata)
      el.removeEventListener('timeupdate', onTimeUpdate)
      el.removeEventListener('progress', onProgress)
      el.removeEventListener('playing', onPlaying)
      el.removeEventListener('pause', onPause)
      el.removeEventListener('waiting', onWaiting)
      el.removeEventListener('canplay', onCanPlay)
      el.removeEventListener('ended', onEnded)
      el.removeEventListener('error', onError)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Media Session API integration (macOS Now Playing / hardware media keys / AirPods).
  useEffect(() => {
    if (!('mediaSession' in navigator)) return
    const ms = navigator.mediaSession
    if (!track) {
      ms.metadata = null
      ms.playbackState = 'none'
      return
    }
    try {
      ms.metadata = new MediaMetadata({
        title: track.title,
        artist: track.author || track.feedTitle,
        album: track.feedTitle,
        artwork: track.image ? [{ src: track.image }] : [],
      })
    } catch {
      // ignore invalid artwork / unsupported metadata
    }
    ms.playbackState = status === 'playing' ? 'playing' : 'paused'
    const safeHandler = (action: MediaSessionAction, fn: MediaSessionActionHandler | null) => {
      try {
        ms.setActionHandler(action, fn)
      } catch {
        // unsupported action
      }
    }
    safeHandler('play', () => toggle())
    safeHandler('pause', () => pause())
    safeHandler('seekbackward', (d) => skip(-(d.seekOffset || 15)))
    safeHandler('seekforward', (d) => skip(d.seekOffset || 30))
    safeHandler('seekto', (d) => {
      if (typeof d.seekTime === 'number') seek(d.seekTime)
    })
    safeHandler('stop', () => close())
    return () => {
      safeHandler('play', null)
      safeHandler('pause', null)
      safeHandler('seekbackward', null)
      safeHandler('seekforward', null)
      safeHandler('seekto', null)
      safeHandler('stop', null)
    }
  }, [track, status, toggle, pause, skip, seek, close])

  // Global ⌘K palette commands for both main track and ambient white-noise soundscapes.
  const commands = useMemo<CommandItem[]>(() => {
    const list: CommandItem[] = []
    if (track) {
      const playing = status === 'playing'
      const cat = track.generic ? '媒体播放' : '播客播放'
      list.push({
        id: 'audio.toggle',
        category: cat,
        title: playing ? `暂停播放：${track.title}` : `继续播放：${track.title}`,
        sub: track.feedTitle,
        icon: playing ? Pause : Play,
        module,
        run: () => toggle(),
      })
      if (!track.synthPreset) {
        list.push(
          {
            id: 'audio.back',
            category: cat,
            title: '快退 15 秒',
            sub: track.title,
            icon: Rewind,
            module,
            run: () => skip(-15),
          },
          {
            id: 'audio.forward',
            category: cat,
            title: '快进 30 秒',
            sub: track.title,
            icon: FastForward,
            module,
            run: () => skip(30),
          },
        )
      }
      if (canOpenAudioTrackSource(track)) {
        list.push({
          id: 'audio.open',
          category: cat,
          title: track.generic ? `打开来源：${track.title}` : '回到正在听的播客单集',
          sub: `${track.feedTitle} · ${track.title}`,
          icon: Headphones,
          module: track.sourceLink?.module || (!track.generic ? articleModule : module),
          run: () => openAudioTrackSource(track),
        })
      }
      list.push({
        id: 'audio.close',
        category: cat,
        title: '关闭后台主音轨播放器',
        sub: track.title,
        icon: X,
        module,
        run: () => close(),
      })
    }

    if (ambientTrack) {
      list.push({
        id: 'ambient.stop',
        category: '环境白噪音',
        title: `关闭环境音：${ambientTrack.title}`,
        sub: autoDuck ? '播客/听书播放时自动闪避至 28%' : '自动闪避已关闭',
        icon: X,
        module,
        run: () => stopAmbient(),
      })
    } else {
      list.push(
        {
          id: 'ambient.rain',
          category: '环境白噪音',
          title: '开启环境音：细雨白噪音',
          sub: '后台循环 · 播客与听书播放时自动闪避至 28%',
          keywords: ['ambient', 'rain', 'whitenoise', '白噪音', '雨声', '专注'],
          icon: CloudRain,
          module,
          run: () => playAmbient({ id: 'builtin:rain', synthPreset: 'rain', title: '细雨白噪音', subtitle: '内置环境音轨' }),
        },
        {
          id: 'ambient.waves',
          category: '环境白噪音',
          title: '开启环境音：海岸潮汐声',
          sub: '后台循环 · 播客与听书播放时自动闪避至 28%',
          keywords: ['ambient', 'waves', 'ocean', '白噪音', '海浪', '专注'],
          icon: Waves,
          module,
          run: () => playAmbient({ id: 'builtin:waves', synthPreset: 'waves', title: '海岸潮汐声', subtitle: '内置环境音轨' }),
        },
      )
    }
    return list
  }, [track, status, module, articleModule, ambientTrack, autoDuck, toggle, skip, close, stopAmbient, playAmbient])
  useRegisterCommands('audio', commands)

  const inlineVisible = Boolean(track && inlineVisibleMap[track.articleId])

  const value = useMemo<AudioPlayerApi>(
    () => ({
      track,
      status,
      error,
      playbackRate,
      volume,
      muted,
      collapsed,
      inlineVisible,
      playTrack,
      playMain,
      toggle,
      pause,
      seek,
      skip,
      setRate,
      cycleRate,
      setVolume,
      toggleMute,
      setCollapsed,
      retry,
      close,
      reportInlineVisible,
      ambientTrack,
      ambientPlaying,
      ambientVolume,
      autoDuck,
      ducked,
      playAmbient,
      toggleAmbient,
      stopAmbient,
      setAmbientVolume,
      setAutoDuck,
      playSfx,
      _progress: progress,
    }),
    [
      track,
      status,
      error,
      playbackRate,
      volume,
      muted,
      collapsed,
      inlineVisible,
      playTrack,
      playMain,
      toggle,
      pause,
      seek,
      skip,
      setRate,
      cycleRate,
      setVolume,
      toggleMute,
      setCollapsed,
      retry,
      close,
      reportInlineVisible,
      ambientTrack,
      ambientPlaying,
      ambientVolume,
      autoDuck,
      ducked,
      playAmbient,
      toggleAmbient,
      stopAmbient,
      setAmbientVolume,
      setAutoDuck,
      playSfx,
      progress,
    ],
  )

  useEffect(() => {
    activeMediaApi = value
    mediaBridgeListeners.forEach((fn) => {
      try {
        fn()
      } catch {
        // ignore listener error
      }
    })
    return () => {
      if (activeMediaApi === value) activeMediaApi = null
    }
  }, [value])

  return (
    <AudioPlayerContext.Provider value={value}>
      {/* Single persistent <audio> element for main stream; no crossOrigin so third-party podcast CDNs without CORS play. */}
      <audio ref={audioRef} preload="metadata" className="hidden" />
      {/* Independent <audio> element for URL-backed ambient loops. */}
      <audio ref={ambientAudioRef} preload="auto" loop className="hidden" />
      {children}
    </AudioPlayerContext.Provider>
  )
}
