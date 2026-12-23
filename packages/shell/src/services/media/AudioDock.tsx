import {
  AlertCircle,
  Bookmark,
  BookmarkCheck,
  ChevronUp,
  CloudRain,
  Loader2,
  Minus,
  Pause,
  Play,
  RotateCcw,
  RotateCw,
  Volume2,
  Waves,
  X,
} from 'lucide-react'
import { usePresence } from '@workbench/ui'
import { canOpenAudioTrackSource, formatAudioTime, openAudioTrackSource, useAudioPlayer, useAudioProgress } from './audio'
import { CoverThumb, ProgressScrubber, VolumeControl } from './audioParts'
import { DockCollectButton, useDockLater } from './docks'

function FloatingCardProgress() {
  const { seek } = useAudioPlayer()
  const { currentTime, duration, buffered } = useAudioProgress()
  return <ProgressScrubber currentTime={currentTime} duration={duration} buffered={buffered} onSeek={seek} compact />
}

function PillProgressLine() {
  const { currentTime, duration } = useAudioProgress()
  const pct = duration > 0 ? Math.min(100, Math.max(0, (currentTime / duration) * 100)) : 0
  return (
    <span aria-hidden className="pointer-events-none absolute inset-x-3 bottom-0 h-[2px] overflow-hidden rounded-full bg-hairline-soft">
      <span className="block h-full bg-primary transition-[width] duration-150" style={{ width: `${pct}%` }} />
    </span>
  )
}

function FloatingSubtitle({ feedTitle, synthetic }: { feedTitle: string; synthetic?: boolean }) {
  const { currentTime, duration } = useAudioProgress()
  return (
    <div className="mt-0.5 flex items-center gap-1.5 text-[11.5px] text-muted">
      <span className="truncate">{feedTitle}</span>
      {!synthetic && (
        <>
          <span className="shrink-0 text-hairline-strong">·</span>
          <span className="shrink-0 font-mono tabular-nums">
            {formatAudioTime(currentTime)}
            {duration > 0 ? ` / ${formatAudioTime(duration)}` : ''}
          </span>
        </>
      )}
    </div>
  )
}

