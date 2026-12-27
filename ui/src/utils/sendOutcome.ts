import type { ConfigApplyData } from '@/api/configNew'

// What came of a send, in words. "Sent" is said only where the server answered that it wrote.
export interface SendEnd {
  kind: 'success' | 'unconfirmed' | 'failed'
  text: string
  // What the device did not take or does not match, as the server names it, and the server's warnings.
  lines: string[]
  warnings: string[]
}

// The server answers these before it writes anything. A 409 is not one of them: a device with another MAC
// can answer after its new login was already written.
const NOT_SENT = [400, 401, 403, 404, 422, 429, 501]

const saidSaved = (saved: boolean) => (saved ? 'Saved here. ' : '')
const notKnown = (reason: string, saved: boolean) =>
  `${saidSaved(saved)}Not known whether the device took it: ${reason}. Read the device again and look at the table.`

// saved: the send followed a save, so the text says what became of both.
export function sendAnswered(result: ConfigApplyData, saved: boolean): SendEnd {
  const lines = result.failures ?? []
  let warnings = result.warnings ?? []
  if (result.unconfirmed) {
    return {
      kind: 'unconfirmed',
      text: notKnown('it may have changed network and has not answered since. Find it on its new network', saved),
      lines,
      // The server's own line on this says what the text says.
      warnings: warnings.filter((warning) => !warning.startsWith('Applied, unconfirmed')),
    }
  }
  // The server restarts a device only after a write without failures, and reads it back afterwards.
  if (result.requires_reboot && result.failed_count === 0) {
    warnings = ['The device was restarted.', ...warnings.filter((w) => !/^Device reboot (required|still owed)/.test(w))]
  }
  const sent = saved ? 'Saved here and sent' : 'Sent'
  if (result.success) {
    // Nothing set here any more, so nothing was written: the device keeps a setting that was removed.
    const text = result.applied_count === 0
      ? `${saidSaved(saved)}Nothing was written to the device; it keeps what it has.`
      : `${sent} to the device. What the device shows matches.`
    return { kind: 'success', text, lines: [], warnings }
  }
  // A write whose reply was lost counts as failed too, so "did not take" could be false.
  const text = result.failed_count > 0 ? `${saidSaved(saved)}The device did not confirm all of it:`
    : lines.length > 0 ? `${sent}, but reading the device back does not match:`
      : `${sent}, but the settings changed here meanwhile. Send again.`
  return { kind: 'failed', text, lines, warnings }
}

export function sendFailed(error: any, saved: boolean): SendEnd {
  const status = error?.response?.status
  const reason = String(error?.response?.data?.error?.message ||
    (error?.isAxiosError && !error.response ? 'no answer came back' : error?.message) || 'unknown error').replace(/\.$/, '')
  return NOT_SENT.includes(status)
    ? { kind: 'failed', text: `${saidSaved(saved)}Not sent to the device: ${reason}.`, lines: [], warnings: [] }
    : { kind: 'unconfirmed', text: notKnown(reason, saved), lines: [], warnings: [] }
}

// A read started while the save ran.
export const notSentWhileRead: SendEnd = {
  kind: 'failed', text: 'Saved here. Not sent: the device is being read.', lines: [], warnings: [],
}
