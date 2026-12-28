import { ref } from 'vue'
import api from './client'

/** True once the server said it runs without an admin key (security.admin_auth: none). */
export const noAdminKey = ref(false)

let pending: Promise<void> | null = null

async function ask(): Promise<boolean> {
  try {
    const res = await api.get('/version')
    if (!res.data?.success) return false
    noAdminKey.value = res.data.data?.admin_auth === 'none'
    return true
  } catch {
    return false
  }
}

/**
 * Ask the server once whether it takes an admin key at all. Only an answer is kept: after a failed
 * read the server counts as one with a key, and the next caller asks again.
 */
export function readAdminAuth(): Promise<void> {
  pending ??= ask().then((answered) => {
    if (!answered) pending = null
  })
  return pending
}

/** Drop the answer: the server may have been restarted with another setting. */
export function forgetAdminAuth(): void {
  pending = null
  noAdminKey.value = false
}
