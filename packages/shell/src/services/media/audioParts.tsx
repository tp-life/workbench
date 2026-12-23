import { useEffect, useRef, useState } from 'react'
import { Headphones, Volume2, VolumeX } from 'lucide-react'
import { formatAudioTime, useAudioPlayer, useAudioProgress } from './audio'

/*
 * Building blocks of the audio players (the corner dock and in-page cards such as the reader's
 * podcast episode card): cover, seek bar, volume.
 */

export function CoverThumb({ image, playing, size = 'md' }: { image?: string; playing?: boolean; size?: 'sm' | 'md' | 'lg' }) {
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [image])
  const dim = size === 'sm' ? 'h-6 w-6 rounded-full' : size === 'lg' ? 'h-12 w-12 rounded-lg' : 'h-9 w-9 rounded-lg'
  const iconCls = size === 'sm' ? 'h-3 w-3' : size === 'lg' ? 'h-5 w-5' : 'h-4 w-4'
  return (
    <div className={`relative flex shrink-0 items-center justify-center overflow-hidden border border-hairline-soft bg-primary-soft text-primary ${dim}`}>
      {image && !broken ? (
        <img src={image} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover" onError={() => setBroken(true)} />
      ) : (
        <Headphones className={iconCls} strokeWidth={1.9} />
      )}
      {playing && (
        <span
          aria-hidden
          className="ui-live-dot absolute bottom-0.5 right-0.5 h-2 w-2 rounded-full bg-primary text-primary ring-2 ring-canvas"
        />
      )}
    </div>
  )
}

export function ProgressScrubber({
  currentTime,
  duration,
  buffered,
  onSeek,
  compact,
}: {
  currentTime: number
  duration: number
  buffered: number
  onSeek: (sec: number) => void
  compact?: boolean
}) {
  const [dragging, setDragging] = useState<number | null>(null)
  const draggingRef = useRef<number | null>(null)
  const val = dragging ?? currentTime
  const max = duration > 0 ? duration : 0
  const pct = max > 0 ? Math.min(100, Math.max(0, (val / max) * 100)) : 0
  const bufPct = max > 0 ? Math.min(100, Math.max(0, (buffered / max) * 100)) : 0

  const commitSeek = (fallback?: number) => {
    const target = draggingRef.current ?? fallback
    if (target === undefined || target === null) return
    draggingRef.current = null
    setDragging(null)
    onSeek(target)
  }

  return (
    <div className="space-y-1">
      <div className="group relative flex h-4 items-center">
        <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-surface-strong">
          {bufPct > 0 && <div className="absolute inset-y-0 left-0 bg-hairline-strong/75" style={{ width: `${bufPct}%` }} />}
          <div className="absolute inset-y-0 left-0 rounded-full bg-primary transition-[width] duration-75" style={{ width: `${pct}%` }} />
        </div>
        <span
          aria-hidden
          className="pointer-events-none absolute top-1/2 h-3 w-3 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-canvas bg-primary opacity-0 shadow-sm transition-opacity group-hover:opacity-100 group-focus-within:opacity-100"
          style={{ left: `${pct}%` }}
        />
        <input
          type="range"
          aria-label="播放进度"
          min={0}
          max={max || 100}
          step={1}
          disabled={!max}
          value={max ? Math.min(val, max) : 0}
          onChange={(e) => {
            const v = Number(e.target.value)
            draggingRef.current = v
            setDragging(v)
          }}
          onPointerUp={(e) => commitSeek(Number((e.target as HTMLInputElement).value))}
          onKeyUp={(e) => commitSeek(Number((e.target as HTMLInputElement).value))}
          onBlur={() => commitSeek()}
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0 disabled:cursor-default"
        />
      </div>
      <div className={`flex items-center justify-between font-mono tabular-nums text-muted-soft ${compact ? 'text-[10.5px]' : 'text-[11px]'}`}>
        <span>{formatAudioTime(val)}</span>
        <span>{max > 0 ? formatAudioTime(max) : '--:--'}</span>
      </div>
    </div>
  )
}

export function VolumeControl({ volume, muted, onVolume, onToggleMute }: { volume: number; muted: boolean; onVolume: (v: number) => void; onToggleMute: () => void }) {
  const [open, setOpen] = useState(false)
  const effective = muted ? 0 : volume
  return (
    <div
      className="relative hidden items-center sm:flex"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
    >
      <button
        type="button"
        onClick={onToggleMute}
        title={muted || volume === 0 ? '取消静音' : '静音'}
        aria-label={muted || volume === 0 ? '取消静音' : '静音'}
        className="ui-icon-btn h-7 w-7"
      >
        {muted || volume === 0 ? <VolumeX className="h-3.5 w-3.5" /> : <Volume2 className="h-3.5 w-3.5" />}
      </button>
      {open && (
        <div className="ui-glass-menu absolute bottom-full right-0 z-20 mb-1.5 flex items-center gap-2 rounded-lg border border-hairline px-2.5 py-2 shadow-lg">
          <input
            type="range"
            aria-label="音量"
            min={0}
            max={1}
            step={0.05}
            value={effective}
            onChange={(e) => onVolume(Number(e.target.value))}
            className="h-1.5 w-20 cursor-pointer accent-[var(--color-primary)]"
          />
          <span className="w-7 text-right font-mono text-[10.5px] tabular-nums text-muted">{Math.round(effective * 100)}%</span>
        </div>
      )}
    </div>
  )
}

export function InlineActiveProgress() {
  const { seek } = useAudioPlayer()
  const { currentTime, duration, buffered } = useAudioProgress()
  return <ProgressScrubber currentTime={currentTime} duration={duration} buffered={buffered} onSeek={seek} />
}
