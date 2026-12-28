import api from './client'
import { DEVICE_CALL_TIMEOUT_MS } from './deviceCallTimeout'
import type { APIResponse } from './types'

// One firmware as the device names it. A first generation device has the build id as its version.
export interface FirmwareVersion {
  version: string
  build?: string
}

export interface Firmware extends FirmwareVersion {
  // The MAC of the record whose device was asked.
  mac: string
  updating: boolean
  offered?: FirmwareVersion
  // offered is the version in Shelly's list, for this model; the device offers none itself.
  from_list?: boolean
  model?: string
  // Shelly's list was needed and could not be read.
  list_unread?: boolean
}

// check also asks the device to look for newer firmware, which can make it ask Shelly's servers.
export async function readFirmware(id: number | string, check: boolean): Promise<Firmware> {
  const res = await api.get<APIResponse<Firmware>>(`/devices/${id}/firmware`, {
    params: check ? { check: true } : undefined,
    timeout: DEVICE_CALL_TIMEOUT_MS,
  })
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to read the firmware')
  }
  return res.data.data
}

// mac and from are the device and the version the person agreed to leave; the server refuses when the record
// or the device has another by now.
export async function startFirmwareUpdate(
  id: number | string, mac: string, from: string, version: string, fromList = false,
): Promise<void> {
  const res = await api.post<APIResponse<{ status: string }>>(`/devices/${id}/firmware/update`,
    { mac, from, version, from_list: fromList || undefined }, { timeout: DEVICE_CALL_TIMEOUT_MS })
  if (!res.data.success) {
    throw new Error(res.data.error?.message || 'Failed to start the update')
  }
}
