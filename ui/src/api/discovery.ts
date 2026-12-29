import api from './client'
import type { APIResponse } from './types'

export type SearchProblemReason =
  | 'login_needed'
  | 'login_refused'
  | 'stored_login_refused'
  | 'no_answer'
  | 'read_failed'
  | 'not_saved'
  | 'no_address'

export interface SearchProblem {
  // 0 for a found device that could not be saved: it has no record.
  device_id: number
  name: string
  ip: string
  reason: SearchProblemReason
}

// The last search for devices or check of all devices, of any server on the database.
export interface DeviceSearch {
  kind?: 'search' | 'check'
  status: 'never' | 'running' | 'done' | 'stopped' | 'failed'
  phase?: 'scanning' | 'reading' | 'checking'
  ended_at?: string
  networks: string[]
  configured_networks: string[]
  found: number
  new: number
  read: number
  timed_out: boolean
  problems: SearchProblem[]
  // The base template whose login a search tries; absent without one.
  base_login_template?: string
  base_template_unreadable?: boolean
  // The switch of the search that the server starts by itself; absent where the server never does.
  automatic?: boolean
  last_search_at?: string
  // What a search last added or found at a new address.
  last_change?: { at: string; new: string[]; moved: { name: string; from: string; to: string }[] }
  // The last finished check of all devices.
  last_check?: { ended_at: string; found: number; problems: number }
  // The check that is done checked some devices and not all of them.
  some_devices?: boolean
}

export async function setSearchByItself(enabled: boolean): Promise<void> {
  const res = await api.put<APIResponse<unknown>>('/discover/automatic', { enabled })
  if (!res.data.success) {
    throw new Error(res.data.error?.message || 'The switch could not be saved.')
  }
}

export async function getDeviceSearch(): Promise<DeviceSearch> {
  const res = await api.get<APIResponse<DeviceSearch>>('/discover')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'The state of the search could not be read')
  }
  return res.data.data
}

// startDeviceCheck starts a check of the named devices, or of all devices where none are named: each
// is read, none is written to. It answers true when a search or a check was already running, so that
// nothing new started.
export async function startDeviceCheck(deviceIds?: number[]): Promise<boolean> {
  type Answer = APIResponse<{ already_running?: boolean }>
  const res = await (deviceIds
    ? api.post<Answer>('/devices/check', { device_ids: deviceIds })
    : api.post<Answer>('/devices/check'))
  if (!res.data.success) {
    throw new Error(res.data.error?.message || 'The check could not be started')
  }
  return res.data.data?.already_running === true
}

// startDeviceSearch starts a search, with the login to try on devices that ask for one. It answers
// true when a search was already running, so that nothing new started.
export async function startDeviceSearch(username: string, password: string): Promise<boolean> {
  try {
    const res = await api.post<APIResponse<{ already_running?: boolean }>>(
      '/discover',
      password ? { username, password } : {},
    )
    if (!res.data.success) {
      throw new Error(res.data.error?.message || 'The search could not be started')
    }
    return res.data.data?.already_running === true
  } catch (e: any) {
    // An axios error holds the request, and the request holds the password: pass on the text only.
    throw new Error(e?.response?.data?.error?.message || e?.message || 'The search could not be started')
  }
}