function AmbientSoundscapeStrip({ standalone }: { standalone?: boolean }) {
  const {
    ambientTrack,
    ambientPlaying,
    ambientVolume,
    autoDuck,
    ducked,
    toggleAmbient,
    stopAmbient,
    setAmbientVolume,
    setAutoDuck,
  } = useAudioPlayer()

  if (!ambientTrack) return null
  const Icon = ambientTrack.synthPreset === 'waves' ? Waves : CloudRain

  return (
    <div
      className={
        standalone
          ? 'flex flex-col gap-2'
          : 'mt-2.5 border-t border-hairline-soft pt-2.5'
      }
    >
      <div className="flex items-center gap-2">
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary-soft text-primary">
          <Icon className="h-3.5 w-3.5" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span className="truncate text-[12px] font-medium text-ink">{ambientTrack.title}</span>
            {ducked && (
              <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 py-px font-mono text-[10px] font-medium text-primary-ink">
                闪避 28%
              </span>
            )}
          </div>
          <div className="truncate text-[11px] text-muted">
            {ambientTrack.subtitle || '环境白噪音轨'}
            {autoDuck ? (ducked ? ' · 主音轨发言中已自动压低' : ' · 自动闪避已开启') : ' · 固定音量'}
          </div>
        </div>
        <button
          type="button"
          onClick={() => setAutoDuck(!autoDuck)}
          title={autoDuck ? '点击关闭自动闪避（播客/听书时不再压低环境音）' : '点击开启自动闪避（播客/听书时自动压低至 28%）'}
          className={`rounded-md border px-1.5 py-0.5 text-[10.5px] font-medium transition-colors ${
            autoDuck ? 'border-primary/35 bg-primary-soft/65 text-primary-ink' : 'border-hairline text-muted hover:text-ink'
          }`}
        >
          闪避
        </button>
        <button
          type="button"
          onClick={toggleAmbient}
          title={ambientPlaying ? '暂停环境音' : '继续环境音'}
          aria-label={ambientPlaying ? '暂停环境音' : '继续环境音'}
          className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
        >
          {ambientPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5 translate-x-[0.5px]" />}
        </button>
        <button
          type="button"
          onClick={stopAmbient}
          title="关闭环境音"
          aria-label="关闭环境音"
          className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      <div className="flex items-center gap-2 pl-9">
        <Volume2 className="h-3 w-3 shrink-0 text-muted-soft" />
        <input
          type="range"
          aria-label="环境音音量"
          min={0}
          max={1}
          step={0.05}
          value={ambientVolume}
          onChange={(e) => setAmbientVolume(Number(e.target.value))}
          className="h-1 flex-1 cursor-pointer accent-[var(--color-primary)]"
        />
        <span className="w-8 text-right font-mono text-[10.5px] tabular-nums text-muted">
          {Math.round(ambientVolume * 100)}%
        </span>
      </div>
    </div>
  )
}

/**
 * Global bottom-right floating multi-track player (main stream + ambient soundscape).
 * Automatically hides the main card while the user is looking directly at the same episode's inline card,
 * while keeping ambient soundscape controls accessible whenever white noise is active.
 */
export default function AudioDock() {
  const {
    track,
    status,
    error,
    playbackRate,
    volume,
    muted,
    collapsed,
    inlineVisible,
    ambientTrack,
    ambientPlaying,
    ducked,
    toggle,
    skip,
    cycleRate,
    setVolume,
    toggleMute,
    setCollapsed,
    retry,
    close,
    toggleAmbient,
    stopAmbient,
  } = useAudioPlayer()
  const { isLater, toggleLater, enabled: laterEnabled } = useDockLater()

  const showMain = Boolean(track) && !inlineVisible
  const showAmbient = Boolean(ambientTrack)
  const visible = showMain || showAmbient
  const presence = usePresence(visible, 150)

  if (!presence.mounted || (!showMain && !showAmbient)) return null

  // Standalone ambient floating card when no main track is docked.
  if (!showMain && ambientTrack) {
    if (collapsed) {
      const Icon = ambientTrack.synthPreset === 'waves' ? Waves : CloudRain
      return (
        <div
          data-state={presence.state}
          className="ui-pop ui-glass-menu pointer-events-auto relative flex h-10 max-w-[268px] items-center gap-2 overflow-hidden rounded-full border border-hairline pl-2.5 pr-1.5 shadow-xl"
        >
          <Icon className="h-3.5 w-3.5 shrink-0 text-primary" />
          <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-ink">
            {ambientTrack.title}
            {ducked ? ' · 28%' : ''}
          </span>
          <button
            type="button"
            onClick={toggleAmbient}
            title={ambientPlaying ? '暂停环境音' : '继续环境音'}
            aria-label={ambientPlaying ? '暂停环境音' : '继续环境音'}
            className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
          >
            {ambientPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
          </button>
          <button
            type="button"
            onClick={() => setCollapsed(false)}
            title="展开控制面板"
            aria-label="展开控制面板"
            className="ui-icon-btn h-7 w-7 shrink-0"
          >
            <ChevronUp className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={stopAmbient}
            title="关闭环境音"
            aria-label="关闭环境音"
            className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )
    }

    return (
      <section
        aria-label="后台环境白噪音播放器"
        data-state={presence.state}
        className="ui-pop ui-glass-menu pointer-events-auto w-[332px] max-w-[calc(100vw-2rem)] rounded-xl border border-hairline p-3 shadow-xl"
      >
        <div className="mb-1 flex items-center justify-between">
          <span className="ui-eyebrow">环境音轨</span>
          <button
            type="button"
            onClick={() => setCollapsed(true)}
            title="折叠为迷你胶囊"
            aria-label="折叠环境音面板"
            className="ui-icon-btn h-6 w-6"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
        </div>
        <AmbientSoundscapeStrip standalone />
      </section>
    )
  }

  if (!track) return null

  const playing = status === 'playing'
  const loading = status === 'loading'
  const hasError = status === 'error'
  const isRssEpisode = !track.generic
  const inLater = isRssEpisode ? isLater(track.articleId) : false
  const canOpen = canOpenAudioTrackSource(track)
  const jumpToSource = () => openAudioTrackSource(track)

  if (collapsed) {
    return (
      <div
        data-state={presence.state}
        className="ui-pop ui-glass-menu pointer-events-auto relative flex h-10 max-w-[280px] items-center gap-2 overflow-hidden rounded-full border border-hairline pl-2 pr-1.5 shadow-xl"
      >
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? `${track.title} — 点击回到来源` : track.title}
          className="flex min-w-0 flex-1 items-center gap-2 text-left disabled:cursor-default"
        >
          <CoverThumb image={track.image} playing={playing} size="sm" />
          <span className={`truncate text-[12.5px] font-medium text-ink ${canOpen ? 'hover:text-primary' : ''}`}>
            {track.title}
          </span>
        </button>
        {ambientTrack && (
          <span
            title={`环境音轨：${ambientTrack.title}${ducked ? '（自动闪避 28%）' : ''}`}
            className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary-soft text-primary"
          >
            <CloudRain className="h-3 w-3" />
          </span>
        )}
        <button
          type="button"
          onClick={toggle}
          title={playing ? '暂停' : '播放'}
          aria-label={playing ? '暂停' : '播放'}
          className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
        >
          {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : playing ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
        </button>
        <button
          type="button"
          onClick={() => setCollapsed(false)}
          title="展开播放器"
          aria-label="展开播放器"
          className="ui-icon-btn h-7 w-7 shrink-0"
        >
          <ChevronUp className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          onClick={close}
          title="关闭主音轨"
          aria-label="关闭播放器"
          className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
        >
          <X className="h-3.5 w-3.5" />
        </button>
        {!track.synthPreset && <PillProgressLine />}
      </div>
    )
  }

  return (
    <section
      aria-label="后台媒体播放器"
      data-state={presence.state}
      className="ui-pop ui-glass-menu pointer-events-auto w-[332px] max-w-[calc(100vw-2rem)] rounded-xl border border-hairline p-3 shadow-xl"
    >
      <div className="flex items-start gap-2.5">
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? '回到当前音频来源' : track.title}
          className="shrink-0 transition-transform active:scale-[0.95] disabled:cursor-default"
        >
          <CoverThumb image={track.image} playing={playing} size="md" />
        </button>
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? `${track.title} — 点击回到来源` : track.title}
          className="group min-w-0 flex-1 text-left disabled:cursor-default"
        >
          <div className={`truncate text-[13px] font-medium leading-snug text-ink ${canOpen ? 'group-hover:text-primary' : ''}`}>
            {track.title}
          </div>
          <FloatingSubtitle feedTitle={track.feedTitle} synthetic={Boolean(track.synthPreset)} />
        </button>
        <div className="flex shrink-0 items-center gap-0.5">
          {isRssEpisode && (
            <>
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
            </>
          )}
          <button
            type="button"
            onClick={() => setCollapsed(true)}
            title="折叠为迷你胶囊"
            aria-label="折叠播放器"
            className="ui-icon-btn h-6 w-6"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={close}
            title="关闭并停止主音轨"
            aria-label="关闭播放器"
            className="ui-icon-btn h-6 w-6 hover:!text-tone-error"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {hasError ? (
        <div className="mt-2.5 flex items-center gap-2 rounded-lg bg-tone-error-soft px-2.5 py-1.5 text-[11.5px] text-tone-error">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span className="min-w-0 flex-1 truncate" title={error}>
            {error || '音频加载失败'}
          </span>
          <button type="button" onClick={retry} className="shrink-0 font-medium underline">
            重试
          </button>
          {track.articleUrl && (
            <a href={track.articleUrl} target="_blank" rel="noopener noreferrer" className="shrink-0 underline">
              原文
            </a>
          )}
        </div>
      ) : !track.synthPreset ? (
        <div className="mt-2">
          <FloatingCardProgress />
        </div>
      ) : null}

      <div className="mt-1.5 flex items-center justify-between">
        <div className="flex items-center gap-1">
          {!track.synthPreset && (
            <button type="button" onClick={() => skip(-15)} title="快退 15 秒" aria-label="快退 15 秒" className="ui-icon-btn h-7 w-7">
              <RotateCcw className="h-3.5 w-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={toggle}
            title={playing ? '暂停' : '播放'}
            aria-label={playing ? '暂停' : '播放'}
            className="ui-btn ui-btn-primary h-8 w-8 rounded-full !p-0"
          >
            {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : playing ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5 translate-x-[0.5px]" />}
          </button>
          {!track.synthPreset && (
            <button type="button" onClick={() => skip(30)} title="快进 30 秒" aria-label="快进 30 秒" className="ui-icon-btn h-7 w-7">
              <RotateCw className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-1">
          {!track.synthPreset && (
            <button
              type="button"
              onClick={cycleRate}
              title="切换播放倍速"
              aria-label={`播放倍速 ${playbackRate}x`}
              className="ui-btn h-7 px-2 font-mono text-[11px] tabular-nums"
            >
              {playbackRate}x
            </button>
          )}
          <VolumeControl volume={volume} muted={muted} onVolume={setVolume} onToggleMute={toggleMute} />
        </div>
      </div>

      {ambientTrack && <AmbientSoundscapeStrip />}
    </section>
  )
}
