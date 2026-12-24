import { isWorkday } from './workdays'
/** Recurrence a quick-add phrase can name (same values as a calendar event's repeat). */
export type Repeat = 'none' | 'daily' | 'weekdays' | 'workdays' | 'weekly' | 'monthly' | 'yearly'

/*
 * Quick-add parser for Chinese natural language, e.g.
 *   明天 15:00 周会 / 周五下午3点半 发版 1小时 / 每周一 10点 例会 提前10分钟 / 12月24日 全天 圣诞
 * Recognised phrases are cut out of the text; what is left becomes the title.
 */

export interface QuickEvent {
  title: string
  start: Date
  end: Date
  allDay: boolean
  repeat: Repeat
  repeatInterval?: number
  repeatDays?: number[]
  /** The repeat phrase names its own day (每周一, 每月 5 号). */
  anchored?: boolean
  remind: number
  /** Phrases that were recognised (for the preview). */
  matched: string[]
}

const CN_DIGIT: Record<string, number> = { 零: 0, 〇: 0, 一: 1, 二: 2, 两: 2, 三: 3, 四: 4, 五: 5, 六: 6, 七: 7, 八: 8, 九: 9 }

/** "3" / "十二" / "二十三" / "两" → number (NaN when not a number). */
export function cnNum(s: string): number {
  if (/^\d+(\.\d+)?$/.test(s)) return parseFloat(s)
  if (s === '半') return 0.5
  if (s === '十') return 10
  let m = /^([一二两三四五六七八九])?十([一二三四五六七八九])?$/.exec(s)
  if (m) return (m[1] ? CN_DIGIT[m[1]] : 1) * 10 + (m[2] ? CN_DIGIT[m[2]] : 0)
  m = /^[零〇一二两三四五六七八九]$/.exec(s)
  if (m) return CN_DIGIT[s]
  return NaN
}

const NUM = '(\\d{1,2}|[一二两三四五六七八九十]{1,3})'
const PERIOD = '(凌晨|早上|早晨|清晨|上午|中午|午后|下午|傍晚|晚上|夜里|夜间|今晚|明早|明晚)'
const WD = '([一二三四五六日天1-7])'
const WD_INDEX: Record<string, number> = { 日: 0, 天: 0, '7': 0, 一: 1, '1': 1, 二: 2, '2': 2, 三: 3, '3': 3, 四: 4, '4': 4, 五: 5, '5': 5, 六: 6, '6': 6 }
// Weekday lists: 每周一三五 / 每周一、三 / 每周一到周五. A run of weekdays without separators only counts
// when nothing else can start there, so 每周一三方会议 and 每周五日报 keep their titles.
const WDC = '[一二三四五六日天]'
const NOT_TIME = '(?!次|\\s*(?:十[一二三四五六七八九]?)?\\s*[点时个月号:：])'
const RUN_END = `(?=\\s|\\d|的|$|${PERIOD}|[一二两三四五六七八九十]{1,3}\\s*[点时])`
const WD_TAIL = `(?:\\s*(?:到|至|-|~|～)\\s*(?:周|星期|礼拜)?${WDC}${NOT_TIME}|(?:\\s*(?:[、和及/]|[,，]\\s*(?:周|星期|礼拜))\\s*(?:周|星期|礼拜)?${WDC}${NOT_TIME})+|(?:${WDC}${NOT_TIME}){2,6}(?![报程常志记])|${WDC}${NOT_TIME}${RUN_END})?`
const UNITS: Record<string, Repeat> = { 天: 'daily', 日: 'daily', 周: 'weekly', 星期: 'weekly', 礼拜: 'weekly', 月: 'monthly', 年: 'yearly' }

/** ISO weekdays (1 = Monday … 7) named by a phrase matched with WD_TAIL. */
function weekdaysIn(first: string, tail: string): number[] {
  const iso = (c: string) => WD_INDEX[c] || 7
  const rest = [...tail].filter((c) => WDC.includes(c) && c !== '[' && c !== ']').map(iso)
  const a = iso(first)
  if (/到|至|-|~|～/.test(tail) && rest.length === 1) {
    const out: number[] = []
    for (let d = a; ; d = (d % 7) + 1) {
      out.push(d)
      if (d === rest[0]) break
    }
    return out.sort((x, y) => x - y)
  }
  return [...new Set([a, ...rest])].sort((x, y) => x - y)
}

