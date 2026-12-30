// The times of the scheduled check. The server stores a five-field cron text in its own time zone; a person
// chooses one of four. A stored text that is none of the four is "other": shown as it is, and kept.

export type Often = 'hour' | 'six' | 'day' | 'week' | 'other'

export const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

export interface CheckTimes {
  often: Often
  // "HH:MM", read where `often` is "day" or "week".
  time: string
  // 0 is Sunday. Read where `often` is "week".
  weekday: number
}

export function readCron(spec: string): CheckTimes {
  const out: CheckTimes = { often: 'other', time: '03:00', weekday: 1 }
  if (spec === '0 * * * *') return { ...out, often: 'hour' }
  if (spec === '0 */6 * * *') return { ...out, often: 'six' }
  const at = /^(\d{1,2}) (\d{1,2}) \* \* (\*|[0-6])$/.exec(spec)
  if (!at || Number(at[1]) > 59 || Number(at[2]) > 23) return out
  const time = `${at[2].padStart(2, '0')}:${at[1].padStart(2, '0')}`
  return at[3] === '*' ? { ...out, often: 'day', time } : { often: 'week', time, weekday: Number(at[3]) }
}

export function cronFor(often: Exclude<Often, 'other'>, time: string, weekday: number): string {
  if (often === 'hour') return '0 * * * *'
  if (often === 'six') return '0 */6 * * *'
  const [hour, minute] = time.split(':').map(Number)
  return `${minute} ${hour} * * ${often === 'week' ? weekday : '*'}`
}

export function describeCron(spec: string): string {
  const { often, time, weekday } = readCron(spec)
  if (often === 'hour') return 'every hour'
  if (often === 'six') return 'every 6 hours'
  if (often === 'day') return `every day at ${time} (server time)`
  if (often === 'week') return `every week on ${WEEKDAYS[weekday]} at ${time} (server time)`
  return `at the stored time ${spec} (server time)`
}
