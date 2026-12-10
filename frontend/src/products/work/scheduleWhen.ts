/** When a schedule runs, in plain words: "Every day at 8:00 AM". Shared by the Team's schedules and Always-on agents. */

export const SCHEDULE_DAYS: { value: string; label: string }[] = [{ value: '*', label: 'Every day' }, { value: '1-5', label: 'Weekdays' }, ...['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'].map((label, value) => ({ value: String(value), label: `Every ${label}` }))]

/** The plain "days and time" form of a cron line, when it is one a form can show; anything else keeps its saved timing. */
export function simpleWhen(cron: string): { days: string; time: string } | null {
  const match = /^(\d{1,2}) (\d{1,2}) \* \* (\*|\d|1-5)$/.exec(cron.trim())
  if (!match || !SCHEDULE_DAYS.some(day => day.value === match[3])) return null
  return { days: match[3], time: `${match[2].padStart(2, '0')}:${match[1].padStart(2, '0')}` }
}

export const cronOf = (days: string, time: string) => { const [h, m] = time.split(':'); return `${Number(m)} ${Number(h)} * * ${days}` }

export const myTimeZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

/** The same clock right now: a browser may say Asia/Calcutta where the schedule says Asia/Kolkata. */
export function sameTimeZone(a: string, b: string): boolean {
  if (a === b) return true
  const now = new Date()
  const clock = (timeZone: string) => now.toLocaleString('en', { timeZone })
  try { return clock(a) === clock(b) } catch { return false }
}

/** 08:00 as 8:00 AM. */
export function clockTime(time: string): string {
  const [h, m] = time.split(':').map(Number)
  if (!Number.isFinite(h) || !Number.isFinite(m)) return time
  return `${h % 12 || 12}:${String(m).padStart(2, '0')} ${h < 12 ? 'AM' : 'PM'}`
}

/** "Every day at 8:00 AM", naming the timezone only when it isn't the viewer's. */
export function whenLine(days: string, time: string, zone?: string): string {
  const label = SCHEDULE_DAYS.find(day => day.value === days)?.label || 'Every day'
  return `${label} at ${clockTime(time)}${zone && !sameTimeZone(zone, myTimeZone()) ? ` (${zone})` : ''}`
}

/** A past run as people read it: "today 8:00 AM", "yesterday 8:00 AM", "Mon, 7 Dec, 8:00 AM". */
export function ranAt(iso?: string): string {
  const at = iso ? new Date(iso) : null
  if (!at || Number.isNaN(at.getTime())) return ''
  const time = clockTime(`${at.getHours()}:${at.getMinutes()}`)
  const day = (date: Date) => date.toDateString()
  const yesterday = new Date()
  yesterday.setDate(yesterday.getDate() - 1)
  if (day(at) === day(new Date())) return `today ${time}`
  if (day(at) === day(yesterday)) return `yesterday ${time}`
  return `${at.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })}, ${time}`
}