const PERIOD_DEFAULT_HOUR: Record<string, number> = { 凌晨: 5, 早上: 8, 早晨: 8, 清晨: 7, 明早: 8, 上午: 9, 中午: 12, 午后: 14, 下午: 15, 傍晚: 18, 晚上: 20, 今晚: 20, 明晚: 20, 夜里: 22, 夜间: 22 }

function applyPeriod(h: number, period: string | undefined): number {
  if (!period) return h >= 1 && h <= 6 ? h + 12 : h // "3点开会" means the afternoon
  if (['下午', '午后', '傍晚', '晚上', '今晚', '明晚', '夜里', '夜间'].includes(period)) return h < 12 ? h + 12 : h
  if (period === '中午') return h <= 3 ? h + 12 : h
  if (period === '凌晨' && h === 12) return 0
  return h
}

interface ClockTime {
  h: number
  m: number
  period?: string
}

const TIME_RE = `${PERIOD}?\\s*${NUM}(?:\\s*[:：]\\s*(\\d{2})|\\s*点\\s*(?:(半)|(一刻)|(三刻)|(\\d{1,2})\\s*分?)?|\\s*时)`

function readTime(m: RegExpExecArray, at: number, period?: string): ClockTime | null {
  const p = m[at] || period
  const h = cnNum(m[at + 1])
  if (isNaN(h) || h > 24) return null
  let min = 0
  if (m[at + 2]) min = +m[at + 2]
  else if (m[at + 3]) min = 30
  else if (m[at + 4]) min = 15
  else if (m[at + 5]) min = 45
  else if (m[at + 6]) min = +m[at + 6]
  if (min > 59) return null
  return { h: applyPeriod(h, p), m: min, period: p }
}

function nextWeekday(from: Date, wd: number): Date {
  const d = new Date(from.getFullYear(), from.getMonth(), from.getDate())
  d.setDate(d.getDate() + ((wd - d.getDay() + 7) % 7))
  return d
}

