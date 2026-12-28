import type { Device } from '@/api/types'

export type SettingsKind = 'not-sent' | 'drifted' | 'unread' | 'stale' | 'unchecked' | 'in-sync' | 'none'

// The sort order of the column: what waits comes first.
export const SETTINGS_ORDER: SettingsKind[] = ['not-sent', 'drifted', 'unread', 'stale', 'unchecked', 'in-sync', 'none']

// The age up to which an agreeing reading is called "In sync".
export const SETTINGS_FRESH_MS = 24 * 3600 * 1000

// The server's rule for "no saved settings" (hasDesiredConfig): an empty text, null or {}. A text that
// does not parse, as a masked one does not, counts as saved.
export function settingsKind(device: Device, now: number = Date.now()): SettingsKind {
  const text = (device.desired_config ?? '').trim()
  if (text === '' || text === 'null' || /^\{\s*\}$/.test(text)) return 'none'
  if (!device.config_applied) return 'not-sent'
  // The server leaves the check out where the device was not read since the last send.
  const check = device.settings_check
  if (!check) return 'unread'
  if (check.reason) return 'unchecked'
  if (check.differs > 0) return 'drifted'
  return now - Date.parse(check.read_at ?? '') <= SETTINGS_FRESH_MS ? 'in-sync' : 'stale'
}

// The age of a time in whole minutes, hours or days. A time ahead of this browser's clock is now.
export function ageOf(iso: string, now: number = Date.now()): string {
  const minutes = Math.floor((now - Date.parse(iso)) / 60_000)
  if (minutes < 1) return 'just now'
  const [count, unit] =
    minutes < 60 ? [minutes, 'minute'] : minutes < 1440 ? [Math.floor(minutes / 60), 'hour'] : [Math.floor(minutes / 1440), 'day']
  return `${count} ${unit}${count === 1 ? '' : 's'} ago`
}

// The words of the column and what they mean, which shows on hover.
export function settingsWords(device: Device, now: number = Date.now()): { text: string; title: string } {
  const check = device.settings_check
  const read = check?.read_at ?? ''
  const date = () => new Date(read).toLocaleString()
  switch (settingsKind(device, now)) {
    case 'not-sent':
      return { text: 'Not sent yet', title: 'No send of the saved settings is confirmed.' }
    case 'drifted': {
      const count = check!.differs
      return {
        text: `Drifted, ${count} setting${count === 1 ? '' : 's'}, checked ${ageOf(read, now)}`,
        title: `${date()}: the reading differed from the saved settings. The Settings tab shows where.`
      }
    }
    case 'unread':
      return {
        text: 'Sent to device, not checked since',
        title: 'The last send was confirmed. The device has not been read since.'
      }
    case 'stale':
      return { text: `Sent to device, last checked ${ageOf(read, now)}`, title: `${date()}: the reading agreed then.` }
    case 'unchecked':
      return { text: 'Sent to device, not checked', title: check!.reason! }
    case 'in-sync':
      return {
        text: `In sync, checked ${ageOf(read, now)}`,
        title:
          `${date()}: the reading agreed with the saved settings. ` +
          'Passwords, actions, switched-off values and the settings that a send leaves out are not compared.'
      }
    case 'none':
      return { text: 'None', title: 'Shelly Manager has no saved settings for this device: there is nothing to send.' }
  }
}
