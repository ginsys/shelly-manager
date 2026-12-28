import { ref } from 'vue'

// The admin key of this browser. Every reader (the request interceptor, the rotation call) goes through
// this module, so no component touches localStorage or window.__ADMIN_KEY__ itself.
//
// The key an operator types is kept in localStorage: it stays for new tabs and after a browser restart,
// until "Forget key" or until the server refuses it. It is never part of the bundle. VITE_ADMIN_KEY and
// window.__ADMIN_KEY__ (from /app-config.js) stay as development sources and rank below an entered key.

const STORAGE_NAME = 'shelly_admin_key'
const REJECTED_MESSAGE = 'That key was not accepted.'

// The key this page set or forgot, or that another tab did. `undefined` means none of that happened yet,
// so a reload reads localStorage. Once set, memory wins over storage, so a blocked or failing write can
// never leave an older stored key in charge; `null` is a deliberate forget.
let memoryKey: string | null | undefined

function readStored(): string | null {
  if (memoryKey !== undefined) return memoryKey
  try {
    return localStorage.getItem(STORAGE_NAME) || null
  } catch {
    return null
  }
}

/** True while an operator-entered key exists; drives the header's "Forget key" button. */
export const hasStoredKey = ref(readStored() !== null)

export function getAdminKey(): string | undefined {
  const env: any = (import.meta as any)?.env || {}
  return readStored() || env.VITE_ADMIN_KEY || (window as any).__ADMIN_KEY__ || undefined
}

export function setAdminKey(key: string): void {
  memoryKey = key
  try {
    localStorage.setItem(STORAGE_NAME, key)
  } catch {
    // the in-memory copy carries it
  }
  hasStoredKey.value = true
}

export function forgetAdminKey(): void {
  memoryKey = null
  try {
    localStorage.removeItem(STORAGE_NAME)
  } catch {
    // nothing stored to remove
  }
  hasStoredKey.value = false
}

// Another tab saved, forgot or had refused the key, or cleared the storage: this tab follows. It reads
// what is stored now, so a late event does not undo what this tab did since.
window.addEventListener('storage', (event) => {
  if (event.key !== null && event.key !== STORAGE_NAME) return
  memoryKey = undefined
  hasStoredKey.value = readStored() !== null
})

// --- the prompt ---------------------------------------------------------------------------------

export const promptOpen = ref(false)
export const promptMessage = ref('')

let pending: Promise<string | null> | null = null
let resolvePending: ((key: string | null) => void) | null = null
// Set by Cancel: a later 401 (a polling page, say) or a refused retry rejects quietly instead of
// reopening the dialog, until the operator opens it from the header or submits a key.
let declined = false

function settle(key: string | null) {
  const done = resolvePending
  pending = null
  resolvePending = null
  done?.(key)
}

/**
 * Ask for the key after an admin 401. Every request that waits shares one prompt. Resolves with the
 * entered key, or null when the operator cancelled (or already cancelled earlier).
 */
export function requestAdminKey(): Promise<string | null> {
  if (declined) return Promise.resolve(null)
  if (!pending) {
    pending = new Promise((resolve) => {
      resolvePending = resolve
    })
  }
  promptOpen.value = true
  return pending
}

/** Open the dialog by hand (the header button). */
export function openAdminKeyPrompt(): void {
  declined = false
  promptMessage.value = ''
  promptOpen.value = true
}

export function submitAdminKey(key: string): void {
  // Trimming is only for the blank check: the server stores and compares the exact string.
  if (!key.trim()) return
  setAdminKey(key)
  declined = false
  promptMessage.value = ''
  promptOpen.value = false
  settle(key)
}

export function cancelAdminKeyPrompt(): void {
  declined = true
  promptMessage.value = ''
  promptOpen.value = false
  settle(null)
}

/**
 * The server refused `sentKey`: drop it, say so, and ask again. A refusal of a key that is no longer
 * the entered one (a slower request, or the operator already entered a newer key) changes nothing,
 * so a late answer never deletes the key that was just typed. After a Cancel the key is still
 * dropped, but the dialog stays closed: a refused retry is no reason to ask again.
 */
export function rejectAdminKey(sentKey: string): void {
  // Another tab may have stored a newer key whose event is still to come: that one stays.
  try {
    const stored = localStorage.getItem(STORAGE_NAME)
    if (stored && stored !== sentKey) memoryKey = undefined
  } catch {
    // no storage, so no other tab's key
  }
  if (readStored() !== sentKey) return
  forgetAdminKey()
  if (declined) return
  promptMessage.value = REJECTED_MESSAGE
  promptOpen.value = true
}