export function parseQuick(input: string, now: Date = new Date()): QuickEvent | null {
  let text = ` ${input.trim()} `
  const matched: string[] = []
  const take = (re: RegExp): RegExpExecArray | null => {
    const m = re.exec(text)
    if (m) {
      matched.push(m[0].trim())
      text = text.slice(0, m.index) + ' ' + text.slice(m.index + m[0].length)
    }
    return m
  }
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate())

  // ---- reminder
  let remind: number | null = null
  let m = take(/提前\s*(\d+|半|[一二两三四五六七八九十]{1,3})\s*个?\s*(分钟|分|小时|钟头|天)\s*(提醒|通知)?/)
  if (m) {
    const n = cnNum(m[1])
    remind = Math.round(m[2] === '天' ? n * 1440 : m[2] === '小时' || m[2] === '钟头' ? n * 60 : n)
  } else if (take(/不(要|用)?(提醒|通知)/)) remind = -1
  else if (take(/(到点|准时|按时)(提醒|通知)/)) remind = 0

  // ---- repeat
  let repeat: Repeat = 'none'
  let repeatInterval = 1
  let weekdays: number[] = []
  let repeatMonthDay: number | null = null
  const everyN = take(
    new RegExp(`每(隔)?\\s*(\\d{1,2}|[一二两三四五六七八九十]{1,3})(?:\\s*(天|日|周|星期|礼拜|年)|\\s*个\\s*(星期|礼拜|月))(?:一次)?(?:\\s*的?\\s*(?:周|星期|礼拜)(${WDC})${NOT_TIME}(${WD_TAIL}))?`),
  )
  const alternate = !everyN && take(new RegExp(`(?:每[双隔](周|天|月)(?!后|末)|(?<=\\s)[双隔](周|天|月)(?=\\s|的|周|星期|礼拜))(?:一次)?(?:\\s*的?\\s*(?:周|星期|礼拜)(${WDC})${NOT_TIME}(${WD_TAIL}))?`))
  if (everyN) {
    repeat = UNITS[everyN[3] || everyN[4]]
    repeatInterval = Math.min(99, Math.max(1, cnNum(everyN[2]) + (everyN[1] ? 1 : 0)))
    if (repeat === 'weekly' && everyN[5]) weekdays = weekdaysIn(everyN[5], everyN[6] || '')
  } else if (alternate) {
    repeat = UNITS[alternate[1] || alternate[2]]
    repeatInterval = 2
    if (repeat === 'weekly' && alternate[3]) weekdays = weekdaysIn(alternate[3], alternate[4] || '')
  } else if (take(/每个?法定工作日|法定工作日(每天)?/)) repeat = 'workdays'
  else if (take(/每个?工作日|工作日每天/)) repeat = 'weekdays'
  else if (take(/每个?周末/)) {
    repeat = 'weekly'
    weekdays = [6, 7]
  }
  else if ((m = take(new RegExp(`每个?(?:周|星期|礼拜)(?:一次|(${WDC})(?!次)(${WD_TAIL})|([1-7])(?![\\d:：点]))?`)))) {
    repeat = 'weekly'
    if (m[1] || m[4]) weekdays = weekdaysIn(m[1] || m[4], m[2] || '')
  } else if (take(/每(天|日|晚|早)/)) repeat = 'daily'
  else if ((m = take(/每个?月\s*(\d{1,2}|[一二三四五六七八九十]{1,3})?\s*[号日]?/))) {
    repeat = 'monthly'
    if (m[1]) repeatMonthDay = cnNum(m[1])
  } else if (take(/每年/)) repeat = 'yearly'

  // ---- duration (before times so "1小时" is not read as a clock time)
  let duration: number | null = null
  if (take(/半\s*个?\s*(小时|钟头)/)) duration = 30
  else if ((m = take(/(\d+(?:\.\d+)?|[一二两三四五六七八九十]{1,3})\s*个?\s*(?:小时|钟头|h\b)(?:\s*(\d+)\s*分钟?)?/i))) {
    duration = Math.round(cnNum(m[1]) * 60 + (m[2] ? +m[2] : 0))
  } else if ((m = take(/(\d+)\s*(?:分钟|min\b)/i))) duration = +m[1]

  const allDayWord = !!take(/全天|整天|一整天/)

  // ---- date
  let date: Date | null = null
  let period: string | undefined
  if ((m = take(/(\d{4})\s*[-/.年]\s*(\d{1,2})\s*[-/.月]\s*(\d{1,2})\s*[日号]?/))) date = new Date(+m[1], +m[2] - 1, +m[3])
  else if ((m = take(new RegExp(`${NUM}\\s*月\\s*${NUM}\\s*[日号]?`)))) {
    date = new Date(now.getFullYear(), cnNum(m[1]) - 1, cnNum(m[2]))
    if (date < today) date.setFullYear(date.getFullYear() + 1)
  } else if ((m = take(/(?<![\d:：.])(\d{1,2})\/(\d{1,2})(?![\d/])/))) {
    date = new Date(now.getFullYear(), +m[1] - 1, +m[2])
    if (date < today) date.setFullYear(date.getFullYear() + 1)
  } else if ((m = take(/大后天|后天|明天|明日|今天|今日|今晚|明早|明晚/))) {
    const off: Record<string, number> = { 今天: 0, 今日: 0, 今晚: 0, 明天: 1, 明日: 1, 明早: 1, 明晚: 1, 后天: 2, 大后天: 3 }
    date = new Date(today)
    date.setDate(date.getDate() + off[m[0]])
    if (['今晚', '明早', '明晚'].includes(m[0])) period = m[0]
  } else if ((m = take(new RegExp(`(下下|下个?|这个?|本)?\\s*(?:周|星期|礼拜)${WD}`)))) {
    const wd = WD_INDEX[m[2]]
    const monday = new Date(today)
    monday.setDate(monday.getDate() - ((monday.getDay() + 6) % 7))
    const idx = (wd + 6) % 7 // Monday = 0
    if (!m[1]) date = nextWeekday(today, wd)
    else {
      const weeks = m[1].startsWith('下下') ? 2 : m[1].startsWith('下') ? 1 : 0
      date = new Date(monday)
      date.setDate(monday.getDate() + weeks * 7 + idx)
    }
  } else if ((m = take(/(\d{1,2}|[一二两三四五六七八九十]{1,3})\s*天\s*(?:之|以)?后/))) {
    date = new Date(today)
    date.setDate(date.getDate() + cnNum(m[1]))
  } else if ((m = take(/(?<![\d月])(\d{1,2})\s*[号日](?!\s*[点:：])/))) {
    date = new Date(now.getFullYear(), now.getMonth(), +m[1])
    if (date < today) date.setMonth(date.getMonth() + 1)
  }

  // ---- time (range first)
  let startT: ClockTime | null = null
  let endT: ClockTime | null = null
  if ((m = take(new RegExp(`${TIME_RE}\\s*(?:-|~|～|—|到|至)\\s*${TIME_RE}`)))) {
    startT = readTime(m, 1, period)
    endT = readTime(m, 8, startT?.period ?? period)
    if (startT && endT && endT.h * 60 + endT.m <= startT.h * 60 + startT.m && endT.h < 12) endT.h += 12
  } else if ((m = take(new RegExp(TIME_RE)))) {
    startT = readTime(m, 1, period)
  }
  const periodOnly = !startT && (m = take(new RegExp(PERIOD)))
  if (periodOnly && m) period = m[1]
  if (!startT && period) startT = { h: PERIOD_DEFAULT_HOUR[period] ?? 9, m: 0, period }

  // ---- repeat anchors
  const nextOf = (from: Date) => new Date(Math.min(...weekdays.map((d) => nextWeekday(from, d % 7).getTime())))
  const anchored = weekdays.length > 0 || repeatMonthDay !== null
  if (!date && weekdays.length) date = nextOf(today)
  if (!date && repeatMonthDay !== null) {
    date = new Date(now.getFullYear(), now.getMonth(), repeatMonthDay)
    if (date < today) date.setMonth(date.getMonth() + 1)
  }

  const title = text.replace(/\s+/g, ' ').replace(/^[\s,，。.、:：;；\-—]+|[\s,，。.、:：;；\-—]+$/g, '').trim()
  if (!title) return null

  const explicitDate = !!date
  const allDay = allDayWord || !startT
  let start = new Date(date ?? today)
  if (!allDay && startT) {
    start.setHours(startT.h, startT.m, 0, 0)
    // A bare time that has already passed today means tomorrow (for weekly anchors, next week).
    if (!explicitDate && start <= now) start.setDate(start.getDate() + 1)
    else if (explicitDate && weekdays.length && start <= now) {
      const d = nextOf(new Date(today.getFullYear(), today.getMonth(), today.getDate() + 1))
      start.setFullYear(d.getFullYear(), d.getMonth(), d.getDate())
    }
  }
  let end: Date
  if (allDay) {
    start = new Date(start.getFullYear(), start.getMonth(), start.getDate())
    end = new Date(start)
    end.setDate(end.getDate() + 1)
  } else if (endT) {
    end = new Date(start)
    end.setHours(endT.h, endT.m, 0, 0)
    if (end <= start) end.setDate(end.getDate() + 1)
  } else {
    end = new Date(start.getTime() + (duration ?? 60) * 60000)
  }
  if (remind === null) remind = allDay ? -1 : 10
  return { title, start, end, allDay, repeat, repeatInterval, repeatDays: weekdays.length > 1 ? weekdays : [], anchored, remind, matched }
}

