import api from './client'
import type { APIResponse } from './types'

// What the server found when it tested the router of its settings.
export type RouterResult =
  | 'not_configured' | 'no_answer' | 'certificate' | 'key_refused' | 'no_right'
  | 'no_network' | 'range_outside' | 'pool_overlap' | 'unreadable' | 'ok'

// What the router reserves for one device. A device that is not listed has no reservation.
export interface DeviceReservation {
  device_id: number
  ip: string
  hostname: string
  address_differs: boolean
  hostname_differs: boolean
}

export interface Reservations {
  configured: boolean
  reservations: DeviceReservation[]
}

export async function getReservations(): Promise<Reservations> {
  const res = await api.get<APIResponse<Reservations>>('/dhcp/reservations')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'No reservations')
  }
  return res.data.data
}

export interface ReservationValues {
  ip: string
  hostname: string
  description: string
}

// What the router holds for one device, and what could be saved.
export interface ReservationState {
  configured: boolean
  blocked: '' | 'no_mac' | 'kea_off' | 'kea_own_file' | 'kea_stopped' | 'range_unusable'
  reservation: ReservationValues | null
  proposal: ReservationValues | null
  elsewhere: { network: string; ip: string }[]
  hostname_unusable: boolean
  device_address: string
  in_effect?: 'yes' | 'unknown'
  used?: 'yes' | 'no' | 'unknown'
  range_start?: string
  range_end?: string
}

export interface ReservationSaved {
  saved: 'yes' | 'no' | 'unknown'
  why: string
  router_text: string
  state: ReservationState | null
}

export interface RouterApplied {
  applied: 'yes' | 'no' | 'unknown'
  why: '' | 'key_refused' | 'no_right' | 'failed'
  service: 'running' | 'stopped' | 'unknown'
}

// The page waits longer than the server, or it would call an answer unknown that was on its way. A read takes up
// to 10 seconds, and a save reads the router, writes and reads it again. An apply restarts the DHCP service, and
// the server waits for that; it gives up after two minutes.
const READ_TIMEOUT = 15000
const SAVE_TIMEOUT = 45000
const APPLY_TIMEOUT = 130000

function data<T>(res: { data: APIResponse<T> }): T {
  if (!res.data.success || !res.data.data) throw new Error(res.data.error?.message || 'No result')
  return res.data.data
}

export async function getDeviceReservation(id: number): Promise<ReservationState> {
  return data(await api.get<APIResponse<ReservationState>>(`/devices/${id}/reservation`, { timeout: READ_TIMEOUT }))
}

export async function saveDeviceReservation(
  id: number, shown: ReservationValues | null, wanted: ReservationValues,
): Promise<ReservationSaved> {
  return data(await api.put<APIResponse<ReservationSaved>>(
    `/devices/${id}/reservation`, { shown, wanted }, { timeout: SAVE_TIMEOUT },
  ))
}

export async function applyRouter(): Promise<RouterApplied> {
  return data(await api.post<APIResponse<RouterApplied>>('/dhcp/router/apply', undefined, { timeout: APPLY_TIMEOUT }))
}

export async function testRouter(): Promise<RouterResult> {
  const res = await api.get<APIResponse<{ result: RouterResult }>>('/dhcp/router/test')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'No result')
  }
  return res.data.data.result
}
