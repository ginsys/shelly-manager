// The session that sets up every new device an agent sees, one at a time. No answer holds a password.
import api from './client'
import type { APIResponse } from './types'

export type SessionDeviceState =
  | 'waiting'
  | 'setting_up'
  | 'done'
  | 'sending'
  | 'configured'
  | 'partly'
  | 'not_seen'
  | 'failed'
  | 'not_known'
  | 'in_list'
  // Of a session that asks before each device.
  | 'asking'
  | 'skipped'

export interface SessionDevice {
  id: number
  network: string
  model: string
  mac?: string
  state: SessionDeviceState
  reason?: string
  // The device of the list that the row is about.
  deviceId?: number
  // Something was chosen for the device and dropped before it had it.
  typedRemoved?: boolean
  // How the reservation of an address on the router ended, as a sentence.
  reservation?: string
  // The DHCP service of the router did not run after that work: it can be down for the whole network.
  dhcpDown?: boolean
}

// What a person changes for one device of a session. A field that is left out is as in the template.
export interface SessionChoice {
  name?: string
  templateId?: number
  wifiName?: string
  wifiPassword?: string
  loginName?: string
  loginPassword?: string
}

export interface ProvisioningSession {
  id: number
  templateName: string
  wifiName: string
  loginSet: boolean
  // Each new device waits for a press. Absent from a server that is older than the page.
  asks?: boolean
  // Reserves an address on the router for each new device. Absent from an older server.
  reserve?: boolean
  agentId?: string
  running: boolean
  startedAt: string
  endedAt?: string
  endReason?: string
  warnings: string[]
  devices: SessionDevice[]
}

// A device of the list that a session set up.
export interface SetUpDevice {
  deviceId: number
  name: string
  hostname: string
  model: string
  state: 'configured' | 'partly'
  // The version of the record that a new name is saved over.
  updatedAt: string
}

export interface SessionAnswer {
  // Absent from a server that is older than the page.
  devicesSetUp?: SetUpDevice[]
  // The running session, else the last one, else null.
  session: ProvisioningSession | null
  // Why no session can work on this server.
  cannotStart?: string
  // Why no agent could work for one now. A running session says it in its warnings.
  agentWarning?: string
  // The server has a router to reserve addresses on.
  canReserve?: boolean
}

function answer(body: APIResponse<SessionAnswer>, failure: string): SessionAnswer {
  if (!body.success || !body.data) throw new Error(body.error?.message || failure)
  return body.data
}

export async function getSession(): Promise<SessionAnswer> {
  const res = await api.get<APIResponse<SessionAnswer>>('/provisioning/session')
  return answer(res.data, 'Failed to load the provisioning session')
}

export async function startSession(templateId: number, ask: boolean, reserve = false): Promise<SessionAnswer> {
  // Asking has a route of its own: an older server refuses it, where it would drop a field in silence.
  // Both routes are written out: the route contract test reads them.
  // Reserving is a field: an older server drops it, and the page reads that from the answer.
  const body = reserve ? { templateId, reserve } : { templateId }
  const res = ask
    ? await api.post<APIResponse<SessionAnswer>>('/provisioning/session/ask', body)
    : await api.post<APIResponse<SessionAnswer>>('/provisioning/session', body)
  return answer(res.data, 'Failed to start the session')
}

export async function setUp(deviceId: number): Promise<SessionAnswer> {
  const res = await api.post<APIResponse<SessionAnswer>>(`/provisioning/session/devices/${deviceId}/set-up`, {})
  return answer(res.data, 'Failed to set the device up')
}

// A route of its own: an older server refuses it, where set-up would drop the values in silence.
export async function setUpWith(deviceId: number, choice: SessionChoice): Promise<SessionAnswer> {
  const res = await api.post<APIResponse<SessionAnswer>>(
    `/provisioning/session/devices/${deviceId}/set-up-with`,
    choice,
  )
  return answer(res.data, 'Failed to set the device up')
}

export async function skip(deviceId: number): Promise<SessionAnswer> {
  const res = await api.post<APIResponse<SessionAnswer>>(`/provisioning/session/devices/${deviceId}/skip`, {})
  return answer(res.data, 'Failed to skip the device')
}

export async function stopSession(): Promise<SessionAnswer> {
  // Empty-body POST: pass {} so axios emits Content-Type, which the server asks for.
  const res = await api.post<APIResponse<SessionAnswer>>('/provisioning/session/stop', {})
  return answer(res.data, 'Failed to stop the session')
}

export async function setUpAgain(deviceId: number): Promise<SessionAnswer> {
  const res = await api.post<APIResponse<SessionAnswer>>(`/provisioning/session/devices/${deviceId}/set-up-again`, {})
  return answer(res.data, 'Failed to set the device up again')
}

export async function lookAgain(deviceId: number): Promise<SessionAnswer> {
  const res = await api.post<APIResponse<SessionAnswer>>(`/provisioning/session/devices/${deviceId}/look-again`, {})
  return answer(res.data, 'Failed to look for the device again')
}