// ---------------------------------------------------------------- quick todo parser

export interface QuickTodo {
  title: string
  due: Date | null
  allDay: boolean
  repeat: Repeat
  repeatInterval?: number
  repeatDays?: number[]
  remind: number
  priority: number // 0..3
  listId: string
  listName: string
  tags: string[]
  matched: string[]
}

const TODO_PREFIX_RE = /^\s*(?:todo(?:[\s:：]+)|待办[\s:：]+)/i
const DURATION_PHRASE_RE = /^(?:半\s*个?\s*(?:小时|钟头)|(?:\d+(?:\.\d+)?|[一二两三四五六七八九十]{1,3})\s*个?\s*(?:小时|钟头|h)(?:\s*\d+\s*分钟?)?|\d+\s*(?:分钟|min))$/i

/** Reports whether the raw input explicitly starts with "todo " / "todo:" or "待办 ". */
export function hasTodoPrefix(input: string): boolean {
  return TODO_PREFIX_RE.test(input)
}

export function stripTodoPrefix(input: string): string {
  return input.replace(TODO_PREFIX_RE, '')
}

/**
 * Parses a natural-language todo line:
 *   "todo 明天 15:00 发版检查 !高 #工作 #紧急 提前30分钟"
 *   "买牛奶" -> inbox todo (due = null)
 */
