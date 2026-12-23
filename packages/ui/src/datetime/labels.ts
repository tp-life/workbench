import { fmtDay, fmtTime, sameDay } from './dates'
import type { Repeat } from './quickParse'

/*
 * Labels of calendar items in words (moved from the schedule module, Phase 3C): any module showing
 * an event or todo formats it the same way without importing schedule.
 */

export const REPEAT_LABEL: Record<Repeat, string> = {
  none: '不重复',
  daily: '每天',
  weekdays: '每周一至周五',
  workdays: '法定工作日（含调休）',
  weekly: '每周',
  monthly: '每月',
  yearly: '每年',
}

const WEEKDAY_NAMES = ['一', '二', '三', '四', '五', '六', '日']

/** "每 2 周的周一、三" — the rule of a repeating event or todo in words. */
export function repeatText(r: { repeat: Repeat; repeat_interval?: number; repeat_days?: number[] }): string {
  const n = r.repeat_interval || 1
  const days = r.repeat === 'weekly' ? (r.repeat_days || []).map((d) => WEEKDAY_NAMES[d - 1]).join('、') : ''
  const unit = { daily: '天', weekly: '周', monthly: '个月', yearly: '年' }[r.repeat as string]
  const base = n > 1 && unit ? `每 ${n} ${unit}` : REPEAT_LABEL[r.repeat]
  if (!days) return base
  return n > 1 ? `${base}的周${days}` : `每周${days}`
}

/** "明天 15:00–16:00" for a parsed or stored event (all-day events end at the next midnight). */
export function whenLabel(start: Date, end: Date, allDay: boolean, now = new Date()): string {
  if (allDay) {
    const last = new Date(end.getTime() - 1)
    return sameDay(start, last) ? `${fmtDay(start, now)} 全天` : `${fmtDay(start, now)} – ${fmtDay(last, now)}`
  }
  if (sameDay(start, end) || end.getTime() === start.getTime()) return `${fmtDay(start, now)} ${fmtTime(start)}${end > start ? '–' + fmtTime(end) : ''}`
  return `${fmtDay(start, now)} ${fmtTime(start)} – ${fmtDay(end, now)} ${fmtTime(end)}`
}

/** "明天 全天" / "明天 15:00" for a todo's due time. */
export function todoDueLabel(due: Date, allDay: boolean, now = new Date()): string {
  return allDay ? `${fmtDay(due, now)} 全天` : `${fmtDay(due, now)} ${fmtTime(due)}`
}
