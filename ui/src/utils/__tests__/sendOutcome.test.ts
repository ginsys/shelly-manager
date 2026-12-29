import { describe, it, expect } from 'vitest'
import { sendAnswered, sendFailed } from '../sendOutcome'

const NOTHING = 'Nothing was written to the device; it keeps what it has.'
const MATCHES = 'to the device. What the device shows matches.'
const UNCONFIRMED = 'Not known whether the device took it: it may have changed network and has not answered since. ' +
  'Find it on its new network. Read the device again and look at the table.'
const NOT_CONFIRMED = 'The device did not confirm all of it:'
const STILL = 'but Shelly Manager still counts these settings as not sent. Send again.'

const REFUSED = 'MQTT Settings: the device did not confirm the write'
const DIFFERS = 'MQTT Settings › Server: wanted a, the device has b.'

// The server's warnings on a send that needs a restart, and what stands under a result with and without one.
const ASKED = ['Device reboot required to take effect', 'Other']
const RESTARTED = ['The device was restarted.', 'Other']

// Every end of an answered send, each after a save and without one. applied and failed are the server's counts.
// after: the text when a save went before; alone: from "Send to device".
const ANSWERED = [
  { end: 'success', success: true, applied: 2, failed: 0, failures: [], kind: 'success', alone: `Sent ${MATCHES}`, after: `Saved here and sent ${MATCHES}`, lines: [], warnings: RESTARTED },
  { end: 'success, nothing set here', success: true, applied: 0, failed: 0, failures: [], kind: 'success', alone: NOTHING, after: `Saved here. ${NOTHING}`, lines: [], warnings: RESTARTED },
  { end: 'nothing set here, edited elsewhere meanwhile', success: false, applied: 0, failed: 0, failures: [], kind: 'failed', alone: NOTHING, after: `Saved here. ${NOTHING}`, lines: [], warnings: RESTARTED },
  { end: 'edited elsewhere meanwhile', success: false, applied: 2, failed: 0, failures: [], kind: 'failed', alone: `Sent, ${STILL}`, after: `Saved here and sent, ${STILL}`, lines: [], warnings: RESTARTED },
  { end: 'read back differs', success: false, applied: 2, failed: 0, failures: [DIFFERS], kind: 'failed', alone: 'Sent, but reading the device back does not match:', after: 'Saved here and sent, but reading the device back does not match:', lines: [DIFFERS], warnings: RESTARTED },
  { end: 'nothing written, read back differs', success: false, applied: 0, failed: 0, failures: [DIFFERS], kind: 'failed', alone: 'Nothing was written to the device, and reading it back does not match:', after: 'Saved here. Nothing was written to the device, and reading it back does not match:', lines: [DIFFERS], warnings: RESTARTED },
  { end: 'every write failed',success: false, applied: 0, failed: 1, failures: [REFUSED], kind: 'failed', alone: NOT_CONFIRMED, after: `Saved here. ${NOT_CONFIRMED}`, lines: [REFUSED], warnings: ASKED },
  { end: 'one write of several failed', success: false, applied: 2, failed: 1, failures: [REFUSED], kind: 'failed', alone: NOT_CONFIRMED, after: `Saved here. ${NOT_CONFIRMED}`, lines: [REFUSED], warnings: ASKED },
  { end: 'unconfirmed', success: false, unconfirmed: true, applied: 2, failed: 0, failures: [], kind: 'unconfirmed', alone: UNCONFIRMED, after: `Saved here. ${UNCONFIRMED}`, lines: [], warnings: ASKED },
  { end: 'unconfirmed after a failed write', success: false, unconfirmed: true, applied: 0, failed: 1, failures: [REFUSED], kind: 'unconfirmed', alone: UNCONFIRMED, after: `Saved here. ${UNCONFIRMED}`, lines: [REFUSED], warnings: ASKED },
]

// An error answer. The server writes nothing before it sends one of the first seven.
const NOT_SENT = [400, 401, 403, 404, 422, 429, 501]
const UNKNOWN = [409, 500, 502, 504]

describe('what came of a send (ginsys/shelly-manager#1067)', () => {
  it('says nothing was sent to a device that did not answer before the first write, after a save too', () => {
    const silent = { response: { status: 504, data: { error: { message: 'x', details: 'no_answer' } } } }

    expect(sendFailed(silent, true)).toEqual(
      { kind: 'failed', text: 'Saved here. Not sent to the device: the device did not answer.', lines: [], warnings: [] })
  })

  it.each(ANSWERED.flatMap((row) => [false, true].map((saved) => ({ ...row, saved }))))('answered: $end, after a save: $saved', (row) => {
    const end = sendAnswered({
      success: row.success, unconfirmed: row.unconfirmed, applied_count: row.applied, failed_count: row.failed,
      failures: row.failures, requires_reboot: true, warnings: ASKED,
    }, row.saved)

    expect(end).toEqual({ kind: row.kind, text: row.saved ? row.after : row.alone, lines: row.lines, warnings: row.warnings })
  })

  // The server says why in a warning: it could not store the time of the send (ginsys/shelly-manager#1112).
  it('keeps the warning that says why, where the end time of a send could not be stored', () => {
    const why = 'The time of this send could not be stored; the device stays pending. Send the settings again.'

    const end = sendAnswered({ success: false, applied_count: 2, failed_count: 0, warnings: [why] }, false)

    expect(end).toEqual({ kind: 'failed', text: `Sent, ${STILL}`, lines: [], warnings: [why] })
  })

  it('drops the server line that repeats "unconfirmed"', () => {
    const end = sendAnswered({ success: false, unconfirmed: true, applied_count: 1, failed_count: 0, warnings: ['Applied, unconfirmed: no answer', 'Keep an eye on it'] }, false)

    expect(end.warnings).toEqual(['Keep an eye on it'])
  })

  it('leaves every other line of the server as it is', () => {
    const lines = ['mqtt: something this page does not know', 'the device refused the write: mqtt']

    expect(sendAnswered({ success: false, applied_count: 1, failed_count: 2, failures: lines }, false).lines).toEqual(lines)
  })

  const refused = (status: number) => ({ isAxiosError: true, response: { status, data: { error: { message: 'No.' } } } })
  const notKnown = (reason: string) => `Not known whether the device took it: ${reason}. Read the device again and look at the table.`
  const ERRORS = [
    ...NOT_SENT.map((status) => ({ error: `a ${status}`, thrown: refused(status), kind: 'failed', text: 'Not sent to the device: No.' })),
    ...UNKNOWN.map((status) => ({ error: `a ${status}`, thrown: refused(status), kind: 'unconfirmed', text: notKnown('No') })),
    { error: 'no answer', thrown: { isAxiosError: true, message: 'timeout of 130000ms exceeded' }, kind: 'unconfirmed', text: notKnown('no answer came back') },
    { error: 'an answer that is not the API\'s', thrown: new Error('Failed to apply config'), kind: 'unconfirmed', text: notKnown('Failed to apply config') },
  ]

  it.each(ERRORS.flatMap((row) => [false, true].map((saved) => ({ ...row, saved }))))('not answered with a result: $error, after a save: $saved', (row) => {
    const text = `${row.saved ? 'Saved here. ' : ''}${row.text}`

    expect(sendFailed(row.thrown, row.saved)).toEqual({ kind: row.kind, text, lines: [], warnings: [] })
  })
})
