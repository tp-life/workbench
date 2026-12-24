/** Small local-time date helpers (weeks start on Monday). */

export const WEEKDAY = ['日', '一', '二', '三', '四', '五', '六']

export function startOfDay(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate())
}

export function addDays(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n, d.getHours(), d.getMinutes(), d.getSeconds())
}

export function addMinutes(d: Date, n: number): Date {
  return new Date(d.getTime() + n * 60000)
}

/** Monday of the week containing d. */
export function startOfWeek(d: Date): Date {
  const s = startOfDay(d)
  return addDays(s, -((s.getDay() + 6) % 7))
}

export function startOfMonth(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), 1)
}

/** Whether d falls on a day before today. */
export function isPastDay(d: Date, now = new Date()): boolean {
  return startOfDay(d) < startOfDay(now)
}


export function sameDay(a: Date, b: Date): boolean {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

const pad = (n: number) => String(n).padStart(2, '0')

export function fmtTime(d: Date): string {
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** "今天" / "明天" / "12月3日 周四" (with the year when it is not this year). */
export function fmtDay(d: Date, now = new Date()): string {
  const diff = Math.round((startOfDay(d).getTime() - startOfDay(now).getTime()) / 86400000)
  if (diff === 0) return '今天'
  if (diff === 1) return '明天'
  if (diff === 2) return '后天'
  if (diff === -1) return '昨天'
  const base = `${d.getMonth() + 1}月${d.getDate()}日 周${WEEKDAY[d.getDay()]}`
  return d.getFullYear() === now.getFullYear() ? base : `${d.getFullYear()}年${base}`
}

/** Value for <input type="date">. */
export function toDateInput(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** Value for <input type="time">. */
export function toTimeInput(d: Date): string {
  return fmtTime(d)
}

/** Parses the values of a date and an optional time input as local time. */
export function fromInputs(date: string, time?: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (!m) return null
  let h = 0
  let mi = 0
  if (time) {
    const t = /^(\d{2}):(\d{2})/.exec(time)
    if (!t) return null
    h = +t[1]
    mi = +t[2]
  }
  return new Date(+m[1], +m[2] - 1, +m[3], h, mi)
}

export function minutesBetween(a: Date, b: Date): number {
  return Math.round((b.getTime() - a.getTime()) / 60000)
}

/** "1 小时 30 分钟" */
export function fmtDuration(min: number): string {
  if (min <= 0) return ''
  if (min % 1440 === 0) return `${min / 1440} 天`
  const h = Math.floor(min / 60)
  const m = min % 60
  if (!h) return `${m} 分钟`
  return m ? `${h} 小时 ${m} 分钟` : `${h} 小时`
}
