import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'

// The module holds state (the prompt and a declined flag), so each test gets a fresh copy.
async function load() {
  vi.resetModules()
  return await import('../adminKey')
}

// Some Node versions leave localStorage undefined under jsdom, so the test supplies its own.
function memoryStorage() {
  const items = new Map<string, string>()
  return {
    getItem: (k: string) => items.get(k) ?? null,
    setItem: (k: string, v: string) => void items.set(k, v),
    removeItem: (k: string) => void items.delete(k),
    clear: () => items.clear(),
  }
}

// What another tab of the same browser causes here when it writes or removes the key.
function fromAnotherTab(newValue: string | null) {
  if (newValue === null) localStorage.removeItem('shelly_admin_key')
  else localStorage.setItem('shelly_admin_key', newValue)
  window.dispatchEvent(new StorageEvent('storage', { key: 'shelly_admin_key', newValue }))
}

// jsdom's storage is not reachable through Storage.prototype spies, so a failing storage is a
// stand-in global with the same three methods.
function failingStorage(opts: { get?: boolean; set?: boolean; remove?: boolean; initial?: string }) {
  let stored: string | null = opts.initial ?? null
  const boom = () => {
    throw new Error('denied')
  }
  return {
    getItem: opts.get ? boom : () => stored,
    setItem: opts.set ? boom : (_k: string, v: string) => void (stored = v),
    removeItem: opts.remove ? boom : () => void (stored = null),
    clear: () => {},
  }
}

