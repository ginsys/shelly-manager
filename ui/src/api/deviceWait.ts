import api from './client'
import type { APIResponse } from './types'

// A wait for one device to wake, as the server answers it. The times are Unix milliseconds.
export interface DeviceWait {
  // The saved settings are sent at the next answer. Without it the device is only read.
  send: boolean
  since: number
  until: number
  // The device answered and the job runs.
  running: boolean
  woke_at?: number
  // A job did not finish: the device went silent, or the server that ran it is gone.
  cut_at?: number
  ended_at?: number
  reason?: 'done' | 'failed' | 'not_asked' | 'stopped' | 'timed_out'
  message?: string
  // What the ordinary Send or Read would have answered.
  answer?: { status: number; body: any }
}

type Answer = APIResponse<{ wait: DeviceWait | null }>

function waitOf(body: Answer): DeviceWait | null {
  if (!body.success || !body.data) throw new Error(body.error?.message || 'Unknown error')
  return body.data.wait
}

export async function getDeviceWait(id: number | string, signal?: AbortSignal): Promise<DeviceWait | null> {
  return waitOf((await api.get<Answer>(`/devices/${id}/wait`, { signal })).data)
}

export async function startDeviceWait(id: number | string, send: boolean): Promise<DeviceWait | null> {
  return waitOf((await api.post<Answer>(`/devices/${id}/wait`, { send })).data)
}

export async function stopDeviceWait(id: number | string): Promise<DeviceWait | null> {
  return waitOf((await api.delete<Answer>(`/devices/${id}/wait`)).data)
}
