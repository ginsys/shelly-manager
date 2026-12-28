import type { Device } from '@/api/types'

export type SettingsState = 'not sent' | 'sent' | '-'

// The sort order of the column: what waits comes first.
export const SETTINGS_ORDER: SettingsState[] = ['not sent', 'sent', '-']

export const SETTINGS_TITLES: Record<SettingsState, string> = {
  'not sent': 'No send of the saved settings is confirmed.',
  sent: 'The last send of the saved settings was confirmed. This does not say what the device holds now.',
  '-': 'This device has no saved settings.'
}

// The server's rule for "no saved settings" (hasDesiredConfig): an empty text, null or {}. A text that
// does not parse, as a masked one does not, counts as saved.
export function settingsState(device: Device): SettingsState {
  const text = (device.desired_config ?? '').trim()
  if (text === '' || text === 'null' || /^\{\s*\}$/.test(text)) return '-'
  return device.config_applied ? 'sent' : 'not sent'
}