describe('adminKey store', () => {
  beforeEach(() => {
    sessionStorage.clear()
    vi.stubGlobal('localStorage', memoryStorage())
    delete (window as any).__ADMIN_KEY__
  })
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('remembers an entered key in the browser: a new tab or a restarted browser has it', async () => {
    const first = await load()
    first.setAdminKey('s3cret')
    sessionStorage.clear() // a new tab starts with none
    const second = await load()
    expect(second.getAdminKey()).toBe('s3cret')
    expect(second.hasStoredKey.value).toBe(true)
    expect(Object.values({ ...sessionStorage })).toHaveLength(0)
  })

  // A tab that was open before an upgrade could otherwise write a forgotten key back.
  it('does not take over the key that a tab still holds for itself', async () => {
    sessionStorage.setItem('shelly_admin_key', 'from-the-tab')
    const m = await load()
    expect(m.getAdminKey()).toBeUndefined()
    expect(localStorage.getItem('shelly_admin_key')).toBeNull()
  })

  it('drops the key when another tab forgets it or has it refused', async () => {
    const m = await load()
    m.setAdminKey('s3cret')
    fromAnotherTab(null)
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.hasStoredKey.value).toBe(false)
  })

  it('a late event of an earlier save does not bring a forgotten key back', async () => {
    const m = await load()
    m.setAdminKey('s3cret')
    m.forgetAdminKey()
    window.dispatchEvent(new StorageEvent('storage', { key: 'shelly_admin_key', newValue: 's3cret' }))
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.hasStoredKey.value).toBe(false)
  })

  it('drops the key when another tab clears the storage', async () => {
    const m = await load()
    m.setAdminKey('s3cret')
    localStorage.clear()
    window.dispatchEvent(new StorageEvent('storage', { key: null }))
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.hasStoredKey.value).toBe(false)
  })

  it('uses the key that another tab saved', async () => {
    const m = await load()
    m.setAdminKey('old')
    fromAnotherTab('new')
    expect(m.getAdminKey()).toBe('new')
    expect(m.hasStoredKey.value).toBe(true)
  })

  it('a late refusal keeps a newer key that another tab stored', async () => {
    const m = await load()
    m.setAdminKey('old')
    localStorage.setItem('shelly_admin_key', 'new') // saved by another tab, its event still to come
    m.rejectAdminKey('old')
    expect(localStorage.getItem('shelly_admin_key')).toBe('new')
    expect(m.getAdminKey()).toBe('new')
    expect(m.promptOpen.value).toBe(false)
  })

  it('prefers the entered key over VITE_ADMIN_KEY, and that over the window global', async () => {
    const m = await load()
    ;(window as any).__ADMIN_KEY__ = 'window-key'
    expect(m.getAdminKey()).toBe('window-key')
    vi.stubEnv('VITE_ADMIN_KEY', 'env-key')
    expect(m.getAdminKey()).toBe('env-key')
    m.setAdminKey('entered')
    expect(m.getAdminKey()).toBe('entered')
  })

  it('forget clears the entered key and falls back to the dev sources', async () => {
    const m = await load()
    ;(window as any).__ADMIN_KEY__ = 'window-key'
    m.setAdminKey('entered')
    m.forgetAdminKey()
    expect(m.getAdminKey()).toBe('window-key')
    expect(m.hasStoredKey.value).toBe(false)
    expect(localStorage.getItem('shelly_admin_key')).toBeNull()
  })

  it('has no key when nothing is set', async () => {
    const m = await load()
    expect(m.getAdminKey()).toBeUndefined()
  })

  it('keeps the key in memory when localStorage throws', async () => {
    vi.stubGlobal('localStorage', failingStorage({ get: true, set: true, remove: true }))
    const m = await load()
    m.setAdminKey('mem-key')
    expect(m.getAdminKey()).toBe('mem-key')
    m.forgetAdminKey()
    expect(m.getAdminKey()).toBeUndefined()
  })

  it('opens one shared prompt for any number of waiting requests', async () => {
    const m = await load()
    const a = m.requestAdminKey()
    const b = m.requestAdminKey()
    expect(a).toBe(b)
    expect(m.promptOpen.value).toBe(true)
    m.submitAdminKey('k1')
    await expect(a).resolves.toBe('k1')
    expect(m.promptOpen.value).toBe(false)
    expect(m.getAdminKey()).toBe('k1')
  })

  it('cancel resolves the waiting requests with null and closes the prompt', async () => {
    const m = await load()
    const p = m.requestAdminKey()
    m.cancelAdminKeyPrompt()
    await expect(p).resolves.toBeNull()
    expect(m.promptOpen.value).toBe(false)
    expect(m.hasStoredKey.value).toBe(false)
  })

  it('after cancel a later request does not reopen the prompt', async () => {
    const m = await load()
    const first = m.requestAdminKey()
    m.cancelAdminKeyPrompt()
    await first
    await expect(m.requestAdminKey()).resolves.toBeNull()
    expect(m.promptOpen.value).toBe(false)
  })

  it('opening the prompt by hand lifts the cancel, and so does submitting a key', async () => {
    const m = await load()
    m.requestAdminKey()
    m.cancelAdminKeyPrompt()

    m.openAdminKeyPrompt()
    expect(m.promptOpen.value).toBe(true)
    const p = m.requestAdminKey()
    m.submitAdminKey('k2')
    await expect(p).resolves.toBe('k2')

    // a submit with no waiting request also lifts it
    m.cancelAdminKeyPrompt()
    m.submitAdminKey('k3')
    const q = m.requestAdminKey()
    expect(m.promptOpen.value).toBe(true)
    m.submitAdminKey('k4')
    await expect(q).resolves.toBe('k4')
  })

  it('rejecting a key forgets it, says so and reopens the prompt', async () => {
    const m = await load()
    m.setAdminKey('wrong')
    m.rejectAdminKey('wrong')
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.promptOpen.value).toBe(true)
    expect(m.promptMessage.value).toBe('That key was not accepted.')
  })

  it('a late refusal of an older key leaves the newer key and the dialog alone', async () => {
    const m = await load()
    m.setAdminKey('newer')
    m.rejectAdminKey('older')
    expect(m.getAdminKey()).toBe('newer')
    expect(m.promptOpen.value).toBe(false)
    expect(m.promptMessage.value).toBe('')
  })

  it('a refusal after Cancel forgets the refused key and leaves the dialog closed and silent', async () => {
    const m = await load()
    m.setAdminKey('newer')
    m.cancelAdminKeyPrompt()
    m.rejectAdminKey('newer')
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.hasStoredKey.value).toBe(false)
    expect(m.promptOpen.value).toBe(false)
    expect(m.promptMessage.value).toBe('')
  })

  it('a refusal reopens the dialog again once the header button lifted the Cancel', async () => {
    const m = await load()
    m.cancelAdminKeyPrompt()
    m.openAdminKeyPrompt()
    m.cancelAdminKeyPrompt() // close it again; the flag is set once more
    m.openAdminKeyPrompt() // the header button lifts it
    m.setAdminKey('wrong')
    m.promptOpen.value = false
    m.rejectAdminKey('wrong')
    expect(m.promptOpen.value).toBe(true)
    expect(m.promptMessage.value).toBe('That key was not accepted.')
  })

  it('a refusal reopens the dialog again once a key was submitted after the Cancel', async () => {
    const m = await load()
    m.cancelAdminKeyPrompt()
    m.submitAdminKey('wrong')
    m.rejectAdminKey('wrong')
    expect(m.promptOpen.value).toBe(true)
    expect(m.promptMessage.value).toBe('That key was not accepted.')
  })

  it('a new key wins when the storage write fails and an older key is still stored', async () => {
    vi.stubGlobal('localStorage', failingStorage({ set: true, initial: 'old' }))
    const m = await load()
    expect(m.getAdminKey()).toBe('old') // a reload still reads what was stored
    m.setAdminKey('new')
    expect(m.getAdminKey()).toBe('new')
  })

  it('forget wins when the storage removal fails and the key is still stored', async () => {
    vi.stubGlobal('localStorage', failingStorage({ remove: true }))
    const m = await load()
    m.setAdminKey('k')
    m.forgetAdminKey()
    expect(m.getAdminKey()).toBeUndefined()
    expect(m.hasStoredKey.value).toBe(false)
  })

  it('submitting clears the rejection message', async () => {
    const m = await load()
    m.setAdminKey('wrong')
    m.rejectAdminKey('wrong')
    m.submitAdminKey('right')
    expect(m.promptMessage.value).toBe('')
  })

  it('keeps the key exactly as typed, spaces included (the server compares exactly)', async () => {
    const m = await load()
    const p = m.requestAdminKey()
    m.submitAdminKey('  pad key  ')
    await expect(p).resolves.toBe('  pad key  ')
    expect(m.getAdminKey()).toBe('  pad key  ')
  })

  it('ignores a blank key', async () => {
    const m = await load()
    const p = m.requestAdminKey()
    m.submitAdminKey('   ')
    expect(m.promptOpen.value).toBe(true)
    expect(m.hasStoredKey.value).toBe(false)
    m.cancelAdminKeyPrompt()
    await p
  })
})
