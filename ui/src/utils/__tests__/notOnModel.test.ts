import { describe, it, expect } from 'vitest'
import type { KeptComparison } from '@/api/configNew'
import { everyDeviceLeftOutLine } from '../everyDevice'
import { notSentWords } from '../notSent'
import { sendAnswered } from '../sendOutcome'
import { deviceText, goesAlong, groupState, isNotSent, tableGroups } from '../settingsTable'
import { fitNotes } from '../templateFit'

// ginsys/shelly-manager#1190: a send leaves out what the model of the device does not have, and the pages say so.
describe('settings the model does not have (ginsys/shelly-manager#1190)', () => {
  const model = { model: ['LED Indicator'] }

  it('names them before and after a send', () => {
    expect(notSentWords(model, false)).toBe('Not on this model, so a send leaves it out: LED Indicator.')
    expect(notSentWords(model, true)).toBe('Not on this model, so not sent: LED Indicator.')
    expect(notSentWords({ model: ['LED Indicator', 'Roller Settings'] }, false)).toBe(
      'Not on this model, so a send leaves them out: LED Indicator, Roller Settings.')
  })

  it('stands beside what the firmware does not have', () => {
    expect(notSentWords({ ...model, settings: ['Eco mode'] }, true)).toBe(
      'Not on this model, so not sent: LED Indicator. This device does not have this setting, so it was not sent: ' +
      "Eco mode. A newer firmware may have it. Or take it out of the template or this device's own settings.")
  })

  const answer = { success: true, applied_count: 2, failed_count: 0, requires_reboot: false, not_sent: model }

  it('says after a send that the other settings match, but not where there are none', () => {
    expect(sendAnswered(answer, false).text).toBe(
      'Sent to the device. The other settings match. Not on this model, so not sent: LED Indicator.')

    const nothing = sendAnswered({ ...answer, applied_count: 0 }, false)
    expect(nothing.text).toBe('Nothing was written to the device. Not on this model, so not sent: LED Indicator.')
    expect(nothing.kind).toBe('success')
  })

  it('says in a template row that a send leaves them out', () => {
    const fit = {
      assigned: true, other_model: false, unknown_generation: false, blocked: [], already_refused: [],
      not_on_model: ['LED Indicator'],
    }
    expect(fitNotes(fit)).toEqual(['Not on this model: LED Indicator. A send leaves it out.'])
  })

  it('says on the card of every device where a send leaves one out', () => {
    expect(everyDeviceLeftOutLine({ name: 'LED Indicator', models: ['Shelly 1', 'Shelly 1PM'] }))
      .toBe('LED Indicator: not on Shelly 1 and Shelly 1PM; a send leaves it out there.')
    expect(everyDeviceLeftOutLine({ name: 'LED Indicator › Power Indication', models: ['Shelly Dimmer'] }))
      .toBe('Power Indication (LED Indicator): not on Shelly Dimmer; a send leaves it out there.')
  })

  it('marks the row of a value set here, counts no difference and sends nothing along', () => {
    const comparison: KeptComparison = {
      read_at: '2026-01-01T09:00:00Z',
      differs: 0,
      not_sent: model,
      lines: [{ path: 'led.power_indication', state: 'not_checked', why: 'not_on_model', set: false }],
    }
    const groups = tableGroups(null, comparison)
    const rows = groups.flatMap((group) => group.rows)

    expect(rows.map(isNotSent)).toEqual([true])
    expect(deviceText(rows[0])).toBe('Not on this model')
    expect(groupState(rows)).toBe('1 not sent')
    expect(goesAlong(null, comparison, [])).toEqual({ names: [], joins: false, unchecked: false })
  })
})
