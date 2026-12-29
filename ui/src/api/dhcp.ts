import api from './client'
import type { APIResponse } from './types'

// What the server found when it tested the router of its settings.
export type RouterResult =
  | 'not_configured' | 'no_answer' | 'certificate' | 'key_refused' | 'no_right'
  | 'no_network' | 'range_outside' | 'pool_overlap' | 'unreadable' | 'ok'

export async function testRouter(): Promise<RouterResult> {
  const res = await api.get<APIResponse<{ result: RouterResult }>>('/dhcp/router/test')
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'No result')
  }
  return res.data.data.result
}
