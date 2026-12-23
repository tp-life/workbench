import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowDownToLine,
  Bookmark,
  BookmarkCheck,
  ChevronUp,
  ExternalLink,
  GripHorizontal,
  Maximize2,
  Minimize2,
  Minus,
  NotebookPen,
  Pause,
  Play,
  Video,
  X,
} from 'lucide-react'
import { useEscape } from '@workbench/ui'
import { openArticleSource } from './audio'
import { DockCollectButton, useDockLater } from './docks'
import { useVideoPlayer } from './video'

interface DragPos {
  x: number
  y: number
}

function MiniThumb({ image, playing }: { image?: string; playing?: boolean }) {
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [image])
  return (
    <div className="relative flex h-6 w-6 shrink-0 items-center justify-center overflow-hidden rounded-full border border-hairline-soft bg-primary-soft text-primary">
      {image && !broken ? (
        <img src={image} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover" onError={() => setBroken(true)} />
      ) : (
        <Video className="h-3 w-3" strokeWidth={2} />
      )}
      {playing && (
        <span
          aria-hidden
          className="ui-live-dot absolute bottom-0 right-0 h-2 w-2 rounded-full bg-primary text-primary ring-2 ring-canvas"
        />
      )}
    </div>
  )
}

/**
 * Shell-level persistent video player host.
 * Mounts ONE single <iframe> across inline (inside VideoReader), floating mini screen (across all pages),
 * large in-place expanded theater overlay (never navigates away), and collapsed corner pill, so playback
 * never reloads or stutters when switching pages or resizing.
 */
