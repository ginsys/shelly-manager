import { describe, it, expect } from 'vitest'
import { ageOf, settingsKind, settingsWords, SETTINGS_ORDER } from '../settingsSent'
import type { Device, SettingsCheck } from '@/api/types'

const NOW = Date.parse('2026-06-10T12:00:00Z')
const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const ago = (ms: number) => new Date(NOW - ms).toISOString()

function device(check?: SettingsCheck, over: Partial<Device> = {}): Device {
  return {
    id: 1, name: 'Made up', ip: '192.0.2.1', mac: '020000000001', type: 'SHSW-1', firmware: '', status: '',
    last_seen: '', desired_config: '{"mqtt":{"enable":true}}', config_applied: true, settings_check: check, ...over
  }
}

const words = (check?: SettingsCheck, over: Partial<Device> = {}) => settingsWords(device(check, over), NOW)
const dated = (ms: number) => new Date(NOW - ms).toLocaleString()

describe('the words of the Saved settings column', () => {
  it('says that a send is not confirmed, whatever a reading showed', () => {
    expect(words({ read_at: ago(MINUTE), differs: 2 }, { config_applied: false })).toEqual({
      text: 'Not sent yet', title: 'No send of the saved settings is confirmed.'
    })
  })

  it('says how many settings differ and how old the reading is', () => {
    expect(words({ read_at: ago(10 * MINUTE), differs: 2 })).toEqual({
      text: 'Drifted, 2 settings, checked 10 minutes ago',
      title: `${dated(10 * MINUTE)}: the reading differed from the saved settings. The Settings tab shows where.`
    })
    expect(words({ read_at: ago(3 * DAY), differs: 1 }).text).toBe('Drifted, 1 setting, checked 3 days ago')
  })

  it('says that the device was not read since the send', () => {
    expect(words()).toEqual({
      text: 'Sent to device, not checked since',
      title: 'The last send was confirmed. The device has not been read since.'
    })
  })

  it('says "In sync" only of a reading of the last 24 hours', () => {
    expect(words({ read_at: ago(DAY), differs: 0 })).toEqual({
      text: 'In sync, checked 1 day ago',
      title: `${dated(DAY)}: the reading agreed with the saved settings. ` +
        'Passwords, actions, switched-off values and the settings that a send leaves out are not compared.'
    })
    expect(words({ read_at: ago(DAY + 1), differs: 0 })).toEqual({
      text: 'Sent to device, last checked 1 day ago',
      title: `${dated(DAY + 1)}: the reading agreed then.`
    })
  })

  it('gives the reason of the server where nothing was compared', () => {
    const reason = 'The reading cannot be compared. The server log says why.'
    expect(words({ read_at: ago(MINUTE), differs: 0, reason })).toEqual({ text: 'Sent to device, not checked', title: reason })
    expect(words({ differs: 0, reason }).text).toBe('Sent to device, not checked')
  })

  it('says "None" without saved settings', () => {
    expect(words(undefined, { desired_config: '{}' }).text).toBe('None')
  })

  it('lists the words in the order the column sorts them', () => {
    const inOrder = [
      device(undefined, { config_applied: false }),
      device({ read_at: ago(MINUTE), differs: 1 }),
      device(undefined, { check_failed: { at: ago(MINUTE), reason: 'no_answer' } }),
      device(),
      device({ read_at: ago(2 * DAY), differs: 0 }),
      device({ differs: 0, reason: 'why' }),
      device({ read_at: ago(MINUTE), differs: 0 }),
      device(undefined, { desired_config: '' })
    ]
    expect(inOrder.map((d) => settingsKind(d, NOW))).toEqual(SETTINGS_ORDER)
  })
})

describe('the age of a reading', () => {
  it.each([
    [-5 * MINUTE, 'just now'],
    [0, 'just now'],
    [MINUTE - 1, 'just now'],
    [MINUTE, '1 minute ago'],
    [2 * MINUTE, '2 minutes ago'],
    [HOUR - 1, '59 minutes ago'],
    [HOUR, '1 hour ago'],
    [2 * HOUR, '2 hours ago'],
    [DAY - 1, '23 hours ago'],
    [DAY, '1 day ago'],
    [40 * DAY, '40 days ago']
  ])('after %d ms reads "%s"', (ms, text) => {
    expect(ageOf(ago(ms), NOW)).toBe(text)
  })
})