export function parseQuickTodo(input: string, lists: { id: string; name: string }[] = [], now: Date = new Date()): QuickTodo | null {
  let text = ` ${stripTodoPrefix(input).trim()} `
  const matched: string[] = []
  const take = (re: RegExp): RegExpExecArray | null => {
    const m = re.exec(text)
    if (m) {
      matched.push(m[0].trim())
      text = text.slice(0, m.index) + ' ' + text.slice(m.index + m[0].length)
    }
    return m
  }

  // ---- priority (!高 / !中 / !低 / !1 / !2 / !3 / !!! / !!)
  let priority = 0
  if (take(/(?:^|\s)[!！](?:高|紧急|高优|3|p1)(?=\s|$)/i) || take(/(?:^|\s)!!!(?=\s|$)/)) {
    priority = 3
  } else if (take(/(?:^|\s)[!！](?:中|普通|2|p2)(?=\s|$)/i) || take(/(?:^|\s)!!(?=\s|$)/)) {
    priority = 2
  } else if (take(/(?:^|\s)[!！](?:低|1|p3)(?=\s|$)/i)) {
    priority = 1
  }

  // ---- #list / #tags
  let listId = ''
  let listName = ''
  const tags: string[] = []
  const listByName = new Map(lists.map((l) => [l.name.toLowerCase(), l]))
  text = text.replace(/(?:^|\s)#([^\s#]{1,30})/g, (_full, word: string) => {
    matched.push('#' + word)
    const hit = listByName.get(word.toLowerCase())
    if (hit && !listId) {
      listId = hit.id
      listName = hit.name
    } else if (!tags.includes(word)) {
      tags.push(word)
    }
    return ' '
  })

  // Delegate date / time / repeat / reminder parsing to parseQuick.
  const remaining = text.trim()
  if (!remaining) return null
  const ev = parseQuick(remaining, now)
  if (!ev) return null

  const hasTimeOrDatePhrase = ev.matched.some((ph) => !/^(提前|不|到点|准时|按时|每|隔|双)/.test(ph) && !DURATION_PHRASE_RE.test(ph))
  const hasDate = hasTimeOrDatePhrase || !!ev.anchored

  let due: Date | null = hasDate ? ev.start : null
  const allDay = hasDate ? ev.allDay : true

  // If user specified a repeat without an explicit date, anchor to today (or next Monday for weekdays on weekend).
  if (!due && ev.repeat !== 'none') {
    const anchor = new Date(now.getFullYear(), now.getMonth(), now.getDate())
    if (ev.repeat === 'weekdays') {
      if (anchor.getDay() === 6) anchor.setDate(anchor.getDate() + 2)
      else if (anchor.getDay() === 0) anchor.setDate(anchor.getDate() + 1)
    } else if (ev.repeat === 'workdays') {
      while (!isWorkday(anchor)) anchor.setDate(anchor.getDate() + 1)
    }
    due = anchor
  }

  const explicitRemind = ev.matched.some((ph) => /提前|提醒|通知/.test(ph))
  const remind = due ? (explicitRemind ? ev.remind : allDay ? -1 : 10) : -1

  // If no date/time/repeat/remind was matched (e.g. "看 1小时 书"), keep the unstripped remaining title so duration words stay intact.
  const onlyDurationMatched = !due && ev.repeat === 'none' && !explicitRemind && ev.matched.every((ph) => DURATION_PHRASE_RE.test(ph))
  const title = onlyDurationMatched ? remaining.replace(/\s+/g, ' ').trim() : ev.title
  const effectiveMatched = onlyDurationMatched ? matched : [...matched, ...ev.matched]

  return {
    title,
    due,
    allDay,
    repeat: ev.repeat,
    repeatInterval: ev.repeatInterval,
    repeatDays: ev.repeatDays,
    remind,
    priority,
    listId,
    listName,
    tags,
    matched: effectiveMatched,
  }
}
