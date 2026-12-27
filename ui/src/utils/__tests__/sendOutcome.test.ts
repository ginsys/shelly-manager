import { describe, it, expect } from 'vitest'
import { sendAnswered, sendFailed } from '../sendOutcome'

const answer = (more: Record<string, unknown>) => ({ success: false, applied_count: 0, failed_count: 0, ...more })

describe('what came of a send (ginsys/shelly-manager#1067)', () => {
  it.each([
    [false, 'Sent to the device. What the device shows matches.'],
    [true, 'Saved here and sent to the device. What the device shows matches.'],
  ])('says a success, after a save: %s', (afterSave, text) => {
    expect(sendAnswered(answer({ success: true, applied_count: 2 }), afterSave)).toMatchObject({ kind: 'success', text })
  })

  it.each([
    [false, 'Nothing was written to the device; it keeps what it has.'],
    [true, 'Saved here. Nothing was written to the device; it keeps what it has.'],
  ])('does not say "sent" where nothing was written, after a save: %s', (afterSave, text) => {
    expect(sendAnswered(answer({ success: true }), afterSave)).toMatchObject({ kind: 'success', text })
  })

  it('never says "sent" where it is not known, and drops the server line that says the same', () => {
    const end = sendAnswered(answer({ unconfirmed: true, warnings: ['Applied, unconfirmed: no answer', 'Keep an eye on it'] }), false)

    expect(end.kind).toBe('unconfirmed')
    expect(end.text).toContain('Not known whether the device took it')
    expect(end.text.toLowerCase()).not.toContain('sent')
    expect(end.warnings).toEqual(['Keep an eye on it'])
  })

  it('says that the device was restarted in place of the line that asks for a restart', () => {
    const end = sendAnswered(answer({ success: true, requires_reboot: true, warnings: ['Device reboot required to take effect', 'Other'] }), false)

    expect(end.warnings).toEqual(['The device was restarted.', 'Other'])
  })

  it('keeps that line where a write failed, for then there was no restart', () => {
    const end = sendAnswered(answer({ failed_count: 1, requires_reboot: true, warnings: ['Device reboot required to take effect'] }), false)

    expect(end.warnings).toEqual(['Device reboot required to take effect'])
  })

  it.each([
    [{ failed_count: 1 }, 'The device did not confirm all of it:'],
    [{ failures: ['mqtt.server differs'] }, 'Sent, but reading the device back does not match:'],
    [{}, 'Sent, but the settings changed here meanwhile. Send again.'],
  ])('says what did not work of %j', (more, text) => {
    expect(sendAnswered(answer(more), false)).toMatchObject({ kind: 'failed', text })
  })

  const refused = (status: number) => ({ isAxiosError: true, response: { status, data: { error: { message: 'No.' } } } })

  it.each([400, 401, 403, 404, 422, 429, 501])('says "not sent" for a %i', (status) => {
    expect(sendFailed(refused(status), false)).toMatchObject({ kind: 'failed', text: 'Not sent to the device: No.' })
  })

  it.each([409, 500, 502, 504])('says "not known" for a %i', (status) => {
    expect(sendFailed(refused(status), false).kind).toBe('unconfirmed')
  })
})
