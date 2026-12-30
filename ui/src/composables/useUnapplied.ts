import { reactive } from 'vue'

// What was saved for a device since the last apply that answered "yes": 'saved' where the server says so, and
// 'sent' where it is not known whether the router has it. The router's mark speaks of the address only, so the
// page does not take it for them. Kept while the web page is open; one apply puts everything into effect.
type Unapplied = 'saved' | 'sent'
const since = reactive(new Map<number, Unapplied>())

export const unappliedOf = (deviceId: number) => since.get(deviceId)
export const markUnapplied = (deviceId: number, what: Unapplied) => since.set(deviceId, what)
export const forgetUnapplied = () => since.clear()
