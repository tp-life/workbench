import { Puzzle } from 'lucide-react'
import type { NoteSnapshotPayload } from './types'

/* Snapshot codec and static card of plugin note blocks (no editor imports: used by the note preview too). */

const MAX_SNAPSHOT = 16 << 10

export function encodeSnapshot(s: NoteSnapshotPayload | null | undefined): string {
  if (!s) return ''
  const bytes = new TextEncoder().encode(JSON.stringify(s))
  let bin = ''
  bytes.forEach((b) => (bin += String.fromCharCode(b)))
  const enc = btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
  return enc.length <= MAX_SNAPSHOT ? enc : ''
}

export function decodeSnapshot(enc: string): NoteSnapshotPayload | null {
  if (!enc || enc.length > MAX_SNAPSHOT) return null
  try {
    const bin = atob(enc.replace(/-/g, '+').replace(/_/g, '/'))
    const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0))
    return JSON.parse(new TextDecoder().decode(bytes))
  } catch {
    return null
  }
}

// ---------------------------------------------------------------- fallback card

const TONE: Record<string, string> = { ok: 'text-tone-ok', warn: 'text-tone-warn', error: 'text-tone-error', muted: 'text-muted' }

function Spark({ points, tone }: { points: number[]; tone?: string }) {
  const pts = points.filter((n) => Number.isFinite(n)).slice(-500)
  if (pts.length < 2) return null
  let lo = Math.min(...pts)
  let hi = Math.max(...pts)
  if (hi === lo) (hi += 1), (lo -= 1)
  const d = pts.map((p, i) => `${((i / (pts.length - 1)) * 600).toFixed(1)},${(76 - ((p - lo) / (hi - lo)) * 72).toFixed(1)}`).join(' ')
  const color = { ok: 'var(--color-tone-ok)', warn: 'var(--color-tone-warn)', error: 'var(--color-tone-error)' }[tone || ''] || 'var(--color-primary)'
  return (
    <svg viewBox="0 0 600 80" preserveAspectRatio="none" className="mt-2 h-12 w-full" aria-hidden>
      <polyline fill="none" stroke={color} strokeWidth={2} vectorEffect="non-scaling-stroke" strokeLinejoin="round" points={d} />
    </svg>
  )
}

/** Static card drawn from a saved snapshot (plugin disabled / not installed here). Text only, never HTML. */
export function SnapshotCard({ target, refId, snapshot, note }: { target: string; refId: string; snapshot: NoteSnapshotPayload | null; note?: string }) {
  const pid = target.split(':')[0]
  const c = snapshot?.card
  return (
    <div className="rounded-lg border border-[var(--np-line,var(--color-hairline))] bg-[var(--np-soft,var(--color-surface))]/60 px-3.5 py-3 text-[13px]" contentEditable={false}>
      <div className="flex items-center justify-between gap-2">
        <span className="truncate font-semibold text-[var(--np-fg,var(--color-ink))]">{c?.title || refId}</span>
        {c?.badge && <span className="shrink-0 rounded bg-[var(--np-soft,var(--color-surface-strong))] px-1.5 text-[11px] text-[var(--np-muted,var(--color-muted))]">{c.badge}</span>}
      </div>
      {c?.subtitle && <div className="mt-0.5 text-[12px] text-[var(--np-muted,var(--color-muted))]">{c.subtitle}</div>}
      {!!c?.metrics?.length && (
        <div className="mt-2 flex flex-wrap gap-x-5 gap-y-1">
          {c.metrics.slice(0, 8).map((m, i) => (
            <div key={i} className="flex flex-col">
              <span className="text-[11px] text-[var(--np-muted,var(--color-muted))]">{m.label}</span>
              <span className={`font-mono text-[13px] tabular-nums ${TONE[m.tone || ''] || 'text-[var(--np-fg,var(--color-ink))]'}`}>{m.value}</span>
            </div>
          ))}
        </div>
      )}
      {c?.sparkline && <Spark points={c.sparkline.points} tone={c.sparkline.tone} />}
      {c?.summary && <p className="mt-1.5 line-clamp-4 text-[12.5px] text-[var(--np-fg,var(--color-body))]">{c.summary}</p>}
      <div className="mt-2 flex items-center gap-1 text-[11px] text-[var(--np-muted,var(--color-muted-soft))]">
        <Puzzle className="h-3 w-3" />
        {note || `来自插件 ${pid}`}
        {c?.updatedAt && <> · {c.updatedAt}</>}
      </div>
    </div>
  )
}

