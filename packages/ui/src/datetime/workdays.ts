/** Holidays and make-up workdays by date ("2006-01-02"), filled in by holidays.ts. */
export interface HolidayDay {
  name: string
  /** false = a weekend day that is worked. */
  off: boolean
}

let days: Record<string, HolidayDay> = {}

export function setHolidayDays(next: Record<string, HolidayDay>) {
  days = next
}

const key = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`

export const holidayOf = (d: Date): HolidayDay | undefined => days[key(d)]

/** Legal workday; Monday to Friday where the arrangement is not known. */
export function isWorkday(d: Date): boolean {
  const h = holidayOf(d)
  return h ? !h.off : d.getDay() % 6 !== 0
}
