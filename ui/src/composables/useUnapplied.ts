import { reactive } from 'vue'

// What was saved for a device since the last apply that answered "yes": 'saved' where the server says so, 'sent'
// where it is not known whether the router has it, and 'unsure' where an apply ran and it is not known how it
// ended. The router's mark speaks of the address only, so the page does not take it for them. Kept while the web
// page is open; one apply puts everything into effect.
type Unapplied = 'saved' | 'sent' | 'unsure'
const since = reactive(new Map<number, { what: Unapplied; save: number }>())
let saves = 0

export const unappliedOf = (deviceId: number) => since.get(deviceId)?.what
export const markUnapplied = (deviceId: number, what: Unapplied) => since.set(deviceId, { what, save: ++saves })
export const forgetUnapplied = () => since.clear()

// An apply covers what was saved before it started, not what is saved while it runs. Call this at its start,
// and what it returns at its end: true where it answered "yes", false where it is not known how it ended.
export function applyStarted(deviceId: number) {
  const until = saves
  return (yes: boolean) => {
    since.forEach((mark, id) => {
      if (mark.save > until) return
      if (yes) since.delete(id)
      else mark.what = 'unsure'
    })
    if (!yes && !since.has(deviceId)) since.set(deviceId, { what: 'unsure', save: until })
  }
}

// What a dialog sent for a device and waits for. It outlives the dialog: a page that was left and opened again
// waits for it, so nothing is sent a second time beside it.
const sending = new Map<number, Promise<void>>()
export const sendingFor = (deviceId: number) => sending.get(deviceId)
export function sendFor(deviceId: number, work: () => Promise<void>) {
  const sent = work().finally(() => sending.delete(deviceId))
  sending.set(deviceId, sent)
  return sent
}