export default function VideoDock() {
  const {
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
    toMini,
    toExpanded,
    toCollapsed,
    toInline,
    exitExpanded,
    togglePlay,
    resume,
    close,
    _onIframeLoad,
  } = useVideoPlayer()
  const { isLater, toggleLater, enabled: laterEnabled } = useDockLater()

  const shellRef = useRef<HTMLDivElement | null>(null)
  const inlineAppliedRef = useRef(false)
  const [scrollAutoMini, setScrollAutoMini] = useState(false)
  const scrollAutoMiniRef = useRef(false)
  scrollAutoMiniRef.current = scrollAutoMini

  const [dragPos, setDragPos] = useState<DragPos | null>(null)
  const [dragging, setDragging] = useState(false)
  const dragStateRef = useRef<{ startX: number; startY: number; origX: number; origY: number; moved: boolean } | null>(null)

  const hasMatchingSlot = Boolean(track && slot && slot.articleId === track.articleId)

  // Reset scrollAutoMini whenever track or mode changes away from inline.
  useEffect(() => {
    if (mode !== 'inline' || !hasMatchingSlot) {
      setScrollAutoMini(false)
    }
  }, [mode, hasMatchingSlot, track?.articleId])

  // Reset custom drag position when switching to a brand new video or closing.
  useEffect(() => {
    if (!track) setDragPos(null)
  }, [track])

  const effectiveMode = useMemo(() => {
    if (!track) return 'inline' as const
    if (mode === 'inline') {
      if (!hasMatchingSlot) return 'mini' as const
      if (scrollAutoMini) return 'mini' as const
      return 'inline' as const
    }
    return mode
  }, [track, mode, hasMatchingSlot, scrollAutoMini])

  // Escape shrinks expanded theater overlay back to mini/inline without stopping playback.
  useEscape(effectiveMode === 'expanded', exitExpanded)

  // Sync the single persistent container's geometry directly to VideoReader's slot in inline mode.
  useLayoutEffect(() => {
    const el = shellRef.current
    if (!el) return

    const clearInlineStyles = () => {
      if (!inlineAppliedRef.current) return
      inlineAppliedRef.current = false
      el.style.top = ''
      el.style.left = ''
      el.style.right = ''
      el.style.bottom = ''
      el.style.width = ''
      el.style.height = ''
      el.style.clipPath = ''
      el.style.visibility = ''
    }

    if (!track || mode !== 'inline' || !hasMatchingSlot || !slot) {
      clearInlineStyles()
      return
    }

    let rafId = 0
    const syncGeometry = () => {
      rafId = 0
      const target = shellRef.current
      if (!target || !slot.slotEl.isConnected) return
      const r = slot.slotEl.getBoundingClientRect()
      const sr = slot.scrollEl?.getBoundingClientRect()

      // When user scrolled past the video while watching, auto-float into bottom-right mini screen.
      if (sr && engaged) {
        if (!scrollAutoMiniRef.current && r.width > 0 && r.bottom <= sr.top + 44) {
          setScrollAutoMini(true)
          clearInlineStyles()
          return
        }
        if (scrollAutoMiniRef.current && r.bottom > sr.top + 88) {
          setScrollAutoMini(false)
        }
      }

      if (scrollAutoMiniRef.current) {
        clearInlineStyles()
        return
      }

      inlineAppliedRef.current = true
      if (r.width < 10 || r.height < 10) {
        target.style.visibility = 'hidden'
        return
      }

      target.style.visibility = 'visible'
      target.style.top = `${r.top}px`
      target.style.left = `${r.left}px`
      target.style.right = 'auto'
      target.style.bottom = 'auto'
      target.style.width = `${r.width}px`
      target.style.height = `${r.height}px`

      if (sr) {
        const topClip = Math.max(0, sr.top - r.top)
        const rightClip = Math.max(0, r.right - sr.right)
        const bottomClip = Math.max(0, r.bottom - sr.bottom)
        const leftClip = Math.max(0, sr.left - r.left)
        if (topClip > 0 || rightClip > 0 || bottomClip > 0 || leftClip > 0) {
          target.style.clipPath = `inset(${topClip}px ${rightClip}px ${bottomClip}px ${leftClip}px round 0.75rem)`
        } else {
          target.style.clipPath = ''
        }
      } else {
        target.style.clipPath = ''
      }
    }

    const schedule = () => {
      if (!rafId) rafId = window.requestAnimationFrame(syncGeometry)
    }

    syncGeometry()
    const ro = new ResizeObserver(schedule)
    ro.observe(slot.slotEl)
    if (slot.scrollEl) {
      ro.observe(slot.scrollEl)
      slot.scrollEl.addEventListener('scroll', schedule, { passive: true })
    }
    window.addEventListener('resize', schedule, { passive: true })

    return () => {
      if (rafId) window.cancelAnimationFrame(rafId)
      ro.disconnect()
      if (slot.scrollEl) slot.scrollEl.removeEventListener('scroll', schedule)
      window.removeEventListener('resize', schedule)
      clearInlineStyles()
    }
  }, [track, mode, hasMatchingSlot, slot, engaged, scrollAutoMini])

  // Keep dragged mini window inside the viewport when the window resizes.
  useEffect(() => {
    if (!dragPos) return
    const clamp = () => {
      const el = shellRef.current
      const w = el?.offsetWidth || 384
      const h = el?.offsetHeight || 256
      setDragPos((p) => {
        if (!p) return null
        const nx = Math.max(12, Math.min(window.innerWidth - w - 12, p.x))
        const ny = Math.max(12, Math.min(window.innerHeight - h - 12, p.y))
        return nx === p.x && ny === p.y ? p : { x: nx, y: ny }
      })
    }
    window.addEventListener('resize', clamp, { passive: true })
    return () => window.removeEventListener('resize', clamp)
  }, [dragPos])

  // Publish --video-dock-h so bottom-right toasts stack cleanly above the docked mini/pill player.
  useEffect(() => {
    const dockedInCorner = Boolean(track) && ((effectiveMode === 'mini' && !dragPos) || effectiveMode === 'collapsed')
    const el = shellRef.current
    if (!dockedInCorner || !el) {
      document.documentElement.style.setProperty('--video-dock-h', '0px')
      return
    }
    const sync = () => {
      const h = Math.ceil(el.getBoundingClientRect().height)
      document.documentElement.style.setProperty('--video-dock-h', h > 0 ? `${h + 10}px` : '0px')
    }
    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => {
      ro.disconnect()
      document.documentElement.style.setProperty('--video-dock-h', '0px')
    }
  }, [track, effectiveMode, dragPos])

  const startDrag = useCallback(
    (e: React.PointerEvent) => {
      if (effectiveMode !== 'mini') return
      if ((e.target as HTMLElement).closest('button, a')) return
      const el = shellRef.current
      if (!el) return
      const rect = el.getBoundingClientRect()
      dragStateRef.current = {
        startX: e.clientX,
        startY: e.clientY,
        origX: rect.left,
        origY: rect.top,
        moved: false,
      }
      setDragging(true)

      const onMove = (ev: PointerEvent) => {
        const st = dragStateRef.current
        if (!st) return
        const dx = ev.clientX - st.startX
        const dy = ev.clientY - st.startY
        if (!st.moved && Math.abs(dx) < 3 && Math.abs(dy) < 3) return
        st.moved = true
        const w = el.offsetWidth || 384
        const h = el.offsetHeight || 256
        const nx = Math.max(12, Math.min(window.innerWidth - w - 12, st.origX + dx))
        const ny = Math.max(12, Math.min(window.innerHeight - h - 12, st.origY + dy))
        setDragPos({ x: nx, y: ny })
      }

      const onUp = () => {
        dragStateRef.current = null
        setDragging(false)
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onUp)
      }

      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onUp)
    },
    [effectiveMode],
  )

  const embedUrl = useMemo(() => {
    if (!track) return ''
    if (track.platform === 'youtube') {
      const origin = typeof window !== 'undefined' ? window.location.origin : ''
      const params = new URLSearchParams({
        enablejsapi: '1',
        rel: '0',
        start: String(Math.max(0, Math.floor(startSec))),
      })
      if (origin && origin !== 'null') params.set('origin', origin)
      return `https://www.youtube-nocookie.com/embed/${encodeURIComponent(track.videoId)}?${params.toString()}`
    }
    return `https://player.bilibili.com/player.html?bvid=${encodeURIComponent(track.videoId)}&high_quality=1&danmaku=0&t=${Math.max(0, Math.floor(startSec))}`
  }, [track, startSec])

  if (!track || !embedUrl) return null

  const iframeKey = track.platform === 'youtube' ? `youtube:${track.videoId}` : `bilibili:${track.videoId}:${reloadSeq}`
  const isInline = effectiveMode === 'inline'
  const isMini = effectiveMode === 'mini'
  const isExpanded = effectiveMode === 'expanded'
  const isCollapsed = effectiveMode === 'collapsed'
  const inLater = isLater(track.articleId)

  const jumpToVideoNotes = () => {
    toInline()
    openArticleSource(track.articleId)
  }

  const wrapperClass = isInline
    ? 'fixed z-[15] overflow-hidden rounded-xl border border-hairline bg-black shadow-sm'
    : isExpanded
      ? 'fixed left-1/2 top-1/2 z-[73] flex w-[min(94vw,1120px)] max-h-[92dvh] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl'
      : isCollapsed
        ? 'ui-glass-menu fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+var(--corner-dock-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[64] flex h-10 max-w-[300px] items-center gap-2 overflow-hidden rounded-full border border-hairline pl-2 pr-1.5 shadow-xl sm:right-[calc(var(--right-dock-w,0px)+1rem)]'
        : dragPos
          ? 'ui-glass-menu fixed z-[64] flex w-[min(392px,calc(100vw-1.5rem))] flex-col overflow-hidden rounded-xl border border-hairline bg-canvas shadow-2xl'
          : 'ui-glass-menu fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+var(--corner-dock-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[64] flex w-[min(392px,calc(100vw-1.5rem))] flex-col overflow-hidden rounded-xl border border-hairline bg-canvas shadow-2xl sm:right-[calc(var(--right-dock-w,0px)+1rem)]'

  const wrapperStyle = isMini && dragPos ? { left: `${dragPos.x}px`, top: `${dragPos.y}px` } : undefined

  const videoBoxClass = isInline
    ? 'relative h-full w-full bg-black'
    : isCollapsed
      ? 'pointer-events-none h-0 w-0 overflow-hidden opacity-0'
      : isExpanded
        ? 'relative mx-auto aspect-video w-full max-h-[calc(92dvh-2.75rem)] bg-black'
        : 'relative aspect-video w-full bg-black'

  return (
    <>
      {isExpanded && (
        <div
          aria-hidden
          onMouseDown={exitExpanded}
          className="fixed inset-0 z-[72] bg-black/70 backdrop-blur-[2px]"
        />
      )}

      <div
        ref={shellRef}
        role={isExpanded ? 'dialog' : isMini || isCollapsed ? 'region' : undefined}
        aria-modal={isExpanded || undefined}
        aria-label={isInline ? undefined : `视频播放器：${track.title}`}
        className={wrapperClass}
        style={wrapperStyle}
      >
        {/* Mini floating header bar (draggable; expand enlarges in-place without navigating) */}
        {isMini && (
          <div
            onPointerDown={startDrag}
            onDoubleClick={() => setDragPos(null)}
            title="拖动调整位置，双击回到右下角"
            className={`flex h-9 shrink-0 select-none items-center gap-1.5 border-b border-hairline bg-canvas/95 px-2.5 ${dragging ? 'cursor-grabbing' : 'cursor-grab'}`}
          >
            <GripHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${isPlaying ? 'ui-live-dot bg-primary' : 'bg-muted-soft'}`} />
            <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-ink" title={track.title}>
              {track.title}
            </span>
            <div className="flex shrink-0 items-center gap-0.5">
              {laterEnabled && (
                <button
                  type="button"
                  onClick={() => void toggleLater(track.articleId, '稍后播放')}
                  title={inLater ? '已在稍后查看（点击移出）' : '加入稍后播放（多端同步）'}
                  aria-label={inLater ? '移出稍后查看' : '加入稍后播放'}
                  className={`ui-icon-btn h-6 w-6 ${inLater ? '!text-primary' : ''}`}
                >
                  {inLater ? <BookmarkCheck className="h-3.5 w-3.5" /> : <Bookmark className="h-3.5 w-3.5" />}
                </button>
              )}
              <DockCollectButton articleId={track.articleId} className="ui-icon-btn h-6 w-6" />
              {hasMatchingSlot && userPinnedMini && (
                <button
                  type="button"
                  onClick={toInline}
                  title="恢复到页面内播放"
                  aria-label="恢复到页面内播放"
                  className="ui-icon-btn h-6 w-6"
                >
                  <ArrowDownToLine className="h-3.5 w-3.5" />
                </button>
              )}
              <button
                type="button"
                onClick={toExpanded}
                title="放大播放（当前页弹窗，不跳转页面）"
                aria-label="放大播放"
                className="ui-icon-btn h-6 w-6 hover:!text-primary"
              >
                <Maximize2 className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={toCollapsed}
                title="收起为迷你胶囊"
                aria-label="收起为迷你胶囊"
                className="ui-icon-btn h-6 w-6"
              >
                <Minus className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={close}
                title="关闭视频"
                aria-label="关闭视频"
                className="ui-icon-btn h-6 w-6 hover:!text-tone-error"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}

        {/* Expanded in-place theater overlay header bar */}
        {isExpanded && (
          <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-hairline bg-canvas px-4">
            <div className="flex min-w-0 items-center gap-2">
              <Video className="h-4 w-4 shrink-0 text-primary" />
              <span className="truncate text-[13.5px] font-semibold text-ink" title={track.title}>
                {track.title}
              </span>
              {track.feedTitle && (
                <span className="hidden shrink-0 rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted sm:inline-block">
                  {track.feedTitle}
                </span>
              )}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {laterEnabled && (
                <button
                  type="button"
                  onClick={() => void toggleLater(track.articleId, '稍后播放')}
                  title={inLater ? '已在稍后查看（点击移出）' : '加入稍后播放（多端同步）'}
                  aria-label={inLater ? '移出稍后查看' : '加入稍后播放'}
                  className={`ui-btn ui-btn-sm h-7 gap-1 px-2 text-[12px] ${inLater ? 'border-primary/40 bg-primary-soft text-primary-ink' : ''}`}
                >
                  {inLater ? <BookmarkCheck className="h-3.5 w-3.5" /> : <Bookmark className="h-3.5 w-3.5" />}
                  <span className="hidden sm:inline">{inLater ? '已加稍后' : '稍后播放'}</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => toMini(true)}
                title="切换为小屏播放"
                aria-label="切换为小屏播放"
                className="ui-btn ui-btn-sm h-7 gap-1 px-2 text-[12px]"
              >
                <Minimize2 className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">小屏播放</span>
              </button>
              {hasMatchingSlot ? (
                <button
                  type="button"
                  onClick={toInline}
                  title="还原到阅读页内嵌播放"
                  aria-label="还原内嵌"
                  className="ui-icon-btn h-7 w-7"
                >
                  <ArrowDownToLine className="h-3.5 w-3.5" />
                </button>
              ) : (
                <button
                  type="button"
                  onClick={jumpToVideoNotes}
                  title="前往阅读页查看 AI 摘要与字幕"
                  aria-label="前往阅读页查看字幕与笔记"
                  className="ui-icon-btn h-7 w-7"
                >
                  <NotebookPen className="h-3.5 w-3.5" />
                </button>
              )}
              {track.articleUrl && (
                <a
                  href={track.articleUrl}
                  target="_blank"
                  rel="noreferrer"
                  title="在原站打开"
                  aria-label="在原站打开"
                  className="ui-icon-btn h-7 w-7"
                >
                  <ExternalLink className="h-3.5 w-3.5" />
                </a>
              )}
              <button
                type="button"
                onClick={close}
                title="关闭视频"
                aria-label="关闭视频"
                className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>
        )}

        {/* Collapsed corner pill (keeps iframe alive underneath so audio continues uninterrupted) */}
        {isCollapsed && (
          <>
            <button
              type="button"
              onClick={() => toMini(true)}
              title={`${track.title} — 点击展开小屏播放`}
              className="flex min-w-0 flex-1 items-center gap-2 text-left"
            >
              <MiniThumb image={track.image} playing={isPlaying} />
              <span className="truncate text-[12.5px] font-medium text-ink hover:text-primary">{track.title}</span>
            </button>
            {track.platform === 'youtube' && (
              <button
                type="button"
                onClick={togglePlay}
                title={isPlaying ? '暂停' : '播放'}
                aria-label={isPlaying ? '暂停' : '播放'}
                className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
              >
                {isPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
              </button>
            )}
            <button
              type="button"
              onClick={() => toMini(true)}
              title="展开小屏"
              aria-label="展开小屏"
              className="ui-icon-btn h-7 w-7 shrink-0"
            >
              <ChevronUp className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={toExpanded}
              title="放大播放"
              aria-label="放大播放"
              className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-primary"
            >
              <Maximize2 className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={close}
              title="关闭视频"
              aria-label="关闭视频"
              className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </>
        )}

        {/* Persistent single iframe container — never unmounts between inline/mini/expanded/collapsed */}
        <div className={videoBoxClass}>
          {suspended ? (
            <div className="relative flex h-full w-full flex-col items-center justify-center gap-2.5 overflow-hidden bg-black/95 p-4 text-center text-white">
              {track.image && (
                <img
                  src={track.image}
                  alt=""
                  referrerPolicy="no-referrer"
                  className="pointer-events-none absolute inset-0 h-full w-full object-cover opacity-30 blur-[2px]"
                />
              )}
              <div className="relative z-10 flex flex-col items-center gap-2">
                <div className="text-[12.5px] font-medium text-white/90">播客播放中，视频已自动暂停</div>
                <button type="button" onClick={resume} className="ui-btn ui-btn-primary ui-btn-sm">
                  <Play className="h-3.5 w-3.5" /> 继续播放视频
                </button>
              </div>
            </div>
          ) : (
            <iframe
              ref={iframeRef}
              key={iframeKey}
              src={embedUrl}
              onLoad={_onIframeLoad}
              className={`h-full w-full border-0 ${dragging ? 'pointer-events-none' : ''}`}
              allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture"
              allowFullScreen
            />
          )}
        </div>
      </div>
    </>
  )
}
