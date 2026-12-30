import { shallowRef } from 'vue'
import { getReservations, type DeviceReservation } from '@/api/dhcp'
import { errorEnvelopeCode } from '@/api/errorBody'

// What the newest read of the router's reservations gave. A router that could not be read is never
// taken for one without reservations.
export type ReservationRead =
  | { state: 'pending' | 'not_set_up' | 'no_answer' | 'failed' | 'unknown' }
  | { state: 'read'; byDevice: Map<number, DeviceReservation> }

const WORDS = {
  pending: 'Reading the router…',
  not_set_up: 'Not set up',
  no_answer: 'The router does not answer',
  failed: 'Could not read the router. See Test under Admin.',
  unknown: 'Could not read the reservations.',
} as const

// What is shown for one device: the first line, and under it what differs from the device.
export function reservationLines(read: ReservationRead, deviceId: number): string[] {
  if (read.state !== 'read') return [WORDS[read.state]]
  const reserved = read.byDevice.get(deviceId)
  if (!reserved) return ['No reservation']
  const lines = [reserved.ip]
  if (reserved.address_differs) lines.push('another address than the device has')
  if (reserved.hostname_differs) lines.push(`another host name: ${reserved.hostname}`)
  return lines
}

// What one cell of the device list says of the router: a mark where it holds the value that the cell
// shows, a second line where it holds another one.
export function reservationCells(read: ReservationRead, device: { id: number; ip?: string; hostname?: string }) {
  const reserved = read.state === 'read' ? read.byDevice.get(device.id) : undefined
  const cell = (held: string | undefined, same: boolean, label: string) =>
    ({ mark: !!held && same, line: held && !same ? `${label}: ${held}` : '' })
  return {
    // The address of a device can carry a port, which a reservation has not.
    ip: cell(reserved?.ip, reserved?.ip === device.ip?.replace(/:\d+$/, ''), 'Reserved'),
    hostname: cell(reserved?.hostname,
      reserved?.hostname.toLowerCase() === device.hostname?.toLowerCase(), 'On the router'),
  }
}

async function read(): Promise<ReservationRead> {
  try {
    const answer = await getReservations()
    if (!answer.configured) return { state: 'not_set_up' }
    return { state: 'read', byDevice: new Map(answer.reservations.map((r) => [r.device_id, r])) }
  } catch (e: any) {
    const code = await errorEnvelopeCode(e?.response?.data)
    // Only the router's own codes say that there is a router.
    if (code === 'ROUTER_NO_ANSWER') return { state: 'no_answer' }
    return { state: code === 'ROUTER_READ_FAILED' ? 'failed' : 'unknown' }
  }
}

// A router is optional. A page says something of one only where the server is known to have one.
export const hasRouter = (read: ReservationRead) => ['read', 'no_answer', 'failed'].includes(read.state)

export function useReservations() {
  const reservations = shallowRef<ReservationRead>({ state: 'pending' })
  // Only the newest read lands: an older answer can arrive after it.
  let latest = 0
  async function loadReservations() {
    const mine = ++latest
    const answer = await read()
    if (mine === latest) reservations.value = answer
  }
  return { reservations, loadReservations }
}
