import api from './client'
import { setAdminKey } from './adminKey'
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

