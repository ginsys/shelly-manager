import api from './client'
import { APPLY_TIMEOUT_MS } from './deviceCallTimeout'
import type { APIResponse } from './types'
import { toSaveError, type ConfigTemplate } from './templates'
import { StaleOverridesError } from './staleErrors'

export { StaleOverridesError }

export interface DeviceConfiguration {
  [key: string]: any
}

export interface DeviceTemplatesData {
  templates: ConfigTemplate[]
  template_ids: number[]
}

export async function getDeviceTemplatesNew(deviceId: number | string): Promise<DeviceTemplatesData> {
  const res = await api.get<APIResponse<DeviceTemplatesData>>(`/devices/${deviceId}/templates/new`)
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to load device templates'
    throw new Error(msg)
  }
  return res.data.data
}

export interface SetDeviceTemplatesNewResult {
  templates: ConfigTemplate[]
  template_ids: number[]
  desired_config?: DeviceConfiguration
  sources?: Record<string, string>
  inherited?: DeviceConfiguration | null
  inherited_sources?: Record<string, string>
}

export async function setDeviceTemplatesNew(
  deviceId: number | string,
  templateIds: number[],
): Promise<SetDeviceTemplatesNewResult> {
  const res = await api.put<APIResponse<SetDeviceTemplatesNewResult>>(`/devices/${deviceId}/templates/new`, {
    template_ids: templateIds,
  })
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to set device templates'
    throw new Error(msg)
  }
  return res.data.data
}

export async function addDeviceTemplateNew(params: {
  deviceId: number | string
  templateId: number | string
  position?: number
}): Promise<ConfigTemplate[]> {
  const res = await api.post<APIResponse<{ templates: ConfigTemplate[] }>>(
    `/devices/${params.deviceId}/templates/new/${params.templateId}`,
    null,
    {
      params: {
        position: params.position,
      },
    },
  )

  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to add template to device'
    throw new Error(msg)
  }

  return res.data.data?.templates || []
}

export async function removeDeviceTemplateNew(
  deviceId: number | string,
  templateId: number | string,
): Promise<ConfigTemplate[]> {
  const res = await api.delete<APIResponse<{ templates: ConfigTemplate[] }>>(
    `/devices/${deviceId}/templates/new/${templateId}`,
  )

  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to remove template from device'
    throw new Error(msg)
  }

  return res.data.data?.templates || []
}

function toOverridesSaveError(e: any, fallback: string): Error {
  const error = e?.response?.data?.error
  const details = error?.details
  if (e?.response?.status === 409 && details && typeof details === 'object' && typeof details.revision === 'number') {
    return new StaleOverridesError(
      error?.message || 'The device settings changed after you read them. Reload them and try again.',
      details.overrides ?? null,
      details.revision,
    )
  }
  return toSaveError(e, fallback)
}

export interface GetDeviceOverridesNewResult {
  overrides: DeviceConfiguration | null
  revision?: number
}

export async function getDeviceOverridesNew(deviceId: number | string): Promise<GetDeviceOverridesNewResult> {
  const res = await api.get<APIResponse<GetDeviceOverridesNewResult>>(`/devices/${deviceId}/overrides/new`)
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to load device overrides'
    throw new Error(msg)
  }
  return res.data.data
}

export interface SetDeviceOverridesNewResult {
  overrides: DeviceConfiguration | null
  desired_config?: DeviceConfiguration
  revision?: number
}

export async function setDeviceOverridesNew(
  deviceId: number | string,
  overrides: DeviceConfiguration,
  revision?: number,
): Promise<SetDeviceOverridesNewResult> {
  let res
  try {
    const body = revision !== undefined ? { ...overrides, revision } : overrides
    res = await api.put<APIResponse<SetDeviceOverridesNewResult>>(`/devices/${deviceId}/overrides/new`, body)
  } catch (e) {
    throw toOverridesSaveError(e, 'Failed to save device overrides')
  }
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to save device overrides'
    throw new Error(msg)
  }
  return res.data.data
}

