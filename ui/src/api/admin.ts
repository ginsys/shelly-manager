import api from './client'
import { setAdminKey } from './adminKey'
import { errorEnvelopeMessage } from './errorBody'
import type { APIResponse } from './types'

export async function rotateAdminKey(newKey: string): Promise<boolean> {
  const res = await api.post<APIResponse<{ rotated: boolean }>>('/admin/rotate-admin-key', { new_key: newKey })
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to rotate admin key')
  }
  // The new key is what the next request and the metrics socket send
  setAdminKey(newKey)
  return !!res.data.data.rotated
}

// One setting of the running server. A secret's value is "set" or "not set": the server sends no other.
export interface Setting {
  name: string
  group: string
  value: string
  origin: 'default' | 'file' | 'variable' | 'secret_file' | 'changed_on_page' | 'changed_while_running' | 'set_on_page'
  variable?: string
}

// A setting that a person can change here where the configuration does not fix it.
export interface PageSetting {
  name: 'discovery.networks' | 'discovery.timeout' | 'logging.level'
  value: string
  origin: 'default' | 'file' | 'variable' | 'secret_file' | 'set_on_page'
  variable?: string
  // A value set on the page is stored and the configuration fixes the setting.
  page_value_unused?: boolean
}

export interface PageSettings {
  settings: PageSetting[]
  // More than one server can run on the database.
  several_servers: boolean
}

// A refused change is a 4xx, which axios rejects: the server's own sentence is in the envelope. A proxy in
// front of the server can refuse too, with no envelope.
async function pageSettings(request: Promise<{ data: APIResponse<PageSettings> }>): Promise<PageSettings> {
  let res
  try {
    res = await request
  } catch (e: any) {
    const reason = await errorEnvelopeMessage(e?.response?.data)
    // A 4xx is a refusal: nothing was stored. After anything else the change may have arrived.
    // A 408 is a timeout, which can come after the change was stored.
    const status = e?.response?.status
    const refused = status >= 400 && status < 500 && status !== 408
    throw reason || refused ? Object.assign(new Error(reason || e.message), { refused }) : e
  }
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'No settings')
  }
  return res.data.data
}

export const getPageSettings = () => pageSettings(api.get('/admin/settings'))
export const setPageSetting = (name: string, value: string) =>
  pageSettings(api.put(`/admin/settings/${name}`, { value }))
export const resetPageSetting = (name: string) => pageSettings(api.delete(`/admin/settings/${name}`))

export interface Configuration {
  settings_file: string
  settings: Setting[]
  page_values_unread?: boolean
}

export async function getConfiguration(): Promise<Configuration> {
  const res = await api.get<APIResponse<Configuration>>('/admin/configuration')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'No configuration')
  }
  return res.data.data
}

