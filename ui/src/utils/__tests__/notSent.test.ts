import { describe, it, expect } from 'vitest'
import { notSentWords } from '../notSent'
import { sendAnswered } from '../sendOutcome'
import { applyViewOf } from '@/api/bulkApply'

// ginsys/shelly-manager#1107: a setting the device does not report is not sent, and the page says so.
const THREE = { settings: ['Eco mode', 'Discoverable', 'CoIoT'], firmware: '1.5.6' }
const BEFORE = 'This device does not have these settings, so they are not sent: Eco mode, Discoverable, CoIoT. ' +
  "Its firmware is 1.5.6; a newer one may have them. Or take them out of the template or this device's own settings."
const AFTER = BEFORE.replace('are not sent', 'were not sent')

describe('settings the device does not have (ginsys/shelly-manager#1107)', () => {
  it('names them, with the firmware of the reading', () => {
    expect(notSentWords(THREE, false)).toBe(BEFORE)
    expect(notSentWords(THREE, true)).toBe(AFTER)
  })

  it('speaks of one setting as one, and without a firmware version', () => {
    expect(notSentWords({ settings: ['Eco mode'] }, false)).toBe(
      'This device does not have this setting, so it is not sent: Eco mode. ' +
      "A newer firmware may have it. Or take it out of the template or this device's own settings.")
  })

  it('says nothing where nothing was left out', () => {
    expect(notSentWords(undefined, true)).toBe('')
    expect(notSentWords({ settings: [] }, true)).toBe('')
  })

  const answer = { success: true, applied_count: 2, failed_count: 0, requires_reboot: false, not_sent: THREE }

  it('says after a send that the other settings match', () => {
    expect(sendAnswered(answer, false).text).toBe(`Sent to the device. The other settings match. ${AFTER}`)
    expect(sendAnswered(answer, true).text).toBe(`Saved here and sent to the device. The other settings match. ${AFTER}`)
  })

  it('says after a send of nothing else that nothing was written', () => {
    const end = sendAnswered({ ...answer, applied_count: 0 }, false)

    expect(end.text).toBe(`Nothing was written to the device. ${AFTER}`)
    expect(end.kind).toBe('success')
  })

  it('says it beside a failure too', () => {
    const end = sendAnswered({ ...answer, success: false, failed_count: 1, failures: ['Name: wanted a, the device has b.'] }, false)

    expect(end.warnings).toEqual([AFTER])
  })

  it('says it on a bulk entry, also on an applied one', () => {
    const row = { device_id: 1, status: 'applied' as const, stored: true, requires_reboot: false, not_sent: THREE }
    const view = applyViewOf({ total: 1, applied: 1, pending: 0, unconfirmed: 0, refused: 0, failed: 0, skipped: 0, results: [row] })

    // Not "written": where nothing else is set, nothing was.
    expect(view.rows[0].message).toBe(`The other settings match. ${AFTER}`)
  })

  it('claims no write on a pending bulk entry either', () => {
    const row = { device_id: 1, status: 'pending' as const, stored: true, requires_reboot: false, not_sent: THREE }
    const view = applyViewOf({ total: 1, applied: 0, pending: 1, unconfirmed: 0, refused: 0, failed: 0, skipped: 0, results: [row] })

    expect(view.rows[0].message).toBe(
      `The other settings match, but the device is not marked applied. The new settings are stored and the device stays pending. ${AFTER}`)
  })
})
