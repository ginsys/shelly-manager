import type { ConfigApplyData } from '@/api/configNew'
import { notSentWords } from '@/utils/notSent'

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
// What to do then, on the Settings tab of the device. Another page says its own.
const LOOK = 'Read the device again and look at the table.'
const notKnown = (reason: string, saved: boolean, next: string) =>
  `${saidSaved(saved)}Not known whether the device took it: ${reason}. ${next}`

// saved: the send followed a save, so the text says what became of both.
export function sendAnswered(result: ConfigApplyData, saved: boolean, next = LOOK): SendEnd {
  const lines = result.failures ?? []
  let warnings = result.warnings ?? []
  const leftOut = notSentWords(result.not_sent, true)
  // Where the text does not say what was left out, it stands with the warnings.
  const besides = (kept: string[]) => (leftOut ? [leftOut, ...kept] : kept)
  if (result.unconfirmed) {
    return {
      kind: 'unconfirmed',
      text: notKnown('it may have changed network and has not answered since. Find it on its new network', saved, next),
      lines,
      // The server's own line on this says what the text says.
      warnings: besides(warnings.filter((warning) => !warning.startsWith('Applied, unconfirmed'))),
    }
  }
  // The server restarts a device only after a write without failures, and reads it back afterwards.
  if (result.requires_reboot && result.failed_count === 0) {
    warnings = ['The device was restarted.', ...warnings.filter((w) => !/^Device reboot (required|still owed)/.test(w))]
  }
  const sent = saved ? 'Saved here and sent' : 'Sent'
  // Nothing set here any more, so nothing was written: the device keeps a setting that was removed. Without a
  // success this is a send of nothing that an edit elsewhere overtook, which a warning of the server says.
  if (result.applied_count === 0 && result.failed_count === 0 && lines.length === 0) {
    const text = `${saidSaved(saved)}Nothing was written to the device${leftOut ? `. ${leftOut}` : '; it keeps what it has.'}`
    return { kind: result.success ? 'success' : 'failed', text, lines, warnings }
  }
  if (result.success) {
    const match = leftOut ? `The other settings match. ${leftOut}` : 'What the device shows matches.'
    return { kind: 'success', text: `${sent} to the device. ${match}`, lines: [], warnings }
  }
  // A write whose reply was lost counts as failed too, so "did not take" could be false.
  const text = result.failed_count > 0 ? `${saidSaved(saved)}The device did not confirm all of it:`
    : result.applied_count === 0 ? `${saidSaved(saved)}Nothing was written to the device, and reading it back does not match:`
    : lines.length > 0 ? `${sent}, but reading the device back does not match:`
      // Settings edited meanwhile, or the time of the send not stored; the server's warning says which.
      : `${sent}, but Shelly Manager still counts these settings as not sent. Send again.`
  return { kind: 'failed', text, lines, warnings: besides(warnings) }
}

// The server says the device gave no answer before the first write, so nothing was sent to it.
export const deviceSilent = (error: any): boolean => error?.response?.data?.error?.details === 'no_answer'

export function sendFailed(error: any, saved: boolean, next = LOOK): SendEnd {
  const status = error?.response?.status
  const silent = deviceSilent(error)
  const reason = silent ? 'the device did not answer' : String(error?.response?.data?.error?.message ||
    (error?.isAxiosError && !error.response ? 'no answer came back' : error?.message) || 'unknown error').replace(/\.$/, '')
  return silent || NOT_SENT.includes(status)
    ? { kind: 'failed', text: `${saidSaved(saved)}Not sent to the device: ${reason}.`, lines: [], warnings: [] }
    : { kind: 'unconfirmed', text: notKnown(reason, saved, next), lines: [], warnings: [] }
}

// A read started while the save ran.
export const notSentWhileRead: SendEnd = {
  kind: 'failed', text: 'Saved here. Not sent: the device is being read.', lines: [], warnings: [],
}
