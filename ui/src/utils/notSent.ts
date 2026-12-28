import type { NotSent } from '@/api/configNew'

// The settings a send leaves out because the device does not report them, in words; empty where there are none.
// sent: after a send, else before one.
export function notSentWords(notSent: NotSent | null | undefined, sent: boolean): string {
  const names = notSent?.settings ?? []
  if (names.length === 0) return ''
  const one = names.length === 1
  const it = one ? 'it' : 'them'
  const were = one ? (sent ? 'it was' : 'it is') : (sent ? 'they were' : 'they are')
  const newer = notSent!.firmware
    ? `Its firmware is ${notSent!.firmware}; a newer one may have ${it}.`
    : `A newer firmware may have ${it}.`
  return `This device does not have ${one ? 'this setting' : 'these settings'}, so ${were} not sent: ` +
    `${names.join(', ')}. ${newer} Or take ${it} out of the template or this device's own settings.`
}
