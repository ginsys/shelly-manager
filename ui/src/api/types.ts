// Generic API response types matching backend standard format

import type { SearchProblemReason } from './discovery'

export interface PaginationMeta {
  page: number
  page_size: number
  total_pages: number
  has_next: boolean
  has_previous: boolean
}

export interface CacheInfo {
  cached: boolean
  cached_at?: string
  expires_at?: string
  ttl_seconds?: number
}

export interface Metadata {
  pagination?: PaginationMeta
  count?: number
  total_count?: number
  version?: string
  cache?: CacheInfo
}

export interface APIError {
  code: string
  message: string
  details?: unknown
}

export interface APIResponse<T> {
  success: boolean
  data?: T
  error?: APIError
  meta?: Metadata
  timestamp: string
  request_id?: string
}

// Domain types (subset)

export interface Device {
  id: number
  ip: string
  mac: string
  type: string
  name: string
  // The host name of the last reading that held one, and what a person typed about the device.
  hostname?: string
  description?: string
  firmware: string
  status: string
  last_seen: string
  settings?: string
  // The saved settings, secrets masked, and whether the last send of them was confirmed.
  desired_config?: string
  config_applied?: boolean
  // Only in the device list: the last reading against the saved settings. Only a device marked
  // applied has it, and only where it was read since the last send; saved settings that cannot be
  // read give a reason without that.
  settings_check?: SettingsCheck
  // Only in the device list: the last check of all devices could not read this one, and nothing has
  // read it since.
  check_failed?: { at: string; reason: SearchProblemReason }
  created_at?: string
  updated_at?: string
}

export interface SettingsCheck {
  read_at?: string
  // The number of settings that differ, as on the Settings tab.
  differs: number
  // Why nothing was compared.
  reason?: string
}

// Device Status Types
export interface WiFiStatus {
  connected: boolean
  ssid?: string
  ip?: string
  rssi?: number
}

export interface SwitchStatus {
  id: number
  output: boolean
  apower?: number
  voltage?: number
  current?: number
  temperature?: number
  source?: string
}

export interface MeterStatus {
  id: number
  power: number
  is_valid: boolean
  total?: number
  total_returned?: number
}

export interface DeviceStatus {
  device_id: number
  ip: string
  temperature?: number
  uptime?: number
  wifi?: WiFiStatus
  switches?: SwitchStatus[]
  meters?: MeterStatus[]
}

// Device Control Types
export interface ControlDeviceRequest {
  action: 'on' | 'off' | 'toggle' | 'reboot'
  params?: {
    channel?: number
  }
}

export interface ControlDeviceResponse {
  status: string
  device_id: number
  action: string
}

// Device Create/Update Types
export interface CreateDeviceRequest {
  ip: string
  mac: string
  type?: string
  name?: string
  firmware?: string
  status?: string
  settings?: string
}

export interface UpdateDeviceRequest {
  ip?: string
  mac?: string
  type?: string
  name?: string
  firmware?: string
  status?: string
  settings?: string
}

