import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
  type ReactNode,
} from 'react'
import { Maximize2, Minimize2, PictureInPicture2, Video, X } from 'lucide-react'
import { useRegisterCommands, type ShellCommand as CommandItem } from '../commands'
import { claimMediaPlayback, onOtherMediaPlay, reportVoiceActive } from './mediaBus'

export type VideoPlatform = 'youtube' | 'bilibili'
export type VideoDisplayMode = 'inline' | 'mini' | 'expanded' | 'collapsed'

export interface VideoTrack {
  articleId: string
  platform: VideoPlatform
  videoId: string
  title: string
  feedTitle: string
  articleUrl?: string
  image?: string
}

export interface VideoSlotRegistration {
  articleId: string
  slotEl: HTMLElement
  scrollEl: HTMLElement | null
}

export interface VideoPlayerApi {
  track: VideoTrack | null
  mode: VideoDisplayMode
  /** True once the user has started playing, seeked, or explicitly popped out the video. */
  engaged: boolean
  /** True when the user explicitly clicked "小屏播放" while viewing VideoReader. */
  userPinnedMini: boolean
  /** Tracked from YouTube IFrame postMessage events (best-effort; Bilibili iframe doesn't emit state). */
  isPlaying: boolean
  /** True when Bilibili iframe is temporarily unloaded because podcast audio took over playback. */
  suspended: boolean
  /** Start timestamp used when (re)loading iframe (primarily for Bilibili seek). */
  startSec: number
  /** Incremented whenever Bilibili needs an iframe reload to seek. */
  reloadSeq: number
  /** Currently mounted VideoReader slot, if any. */
  slot: VideoSlotRegistration | null
  /** Shared ref to the single persistent iframe mounted in VideoFloatingDock. */
  iframeRef: MutableRefObject<HTMLIFrameElement | null>
  /** Called by VideoReader when a video article mounts. */
  attachInline: (track: VideoTrack) => void
  /** Explicitly play/switch to a video in the chosen mode. */
  playVideo: (track: VideoTrack, mode?: VideoDisplayMode, startAtSec?: number) => void
  /** Switch to floating mini screen on any page. */
  toMini: (fromUserClick?: boolean) => void
  /** Switch to large in-place theater overlay on the current page (never navigates away). */
  toExpanded: () => void
  /** Collapse floating player into a compact corner pill while keeping playback alive. */
  toCollapsed: () => void
  /** Dock back into the mounted VideoReader slot (if available), otherwise fall back to mini. */
  toInline: () => void
  /** Exit expanded theater overlay cleanly (back to inline if viewing its VideoReader and not pinned mini, else mini). */
  exitExpanded: () => void
  /** Seek the active video (or switch to targetTrack if different). */
  seekTo: (sec: number, targetTrack?: VideoTrack) => void
  /** Toggle play/pause for YouTube via postMessage. */
  togglePlay: () => void
  /** Pause video playback (YouTube via postMessage, Bilibili via clean iframe suspension). */
  pause: () => void
  /** Resume a paused/suspended video and pause any playing podcast. */
  resume: () => void
  /** Mark the active video as interacted with (so switching pages automatically continues in mini mode). */
  markEngaged: () => void
  /** Close and stop the video player. */
  close: () => void
  /** Register/unregister VideoReader's inline layout slot. */
  registerSlot: (reg: VideoSlotRegistration) => void
  unregisterSlot: (articleId: string, slotEl?: HTMLElement | null) => void
  /** Internal handlers wired to the persistent iframe. */
  _onIframeLoad: () => void
}

const VideoPlayerContext = createContext<VideoPlayerApi | null>(null)

export function useVideoPlayer(): VideoPlayerApi {
  const ctx = useContext(VideoPlayerContext)
  if (!ctx) throw new Error('useVideoPlayer must be used inside <VideoPlayerProvider>')
  return ctx
}

/**
 * Shell-level singleton video player controller.
 * Keeps a single iframe alive in VideoFloatingDock across all module switches and
 * inline <-> mini <-> expanded <-> collapsed transitions without reloading playback.
 */
