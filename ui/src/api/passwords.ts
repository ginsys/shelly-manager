import api from './client'
import type { APIResponse } from './types'

// One line of the list of passwords to enter again: what of one record has to be typed.
export interface LostPlace {
  kind: 'device_login' | 'device_settings' | 'template' | 'channel'
  id: number
  name: string
  missing: string[]
  // The places of `missing` as they are stored, such as wifi.password.
  fields: string[]
}

// getPasswordsToEnter throws on any answer without a list: a failed read is never an empty one.
// storedReadable says that the server stores passwords readable, for want of an encryption key.
export async function getPasswordsToEnter(): Promise<{ places: LostPlace[]; storedReadable: boolean }> {
  const res = await api.get<APIResponse<{ places: LostPlace[]; stored_readable?: boolean }>>('/passwords-to-enter')
  const places = res.data?.data?.places
  if (!res.data?.success || !Array.isArray(places)) throw new Error('No list of passwords to enter again')
  return { places, storedReadable: res.data.data?.stored_readable === true }
}
