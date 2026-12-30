import api from './client'
import { DEVICE_CALL_TIMEOUT_MS } from './deviceCallTimeout'
import type { APIResponse, Device, Metadata } from './types'
import type { ComparisonLine, NotSent } from './configNew'
import type { ConfigSchema } from './typedConfig'

export interface ListDevicesParams {
  page?: number
  pageSize?: number
  // Every device in one answer: neither `page` nor `page_size` is sent, which the server reads as no paging.
  all?: boolean
}

export interface ListDevicesResult {
  items: Device[]
  meta?: Metadata
}

export async function listDevices(params: ListDevicesParams = {}): Promise<ListDevicesResult> {
  const { page = 1, pageSize = 25, all = false } = params
  const res = await api.get<APIResponse<{ devices: Device[] }>>('/devices', {
    params: all ? {} : { page, page_size: pageSize },
  })
  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to load devices'
    throw new Error(msg)
  }
  return {
    items: res.data.data?.devices || [],
    meta: res.data.meta,
  }
}

// A device whose last reading differs from what was sent to it, or that waits for a send.
export interface DifferingDevice {
  id: number
  name: string
  // 'run': as a drift run found it, then.
  kind: 'drifted' | 'not_sent' | 'run'
  // Of a drift run: no record stands for the device any more.
  gone?: boolean
  // Null: no reading is compared.
  read_at: string | null
  // The reading is not newer than the last send.
  before_send?: boolean
  // Why nothing could be compared.
  reason?: string
  // What a send leaves out.
  not_sent?: NotSent
  differs: number
  // Only the lines that differ.
  lines: ComparisonLine[]
  // The key of this device's settings schema in `schemas`.
  schema: string
}

export interface DeviceDifferences {
  devices: DifferingDevice[]
  schemas: Record<string, ConfigSchema>
  // The sent devices that could not be compared.
  not_compared: number
}

export async function getDeviceDifferences(): Promise<DeviceDifferences> {
  const res = await api.get<APIResponse<DeviceDifferences>>('/devices/differences')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to load the differences')
  }
  return res.data.data
}

export async function getDevice(id: number | string, signal?: AbortSignal): Promise<Device> {
  const res = await api.get<APIResponse<Device>>(`/devices/${id}`, { signal })
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Device not found'
    throw new Error(msg)
  }
  return res.data.data
}

// A refused save carries the server's reason in the body; show it rather than the status line. The
// error stays the same object, with the response that an error panel reads.
function withServerReason(e: any): unknown {
  const error = e?.response?.data?.error
  if (error?.message) {
    e.message = typeof error.details === 'string' ? `${error.message}: ${error.details}` : error.message
  }
  return e
}

export async function createDevice(data: Partial<Device>): Promise<Device> {
  try {
    const res = await api.post<APIResponse<Device>>('/devices', data)
    if (!res.data.success || !res.data.data) {
      const msg = res.data.error?.message || 'Failed to create device'
      throw new Error(msg)
    }
    return res.data.data
  } catch (e: any) {
    throw withServerReason(e)
  }
}

// Send the updated_at that the device was read with. The server refuses the save with a 409 when
// the device changed after that read, so a save never puts old data over a newer one.
export async function updateDevice(id: number | string, data: Partial<Device>): Promise<Device> {
  try {
    const res = await api.put<APIResponse<Device>>(`/devices/${id}`, data)
    if (!res.data.success || !res.data.data) {
      const msg = res.data.error?.message || 'Failed to update device'
      throw new Error(msg)
    }
    return res.data.data
  } catch (e: any) {
    throw withServerReason(e)
  }
}

// The login the manager uses to reach the device. An empty username turns device auth off. A
// password equal to the mask the device routes show keeps the stored one.
export interface DeviceLogin {
  username: string
  password: string
}

export async function updateDeviceAuth(id: number | string, login: DeviceLogin): Promise<void> {
  try {
    const res = await api.put<APIResponse<{ status: string }>>(`/devices/${id}/config/auth`, login)
    if (!res.data.success) {
      throw new Error(res.data.error?.message || 'Failed to save the device login')
    }
  } catch (e: any) {
    // A 400 or 404 carries the server's reason in the body; show it rather than the status line.
    const message = e?.response?.data?.error?.message
    if (message) throw new Error(message)
    throw e
  }
}

export async function deleteDevice(id: number | string): Promise<void> {
  const res = await api.delete<APIResponse<void>>(`/devices/${id}`)
  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to delete device'
    throw new Error(msg)
  }
}

export interface DeviceControlRequest {
  action: 'on' | 'off' | 'toggle' | 'reboot'
  params?: Record<string, any>
}

export async function controlDevice(id: number | string, request: DeviceControlRequest, signal?: AbortSignal): Promise<any> {
  // The server may wait for the device up to its own deadline, and its answer says whether the
  // command went out.
  const res = await api.post<APIResponse<any>>(`/devices/${id}/control`, request, { signal, timeout: DEVICE_CALL_TIMEOUT_MS })
  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to control device'
    throw new Error(msg)
  }
  return res.data.data
}

export interface DeviceStatus {
  online: boolean
  lastSeen?: string
  uptime?: number
  temperature?: number
  cloud?: { enabled: boolean; connected: boolean }
  wifi?: { connected?: boolean; ssid?: string; rssi?: number }
  mqtt?: { connected: boolean }
  switches?: { id: number; output: boolean; temperature?: number }[]
}

export async function getDeviceStatus(id: number | string, signal?: AbortSignal): Promise<DeviceStatus> {
  // A live read: the server may wait for the device up to its own deadline.
  const res = await api.get<APIResponse<DeviceStatus>>(`/devices/${id}/status`, { signal, timeout: DEVICE_CALL_TIMEOUT_MS })
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to get device status'
    throw new Error(msg)
  }
  return res.data.data
}

// A value the device does not report is absent.
export interface DeviceEnergy {
  timestamp?: string
  power?: number
  voltage?: number
  current?: number
  total?: number
  total_returned?: number
  pf?: number
}

export async function getDeviceEnergy(id: number | string, channel: number = 0, signal?: AbortSignal): Promise<DeviceEnergy> {
  const res = await api.get<APIResponse<DeviceEnergy>>(`/devices/${id}/energy`, {
    params: { channel },
    signal,
    timeout: DEVICE_CALL_TIMEOUT_MS,
  })
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to get energy metrics'
    throw new Error(msg)
  }
  return res.data.data
}

export function isAbortError(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'AbortError') return true
  if (err instanceof Error && err.name === 'CanceledError') return true
  return false
}