export async function patchDeviceOverridesNew(
  deviceId: number | string,
  patch: DeviceConfiguration,
  revision?: number,
): Promise<DeviceConfiguration | null> {
  let res
  try {
    const body = revision !== undefined ? { ...patch, revision } : patch
    res = await api.patch<APIResponse<{ overrides: DeviceConfiguration | null; revision?: number }>>(
      `/devices/${deviceId}/overrides/new`,
      body,
    )
  } catch (e) {
    throw toOverridesSaveError(e, 'Failed to patch device overrides')
  }
  if (!res.data.success) {
    const msg = res.data.error?.message || 'Failed to patch device overrides'
    throw new Error(msg)
  }
  return res.data.data?.overrides ?? null
}

export async function deleteDeviceOverridesNew(deviceId: number | string, revision?: number): Promise<void> {
  let res
  try {
    res = revision !== undefined
      ? await api.delete(`/devices/${deviceId}/overrides/new`, { params: { revision } })
      : await api.delete(`/devices/${deviceId}/overrides/new`)
  } catch (e) {
    throw toOverridesSaveError(e, 'Failed to clear device overrides')
  }
  if (res.status !== 204) {
    const msg = (res.data as any)?.error?.message || 'Failed to clear device overrides'
    throw new Error(msg)
  }
}

export type LineState = 'same' | 'differs' | 'not_set' | 'not_checked' | 'not_read'

// One setting of the desired configuration against the last reading. The server decides the state;
// the page compares nothing. A secret never carries a value.
export interface ComparisonLine {
  path: string
  state: LineState
  why?: 'not_in_reading' | 'not_on_device' | 'not_reported'
  set?: unknown
  device?: unknown
  secret?: boolean
  // The template or "device-override" that sets the value.
  source?: string
  // The channel or action of a line that stands in a list.
  item?: number
  name?: string
}

// Settings a send leaves out because the device does not report them, by their names, and the firmware of the
// reading where it names one.
export interface NotSent {
  settings: string[]
  firmware?: string
}

export interface KeptComparison {
  not_sent?: NotSent
  // Null: the device has no reading.
  read_at: string | null
  // Why nothing could be compared.
  reason?: string
  differs: number
  lines: ComparisonLine[]
}

export interface DesiredConfigData {
  // Absent from a server that does not compare.
  comparison?: KeptComparison | null
  config: DeviceConfiguration | null
  sources: Record<string, string>
  // What the device falls back to without its overrides: the template layers alone, with the
  // template each value comes from. A set secret shows as a mask, never as its value.
  inherited?: DeviceConfiguration | null
  inherited_sources?: Record<string, string>
}

export async function getDesiredConfigNew(deviceId: number | string): Promise<DesiredConfigData> {
  const res = await api.get<APIResponse<DesiredConfigData>>(`/devices/${deviceId}/desired-config`)
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to load desired config'
    throw new Error(msg)
  }
  return res.data.data
}

export interface ConfigStatusData {
  device_id: number
  config_applied: boolean
  has_overrides: boolean
  template_count: number
  pending_changes: boolean
}

export async function getConfigStatusNew(deviceId: number | string): Promise<ConfigStatusData> {
  const res = await api.get<APIResponse<ConfigStatusData>>(`/devices/${deviceId}/config/new/status`)
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to load config status'
    throw new Error(msg)
  }
  return res.data.data
}

export interface ConfigApplyData {
  success: boolean
  applied_count: number
  failed_count: number
  requires_reboot: boolean
  // A Wi-Fi write changed the station network and the device stopped answering: neither a success
  // nor a failure, and the device stays pending.
  unconfirmed?: boolean
  failures?: string[]
  warnings?: string[]
  not_sent?: NotSent
}

export async function applyDeviceConfigNew(deviceId: number | string): Promise<ConfigApplyData> {
  const res = await api.post<APIResponse<ConfigApplyData>>(`/devices/${deviceId}/config/new/apply`, null,
    { timeout: APPLY_TIMEOUT_MS })
  if (!res.data.success || !res.data.data) {
    const msg = res.data.error?.message || 'Failed to apply config'
    throw new Error(msg)
  }
  return res.data.data
}
