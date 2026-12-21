import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Headphones, Pause, Play, Volume2, Waves, X } from 'lucide-react'
import type { MediaServiceApi, MediaTrack, RouteTarget, SynthPreset } from '@workbench/sdk'

const MediaCtx = createContext<MediaServiceApi | null>(null)

export function useMedia(): MediaServiceApi {
  const v = useContext(MediaCtx)
  if (!v) throw new Error('useMedia must be used inside MediaProvider')
  return v
}

interface SynthHandle {
  stop: () => void
  gainNode: GainNode
}

function createProceduralAmbient(
  audioCtx: AudioContext,
  preset: SynthPreset,
  initialGain: number,
): SynthHandle {
  const gainNode = audioCtx.createGain()
  gainNode.gain.setValueAtTime(Math.max(0.001, initialGain), audioCtx.currentTime)
  gainNode.connect(audioCtx.destination)

  if (preset === 'focus-tone') {
    const osc1 = audioCtx.createOscillator()
    const osc2 = audioCtx.createOscillator()
    osc1.type = 'sine'
    osc2.type = 'sine'
    osc1.frequency.value = 220
    osc2.frequency.value = 224 // gentle binaural 4Hz beat
    const subGain = audioCtx.createGain()
    subGain.gain.value = 0.14
    osc1.connect(subGain)
    osc2.connect(subGain)
    subGain.connect(gainNode)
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
  const noiseBuffer = audioCtx.createBuffer(1, bufferSize, audioCtx.sampleRate)
  const output = noiseBuffer.getChannelData(0)
  if (preset === 'white') {
    for (let i = 0; i < bufferSize; i++) {
      output[i] = (Math.random() * 2 - 1) * 0.14
    }
  } else if (preset === 'brown') {
    let last = 0
    for (let i = 0; i < bufferSize; i++) {
      const white = Math.random() * 2 - 1
      last = (last + 0.02 * white) / 1.02
      output[i] = last * 0.45
    }
  } else {
    let b0 = 0
    let b1 = 0
    let b2 = 0
    for (let i = 0; i < bufferSize; i++) {
      const white = Math.random() * 2 - 1
      b0 = 0.99765 * b0 + white * 0.099046
      b1 = 0.963 * b1 + white * 0.2965164
      b2 = 0.57 * b2 + white * 1.0526913
      output[i] = (b0 + b1 + b2 + white * 0.1848) * 0.05
    }
  }

  const whiteNoise = audioCtx.createBufferSource()
  whiteNoise.buffer = noiseBuffer
  whiteNoise.loop = true

  const filter = audioCtx.createBiquadFilter()
  filter.type = 'lowpass'
  filter.frequency.value = preset === 'waves' ? 420 : preset === 'brown' ? 520 : preset === 'white' ? 3200 : 1150

  let lfo: OscillatorNode | null = null
  if (preset === 'waves') {
    lfo = audioCtx.createOscillator()
    const lfoGain = audioCtx.createGain()
    lfo.frequency.value = 0.14
    lfoGain.gain.value = 280
    lfo.connect(lfoGain)
    lfoGain.connect(filter.frequency)
    lfo.start()
  }

  whiteNoise.connect(filter)
  filter.connect(gainNode)
  whiteNoise.start()

  return {
    gainNode,
    stop: () => {
      try {
        whiteNoise.stop()
        lfo?.stop()
        gainNode.disconnect()
      } catch {
        // ignore
      }
    },
  }
}

function playProceduralChime(audioCtx: AudioContext, preset: 'chime' | 'done', volume: number) {
  const notes = preset === 'done' ? [523.25, 659.25, 783.99] : [587.33, 880]
  notes.forEach((freq, idx) => {
    const osc = audioCtx.createOscillator()
    const g = audioCtx.createGain()
    osc.type = 'sine'
    osc.frequency.setValueAtTime(freq, audioCtx.currentTime + idx * 0.11)
    const start = audioCtx.currentTime + idx * 0.11
    g.gain.setValueAtTime(0.001, start)
    g.gain.exponentialRampToValueAtTime(Math.max(0.02, volume * 0.28), start + 0.02)
    g.gain.exponentialRampToValueAtTime(0.0001, start + 0.55)
    osc.connect(g)
    g.connect(audioCtx.destination)
    osc.start(start)
    osc.stop(start + 0.6)
  })
}

export function MediaProvider({
  storagePrefix,
  onNavigate,
  children,
}: {
  storagePrefix: string
  onNavigate?: (target: RouteTarget) => void
  children: ReactNode
}) {
  const [mainTrack, setMainTrack] = useState<MediaTrack | null>(null)
  const [mainStatus, setMainStatus] = useState<'idle' | 'loading' | 'playing' | 'paused' | 'error'>('idle')
  const [ambientTrack, setAmbientTrack] = useState<MediaTrack | null>(null)
  const [ambientPlaying, setAmbientPlaying] = useState(false)
  const [ambientVolume, setAmbientVolumeState] = useState(0.65)
  const [autoDuck, setAutoDuck] = useState(true)
  const [volume, setVolumeState] = useState(0.8)

  const mainAudioRef = useRef<HTMLAudioElement | null>(null)
  const mainSynthRef = useRef<SynthHandle | null>(null)
  const ambientAudioRef = useRef<HTMLAudioElement | null>(null)
  const ambientSynthRef = useRef<SynthHandle | null>(null)
  const webAudioRef = useRef<AudioContext | null>(null)
  const bcRef = useRef<BroadcastChannel | null>(null)
  const tabIdRef = useRef<string>(Math.random().toString(36).slice(2))

  const ensureAudioContext = useCallback(() => {
    if (!webAudioRef.current) {
      const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
      webAudioRef.current = new Ctor()
    }
    if (webAudioRef.current.state === 'suspended') {
      void webAudioRef.current.resume()
    }
    return webAudioRef.current
  }, [])

  // Cross-tab main channel coordination so two tabs never talk over each other
  useEffect(() => {
    if (typeof BroadcastChannel === 'undefined') return
    const ch = new BroadcastChannel(`${storagePrefix}media_bus`)
    bcRef.current = ch
    ch.onmessage = (ev) => {
      if (ev.data?.type === 'main-claim' && ev.data?.tabId !== tabIdRef.current) {
        mainAudioRef.current?.pause()
        mainSynthRef.current?.stop()
        mainSynthRef.current = null
        setMainStatus((prev) => (prev === 'playing' ? 'paused' : prev))
      }
    }
    return () => {
      ch.close()
      bcRef.current = null
    }
  }, [storagePrefix])

  const ducked = Boolean(ambientTrack && ambientPlaying && autoDuck && mainStatus === 'playing')

  // Apply real-time Auto-Ducking to ambient channel whenever mainStatus === 'playing'
  useEffect(() => {
    const duckFactor = autoDuck && mainStatus === 'playing' ? 0.28 : 1.0
    const targetVol = Math.max(0, Math.min(1, ambientVolume * volume * duckFactor))
    if (ambientAudioRef.current) {
      ambientAudioRef.current.volume = targetVol
    }
    if (ambientSynthRef.current && webAudioRef.current) {
      ambientSynthRef.current.gainNode.gain.setTargetAtTime(
        Math.max(0.001, targetVol),
        webAudioRef.current.currentTime,
        0.18,
      )
    }
    if (mainAudioRef.current) {
      mainAudioRef.current.volume = volume
    }
    if (mainSynthRef.current && webAudioRef.current) {
      mainSynthRef.current.gainNode.gain.setTargetAtTime(
        Math.max(0.001, volume),
        webAudioRef.current.currentTime,
        0.08,
      )
    }
  }, [ambientVolume, autoDuck, mainStatus, volume])

  const stopMainInternal = useCallback(() => {
    if (mainAudioRef.current) {
      mainAudioRef.current.pause()
      mainAudioRef.current.removeAttribute('src')
    }
    if (mainSynthRef.current) {
      mainSynthRef.current.stop()
      mainSynthRef.current = null
    }
  }, [])

  const playMain = useCallback(
    (track: MediaTrack, opts?: { startAt?: number }) => {
      stopMainInternal()
      bcRef.current?.postMessage({ type: 'main-claim', tabId: tabIdRef.current })
      setMainTrack(track)

      if (track.synthPreset || !track.src) {
        const ctx = ensureAudioContext()
        const preset: SynthPreset = track.synthPreset || 'focus-tone'
        mainSynthRef.current = createProceduralAmbient(ctx, preset, volume)
        setMainStatus('playing')
      } else {
        if (!mainAudioRef.current) {
          mainAudioRef.current = new Audio()
          mainAudioRef.current.addEventListener('playing', () => setMainStatus('playing'))
          mainAudioRef.current.addEventListener('pause', () =>
            setMainStatus((s) => (s === 'idle' ? 'idle' : 'paused')),
          )
          mainAudioRef.current.addEventListener('ended', () => setMainStatus('paused'))
          mainAudioRef.current.addEventListener('error', () => setMainStatus('error'))
        }
        const el = mainAudioRef.current
        el.src = track.src
        el.volume = volume
        if (opts?.startAt && opts.startAt > 0) {
          const targetTime = opts.startAt
          const applySeek = () => {
            try {
              el.currentTime = targetTime
            } catch {
              // ignore out-of-range seek errors
            }
          }
          if (el.readyState >= 1) {
            applySeek()
          } else {
            el.addEventListener('loadedmetadata', applySeek, { once: true })
          }
        }
        setMainStatus('loading')
        void el.play().catch(() => setMainStatus('error'))
      }

      if ('mediaSession' in navigator && typeof MediaMetadata !== 'undefined') {
        navigator.mediaSession.metadata = new MediaMetadata({
          title: track.title,
          artist: track.artist || track.subtitle || '',
        })
      }
    },
    [ensureAudioContext, stopMainInternal, volume],
  )

  const pauseMain = useCallback(() => {
    if (mainSynthRef.current) {
      mainSynthRef.current.stop()
      mainSynthRef.current = null
      setMainStatus('paused')
      return
    }
    mainAudioRef.current?.pause()
    setMainStatus((s) => (s === 'idle' ? 'idle' : 'paused'))
  }, [])

  const toggleMain = useCallback(() => {
    if (!mainTrack) return
    if (mainStatus === 'playing') {
      pauseMain()
    } else if (mainTrack.synthPreset || !mainTrack.src) {
      playMain(mainTrack)
    } else if (mainAudioRef.current) {
      bcRef.current?.postMessage({ type: 'main-claim', tabId: tabIdRef.current })
      void mainAudioRef.current.play().catch(() => setMainStatus('error'))
    }
  }, [mainStatus, mainTrack, pauseMain, playMain])

  const closeMain = useCallback(() => {
    stopMainInternal()
    setMainTrack(null)
    setMainStatus('idle')
  }, [stopMainInternal])

  const stopAmbient = useCallback(() => {
    if (ambientAudioRef.current) {
      ambientAudioRef.current.pause()
      ambientAudioRef.current.removeAttribute('src')
    }
    if (ambientSynthRef.current) {
      ambientSynthRef.current.stop()
      ambientSynthRef.current = null
    }
    setAmbientTrack(null)
    setAmbientPlaying(false)
  }, [])

  const playAmbient = useCallback(
    (track: MediaTrack) => {
      stopAmbient()
      setAmbientTrack(track)
      const duckFactor = autoDuck && mainStatus === 'playing' ? 0.28 : 1.0
      const targetVol = Math.max(0.01, ambientVolume * volume * duckFactor)

      if (track.synthPreset || !track.src) {
        const ctx = ensureAudioContext()
        const preset: SynthPreset = track.synthPreset || 'rain'
        ambientSynthRef.current = createProceduralAmbient(ctx, preset, targetVol)
        setAmbientPlaying(true)
      } else {
        if (!ambientAudioRef.current) {
          ambientAudioRef.current = new Audio()
          ambientAudioRef.current.loop = true
        }
        ambientAudioRef.current.src = track.src
        ambientAudioRef.current.volume = targetVol
        void ambientAudioRef.current
          .play()
          .then(() => setAmbientPlaying(true))
          .catch(() => setAmbientPlaying(false))
      }
    },
    [ambientVolume, autoDuck, ensureAudioContext, mainStatus, stopAmbient, volume],
  )

  const setAmbientVolume = useCallback((v: number) => {
    setAmbientVolumeState(Math.max(0, Math.min(1, v)))
  }, [])

  const playSfx = useCallback(
    (preset: 'chime' | 'done' = 'chime') => {
      try {
        const ctx = ensureAudioContext()
        playProceduralChime(ctx, preset, volume)
      } catch {
        // ignore WebAudio restrictions before user gesture
      }
    },
    [ensureAudioContext, volume],
  )

  const setVolume = useCallback((v: number) => {
    setVolumeState(Math.max(0, Math.min(1, v)))
  }, [])

  const api = useMemo<MediaServiceApi>(
    () => ({
      mainTrack,
      mainStatus,
      ambientTrack,
      ambientPlaying,
      ambientVolume,
      autoDuck,
      ducked,
      volume,
      playMain,
      toggleMain,
      pauseMain,
      closeMain,
      playAmbient,
      stopAmbient,
      setAmbientVolume,
      setAutoDuck,
      playSfx,
      setVolume,
    }),
    [
      ambientPlaying,
      ambientTrack,
      ambientVolume,
      autoDuck,
      closeMain,
      ducked,
      mainStatus,
      mainTrack,
      pauseMain,
      playAmbient,
      playMain,
      playSfx,
      setAmbientVolume,
      stopAmbient,
      toggleMain,
      volume,
      setVolume,
    ],
  )

  const isDockedVisible = Boolean(mainTrack || ambientTrack)

  return (
    <MediaCtx.Provider value={api}>
      {children}
      {isDockedVisible && (
        <div
          role="region"
          aria-label="全局多轨媒体控制栏"
          style={{
            position: 'fixed',
            right: 20,
            bottom: 20,
            zIndex: 45,
            display: 'flex',
            alignItems: 'center',
            gap: 12,
            padding: '10px 14px',
            borderRadius: 'var(--radius-xl)',
            background: 'var(--color-elevated)',
            border: '1px solid var(--color-hairline-strong)',
            boxShadow: 'var(--shadow-lg)',
            maxWidth: 460,
          }}
        >
          {mainTrack && (
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                onClick={toggleMain}
                aria-label={mainStatus === 'playing' ? '暂停主音轨' : '播放主音轨'}
                style={{ width: 32, height: 32, padding: 0, borderRadius: 999 }}
              >
                {mainStatus === 'playing' ? <Pause size={14} /> : <Play size={14} />}
              </button>
              <div
                style={{ minWidth: 0, cursor: mainTrack.sourceRoute && onNavigate ? 'pointer' : 'default' }}
                onClick={() => mainTrack.sourceRoute && onNavigate?.(mainTrack.sourceRoute)}
              >
                <div
                  style={{
                    fontSize: 13,
                    fontWeight: 600,
                    whiteSpace: 'nowrap',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    maxWidth: 160,
                  }}
                >
                  {mainTrack.title}
                </div>
                <div style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                  主音轨 · {mainStatus === 'playing' ? '播放中' : '已暂停'}
                </div>
              </div>
              <button
                type="button"
                className="ui-btn ui-btn-ghost"
                onClick={closeMain}
                aria-label="关闭主音轨"
                style={{ width: 26, height: 26, padding: 0 }}
              >
                <X size={13} />
              </button>
            </div>
          )}

          {mainTrack && ambientTrack && (
            <div style={{ width: 1, height: 28, background: 'var(--color-hairline)' }} />
          )}

          {ambientTrack && (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <span
                style={{
                  width: 28,
                  height: 28,
                  borderRadius: 999,
                  background: 'var(--color-primary-soft)',
                  color: 'var(--color-primary)',
                  display: 'inline-flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                }}
              >
                {ambientTrack.synthPreset === 'waves' ? <Waves size={14} /> : <Headphones size={14} />}
              </span>
              <div>
                <div style={{ fontSize: 12.5, fontWeight: 600 }}>{ambientTrack.title}</div>
                <div style={{ fontSize: 11, color: 'var(--color-muted)' }}>
                  环境轨{ducked ? ' · 自动闪避 28%' : ''}
                </div>
              </div>
              <button
                type="button"
                className="ui-btn ui-btn-ghost"
                onClick={stopAmbient}
                aria-label="关闭环境音"
                style={{ width: 26, height: 26, padding: 0 }}
              >
                <X size={13} />
              </button>
            </div>
          )}

          <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginLeft: 4 }}>
            <Volume2 size={14} style={{ color: 'var(--color-muted)' }} />
            <input
              type="range"
              min={0}
              max={1}
              step={0.05}
              value={volume}
              aria-label="全局音量"
              onChange={(e) => setVolume(Number(e.target.value))}
              style={{ width: 58, accentColor: 'var(--color-primary)' }}
            />
          </div>
        </div>
      )}
    </MediaCtx.Provider>
  )
}
