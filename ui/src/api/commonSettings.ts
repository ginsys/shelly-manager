import api from './client'
import type { APIResponse } from './types'

// The most devices one comparison takes: maxCommonSettingsDevices in internal/api/common_settings.go.
export const MAX_COMPARED_DEVICES = 200

export interface SettingDevice {
  deviceId: number
  deviceName: string
}

// A setting that the devices hold differently, or that some of them do not hold.
export interface SettingDifference {
  // The value more devices use comes first.
  values: { value: unknown; devices: SettingDevice[] }[]
  path: string
  missing: SettingDevice[]
  // The types that have the setting, where another compared type cannot take it.
  only: string[]
}

// The settings that are not in `common`, by why.
export interface SettingLists {
  differences: SettingDifference[]
  onlySome: { path: string; types: string[] }[]
  notInTemplate: { path: string; reason: string }[]
}

// What the devices' stored imports have in common (POST /config/common-settings), in the typed shape a
// template holds. The server already left out every secret and every per-device value, and names the
// devices it could not compare.
export interface CommonSettings {
  compared: number[]
  skipped: { deviceId: number; deviceName?: string; reason: string }[]
  // The one model of every compared device; empty when they are not all one model.
  deviceType: string
  common: Record<string, any>
  // Per section, how many values were left out because the devices differ on them.
  differing: Record<string, number>
  // Absent for a server that does not list them: that is not "nothing differs".
  lists?: SettingLists
  // A compared device whose configuration form belongs to all of them.
  formDeviceId?: number
}

interface DeviceAnswer {
  device_id: number
  device_name: string
}

interface CommonSettingsAnswer {
  compared?: number[]
  skipped?: { device_id: number; device_name?: string; reason: string }[]
  device_type?: string
  common?: Record<string, any>
  differing?: Record<string, number>
  differences?: {
    path: string
    values: { value: unknown; devices: DeviceAnswer[] }[]
    missing?: DeviceAnswer[]
    only?: string[]
  }[]
  only_some?: SettingLists['onlySome']
  not_in_template?: SettingLists['notInTemplate']
  form_device_id?: number
}

const toDevice = (d: DeviceAnswer): SettingDevice => ({ deviceId: d.device_id, deviceName: d.device_name })

function toLists(answer: CommonSettingsAnswer): SettingLists | undefined {
  if (!answer.differences) return undefined
  return {
    differences: answer.differences.map((d) => ({
      path: d.path,
      values: d.values.map((v) => ({ value: v.value, devices: v.devices.map(toDevice) })),
      missing: (d.missing ?? []).map(toDevice),
      only: d.only ?? [],
    })),
    onlySome: answer.only_some ?? [],
    notInTemplate: answer.not_in_template ?? [],
  }
}

export async function getCommonSettings(deviceIds: number[]): Promise<CommonSettings> {
  const res = await api.post<APIResponse<CommonSettingsAnswer>>('/config/common-settings', { device_ids: deviceIds })
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to compare the devices')
  }
  const answer = res.data.data
  return {
    compared: answer.compared ?? [],
    skipped: (answer.skipped ?? []).map((s) => ({ deviceId: s.device_id, deviceName: s.device_name, reason: s.reason })),
    deviceType: answer.device_type ?? '',
    common: answer.common ?? {},
    differing: answer.differing ?? {},
    lists: toLists(answer),
    formDeviceId: answer.form_device_id,
  }
}
