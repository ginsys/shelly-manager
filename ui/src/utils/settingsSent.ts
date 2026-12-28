import type { Device } from '@/api/types'

export type SettingsState = 'Not sent yet' | 'Sent to device' | 'None'

// The sort order of the column: what waits comes first.
export const SETTINGS_ORDER: SettingsState[] = ['Not sent yet', 'Sent to device', 'None']

export const SETTINGS_TITLES: Record<SettingsState, string> = {
  'Not sent yet': 'No send of the saved settings is confirmed.',
  'Sent to device': 'The last send of the saved settings was confirmed. This does not say what the device holds now.',
  None: 'Shelly Manager has no saved settings for this device: there is nothing to send.'
}

// The server's rule for "no saved settings" (hasDesiredConfig): an empty text, null or {}. A text that
// does not parse, as a masked one does not, counts as saved.
export function settingsState(device: Device): SettingsState {
  const text = (device.desired_config ?? '').trim()
  if (text === '' || text === 'null' || /^\{\s*\}$/.test(text)) return 'None'
  return device.config_applied ? 'Sent to device' : 'Not sent yet'
}