export function VideoPlayerProvider({
  children,
  commandModule = 'rss',
}: {
  children: ReactNode
  /** Module the player's palette commands belong to (where videos are opened from). */
  commandModule?: string
}) {
  const [track, setTrack] = useState<VideoTrack | null>(null)
  const [mode, setMode] = useState<VideoDisplayMode>('inline')
  const [engaged, setEngaged] = useState(false)
  const [userPinnedMini, setUserPinnedMini] = useState(false)
  const [isPlaying, setIsPlaying] = useState(false)
  const [suspended, setSuspended] = useState(false)
  const [startSec, setStartSec] = useState(0)
  const [reloadSeq, setReloadSeq] = useState(0)
  const [slot, setSlot] = useState<VideoSlotRegistration | null>(null)

  const iframeRef = useRef<HTMLIFrameElement | null>(null)
  const trackRef = useRef<VideoTrack | null>(track)
  trackRef.current = track
  const modeRef = useRef<VideoDisplayMode>(mode)
  modeRef.current = mode
  const engagedRef = useRef(engaged)
  engagedRef.current = engaged
  const userPinnedMiniRef = useRef(userPinnedMini)
  userPinnedMiniRef.current = userPinnedMini
  const isPlayingRef = useRef(isPlaying)
  isPlayingRef.current = isPlaying

  useEffect(() => {
    reportVoiceActive('video', isPlaying)
    return () => reportVoiceActive('video', false)
  }, [isPlaying])
  const slotRef = useRef<VideoSlotRegistration | null>(slot)
  slotRef.current = slot

  const postYouTubeCommand = useCallback((func: string, args: unknown[] = []) => {
    const win = iframeRef.current?.contentWindow
    if (!win) return
    try {
      win.postMessage(JSON.stringify({ event: 'command', func, args }), '*')
    } catch {
      // ignore cross-origin transient failures
    }
  }, [])

  const sendYouTubeListening = useCallback(() => {
    const win = iframeRef.current?.contentWindow
    if (!win) return
    try {
      win.postMessage(JSON.stringify({ event: 'listening', id: 1, channel: 'widget' }), '*')
    } catch {
      // ignore
    }
  }, [])

  const _onIframeLoad = useCallback(() => {
    if (trackRef.current?.platform === 'youtube') {
      sendYouTubeListening()
      // YouTube sometimes initializes its message listener slightly after iframe onload.
      window.setTimeout(sendYouTubeListening, 350)
    }
  }, [sendYouTubeListening])

  // Listen to YouTube IFrame API state messages (playing / paused / buffering).
  useEffect(() => {
    const onMessage = (ev: MessageEvent) => {
      if (trackRef.current?.platform !== 'youtube') return
      if (typeof ev.origin === 'string' && !ev.origin.includes('youtube')) return
      let data: any = ev.data
      if (typeof data === 'string') {
        try {
          data = JSON.parse(data)
        } catch {
          return
        }
      }
      if (!data || typeof data !== 'object') return
      const state =
        data.event === 'onStateChange'
          ? data.info
          : data.event === 'infoDelivery' && data.info && typeof data.info.playerState === 'number'
            ? data.info.playerState
            : null
      if (typeof state === 'number') {
        if (state === 1 || state === 3) {
          claimMediaPlayback('video')
          setSuspended(false)
          setIsPlaying(true)
          setEngaged(true)
        } else if (state === 2 || state === 0) {
          setIsPlaying(false)
        }
      }
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
  }, [])

  // Detect clicks inside the iframe (works for both Bilibili and YouTube as a reliable fallback).
  useEffect(() => {
    const onBlur = () => {
      if (trackRef.current && iframeRef.current && document.activeElement === iframeRef.current) {
        setEngaged(true)
        claimMediaPlayback('video')
      }
    }
    window.addEventListener('blur', onBlur)
    return () => window.removeEventListener('blur', onBlur)
  }, [])

  // Pause/suspend video automatically when podcast audio starts playing.
  useEffect(() => {
    return onOtherMediaPlay('video', () => {
      const cur = trackRef.current
      if (!cur) return
      if (cur.platform === 'youtube') {
        postYouTubeCommand('pauseVideo')
        setIsPlaying(false)
      } else {
        // Bilibili iframe has no postMessage pause API; cleanly suspend iframe until user resumes.
        setSuspended(true)
        setIsPlaying(false)
      }
    })
  }, [postYouTubeCommand])

  const attachInline = useCallback((next: VideoTrack) => {
    const cur = trackRef.current
    if (!cur) {
      setTrack(next)
      setMode('inline')
      setEngaged(false)
      setUserPinnedMini(false)
      setIsPlaying(false)
      setSuspended(false)
      setStartSec(0)
      return
    }
    if (cur.articleId === next.articleId) {
      // Update metadata if title/image became available; auto-dock back inline if it wasn't explicitly pinned mini/expanded.
      setTrack((prev) => (prev && prev.articleId === next.articleId ? { ...prev, ...next } : prev))
      if (modeRef.current === 'mini' && !userPinnedMiniRef.current) {
        setMode('inline')
      }
      return
    }
    // Different video opened in VideoReader:
    // If current video is floating (engaged & not inline), keep it floating so we don't interrupt playback.
    if (engagedRef.current && modeRef.current !== 'inline') {
      return
    }
    setTrack(next)
    setMode('inline')
    setEngaged(false)
    setUserPinnedMini(false)
    setIsPlaying(false)
    setSuspended(false)
    setStartSec(0)
  }, [])

  const playVideo = useCallback((next: VideoTrack, targetMode: VideoDisplayMode = 'inline', startAtSec = 0) => {
    claimMediaPlayback('video')
    const cur = trackRef.current
    const sameVideo = cur && cur.platform === next.platform && cur.videoId === next.videoId
    setTrack(next)
    setMode(targetMode)
    setEngaged(true)
    setSuspended(false)
    setUserPinnedMini(targetMode === 'mini')
    if (!sameVideo) {
      setIsPlaying(false)
      setStartSec(Math.max(0, Math.floor(startAtSec)))
      setReloadSeq((n) => n + 1)
    } else if (startAtSec > 0) {
      if (next.platform === 'youtube') {
        postYouTubeCommand('seekTo', [startAtSec, true])
        postYouTubeCommand('playVideo')
      } else {
        setStartSec(Math.max(0, Math.floor(startAtSec)))
        setReloadSeq((n) => n + 1)
      }
    }
  }, [postYouTubeCommand])

  const toMini = useCallback((fromUserClick = true) => {
    if (!trackRef.current) return
    setEngaged(true)
    if (fromUserClick) setUserPinnedMini(true)
    setMode('mini')
  }, [])

  const toExpanded = useCallback(() => {
    if (!trackRef.current) return
    setEngaged(true)
    setMode('expanded')
  }, [])

  const toCollapsed = useCallback(() => {
    if (!trackRef.current) return
    setEngaged(true)
    setMode('collapsed')
  }, [])

  const toInline = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    setUserPinnedMini(false)
    if (slotRef.current && slotRef.current.articleId === cur.articleId) {
      setMode('inline')
    } else {
      setMode('mini')
    }
  }, [])

  const exitExpanded = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    if (slotRef.current && slotRef.current.articleId === cur.articleId && !userPinnedMiniRef.current) {
      setMode('inline')
    } else {
      setMode('mini')
    }
  }, [])

  const seekTo = useCallback(
    (sec: number, targetTrack?: VideoTrack) => {
      const target = Math.max(0, Math.floor(sec))
      const cur = trackRef.current
      if (targetTrack && (!cur || cur.articleId !== targetTrack.articleId)) {
        playVideo(targetTrack, 'inline', target)
        return
      }
      if (!cur) return
      claimMediaPlayback('video')
      setEngaged(true)
      setSuspended(false)
      if (cur.platform === 'youtube') {
        postYouTubeCommand('seekTo', [target, true])
        postYouTubeCommand('playVideo')
      } else {
        setStartSec(target)
        setReloadSeq((n) => n + 1)
      }
    },
    [playVideo, postYouTubeCommand],
  )

  const pause = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    if (cur.platform === 'youtube') {
      postYouTubeCommand('pauseVideo')
      setIsPlaying(false)
    } else {
      setSuspended(true)
      setIsPlaying(false)
    }
  }, [postYouTubeCommand])

  const resume = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    claimMediaPlayback('video')
    setEngaged(true)
    setSuspended(false)
    if (cur.platform === 'youtube') {
      postYouTubeCommand('playVideo')
      setIsPlaying(true)
    } else {
      setReloadSeq((n) => n + 1)
    }
  }, [postYouTubeCommand])

  const togglePlay = useCallback(() => {
    const cur = trackRef.current
    if (!cur) return
    if (cur.platform === 'youtube') {
      setEngaged(true)
      if (isPlayingRef.current) {
        postYouTubeCommand('pauseVideo')
        setIsPlaying(false)
      } else {
        claimMediaPlayback('video')
        postYouTubeCommand('playVideo')
        setIsPlaying(true)
      }
    } else {
      resume()
    }
  }, [postYouTubeCommand, resume])

  const markEngaged = useCallback(() => {
    setEngaged(true)
  }, [])

  const close = useCallback(() => {
    setTrack(null)
    setMode('inline')
    setEngaged(false)
    setUserPinnedMini(false)
    setIsPlaying(false)
    setSuspended(false)
    setStartSec(0)
  }, [])

  const registerSlot = useCallback((reg: VideoSlotRegistration) => {
    setSlot(reg)
    // If the user returned to this video's VideoReader after auto-minimizing on page switch, dock back inline.
    if (
      trackRef.current?.articleId === reg.articleId &&
      modeRef.current === 'mini' &&
      !userPinnedMiniRef.current
    ) {
      setMode('inline')
    }
  }, [])

  const unregisterSlot = useCallback((articleId: string, slotEl?: HTMLElement | null) => {
    setSlot((prev) => {
      if (!prev || prev.articleId !== articleId) return prev
      if (slotEl && prev.slotEl !== slotEl) return prev
      return null
    })
    if (trackRef.current?.articleId === articleId && modeRef.current === 'inline') {
      if (engagedRef.current || isPlayingRef.current) {
        // Seamlessly keep playing in bottom-right mini screen when leaving RSS / VideoReader!
        setMode('mini')
      } else {
        // User never played or pinned the video; don't clutter other pages with an idle box.
        setTrack(null)
        setStartSec(0)
      }
    }
  }, [])

  const commands = useMemo<CommandItem[]>(() => {
    if (!track) return []
    const items: CommandItem[] = []
    if (mode !== 'expanded') {
      items.push({
        id: 'video.expand',
        category: '视频播放',
        title: '视频：当前页放大播放',
        sub: track.title,
        icon: Maximize2,
        module: commandModule,
        run: toExpanded,
      })
    } else {
      items.push({
        id: 'video.mini',
        category: '视频播放',
        title: '视频：切换为小屏播放',
        sub: track.title,
        icon: Minimize2,
        module: commandModule,
        run: () => toMini(true),
      })
    }
    if (mode === 'inline') {
      items.push({
        id: 'video.pip',
        category: '视频播放',
        title: '视频：悬浮小屏播放',
        sub: track.title,
        icon: PictureInPicture2,
        module: commandModule,
        run: () => toMini(true),
      })
    }
    items.push({
      id: 'video.close',
      category: '视频播放',
      title: '视频：关闭播放器',
      sub: track.title,
      icon: X,
      module: commandModule,
      run: close,
    })
    return items
  }, [track, mode, toExpanded, toMini, close, commandModule])

  useRegisterCommands('video-player', commands)

  const value = useMemo<VideoPlayerApi>(
    () => ({
      track,
      mode,
      engaged,
      userPinnedMini,
      isPlaying,
      suspended,
      startSec,
      reloadSeq,
      slot,
      iframeRef,
      attachInline,
      playVideo,
      toMini,
      toExpanded,
      toCollapsed,
      toInline,
      exitExpanded,
      seekTo,
      togglePlay,
      pause,
      resume,
      markEngaged,
      close,
      registerSlot,
      unregisterSlot,
      _onIframeLoad,
    }),
    [
      track,
      mode,
      engaged,
      userPinnedMini,
      isPlaying,
      suspended,
      startSec,
      reloadSeq,
      slot,
      attachInline,
      playVideo,
      toMini,
      toExpanded,
      toCollapsed,
      toInline,
      exitExpanded,
      seekTo,
      togglePlay,
      pause,
      resume,
      markEngaged,
      close,
      registerSlot,
      unregisterSlot,
      _onIframeLoad,
    ],
  )

  return <VideoPlayerContext.Provider value={value}>{children}</VideoPlayerContext.Provider>
}

export { Video }
