import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import AdminSettingsPage from '../AdminSettingsPage.vue'
import { getConfiguration, rotateAdminKey } from '@/api/admin'
import { noAdminKey } from '@/api/serverAuth'

vi.mock('@/api/admin', () => ({
  rotateAdminKey: vi.fn(),
  getConfiguration: vi.fn(() => Promise.resolve({ settings_file: '', settings: [] }))
}))

// The card of the scheduled check has its own tests; here it stays unread.
vi.mock('@/api/drift', () => ({ getDriftCheck: vi.fn(() => new Promise(() => {})), setDriftCheck: vi.fn() }))
// The Wi-Fi agents card has its own tests; here only its place counts.
vi.mock('../../components/provisioning/WifiAgentsCard.vue', async () => {
  const { h } = await import('vue')
  return { default: { render: () => h('section', { id: 'wifi-agents' }, [h('h2', 'Wi-Fi agents')]) } }
})

// So has the card of the settings that a person can change: its place, and that the page hears it.
vi.mock('../../components/PageSettingsCard.vue', async () => {
  const { h } = await import('vue')
  return {
    default: {
      emits: ['changed'],
      setup: (_: unknown, { emit }: { emit: (name: 'changed') => void }) => () => h('div', { id: 'page-settings' }, [
        h('h2', 'Search for devices'),
        h('h2', 'Log'),
        h('button', { type: 'button', onClick: () => emit('changed') }),
      ]),
    },
  }
})

const rotate = vi.mocked(rotateAdminKey)
const configuration = vi.mocked(getConfiguration)

const byId = (w: ReturnType<typeof mount>, id: string) => w.find(`[data-testid="${id}"]`)

async function fill(w: ReturnType<typeof mount>, key: string, again: string) {
  await byId(w, 'admin-new-key').setValue(key)
  await byId(w, 'admin-new-key-confirm').setValue(again)
}

const submitDisabled = (w: ReturnType<typeof mount>) =>
  (byId(w, 'admin-rotate-submit').element as HTMLButtonElement).disabled

describe('AdminSettingsPage', () => {
  beforeEach(() => {
    rotate.mockReset()
    noAdminKey.value = false
  })

  it('has the card of the scheduled check, also without an admin key', () => {
    noAdminKey.value = true
    expect(mount(AdminSettingsPage).find('[data-testid="check-card"]').exists()).toBe(true)
  })

  it('offers no rotation on a server that runs without an admin key', () => {
    noAdminKey.value = true
    const w = mount(AdminSettingsPage)
    expect(w.find('form').exists()).toBe(false)
    expect(w.text()).toContain('This server runs without an admin key (security.admin_auth: none)')
  })

  // ginsys/shelly-manager#1208.
  it('starts with the Wi-Fi agents, and heads every part at the same level', () => {
    const headings = () => mount(AdminSettingsPage).findAll('h1, h2').map((h) => `${h.element.tagName} ${h.text()}`)
    expect(headings()).toEqual(['H1 Admin Settings', 'H2 Wi-Fi agents', 'H2 Scheduled check', 'H2 Router',
      'H2 Search for devices', 'H2 Log', 'H2 Admin key', 'H2 Configuration'])
    noAdminKey.value = true
    expect(headings()).not.toContain('H2 Admin key')
    expect(headings()[1]).toBe('H2 Wi-Fi agents')
  })

  it('skips no heading level, down to the last card', async () => {
    const w = mount(AdminSettingsPage)
    await flushPromises()
    const levels = w.findAll('h1, h2, h3, h4, h5, h6').map((h) => Number(h.element.tagName[1]))
    expect(levels.length).toBeGreaterThan(5)
    levels.slice(1).forEach((level, i) => expect(level - levels[i], `after heading ${i}: ${levels}`).toBeLessThanOrEqual(1))
  })

  it('says that the browser remembers the new key', () => {
    const text = mount(AdminSettingsPage).get('[data-testid="admin-rotate-note"]').text()
    expect(text).toContain('This browser remembers the new key until you choose Forget key or the server refuses it.')
  })

  it('takes the key in two password fields', () => {
    const w = mount(AdminSettingsPage)
    expect(byId(w, 'admin-new-key').attributes('type')).toBe('password')
    expect(byId(w, 'admin-new-key-confirm').attributes('type')).toBe('password')
  })

  it('says the rotation is in memory and ends at a server restart', () => {
    const text = mount(AdminSettingsPage).get('[data-testid="admin-rotate-note"]').text()
    expect(text).toMatch(/in memory/i)
    expect(text).toMatch(/restart/i)
  })

  it('keeps the button disabled until both fields hold the same non-blank key', async () => {
    const w = mount(AdminSettingsPage)
    expect(submitDisabled(w)).toBe(true)
    await fill(w, 'abc', '')
    expect(submitDisabled(w)).toBe(true)
    await fill(w, 'abc', 'abd')
    expect(submitDisabled(w)).toBe(true)
    await fill(w, 'abc', 'abc')
    expect(submitDisabled(w)).toBe(false)
  })

  it('blocks a key made only of spaces', async () => {
    const w = mount(AdminSettingsPage)
    await fill(w, '   ', '   ')
    expect(submitDisabled(w)).toBe(true)
  })

  it('shows the mismatch line only while the second field differs', async () => {
    const w = mount(AdminSettingsPage)
    expect(byId(w, 'admin-rotate-mismatch').exists()).toBe(false)
    await fill(w, 'abc', 'ab')
    expect(byId(w, 'admin-rotate-mismatch').text()).toBe('The two keys do not match.')
    await fill(w, 'abc', 'abc')
    expect(byId(w, 'admin-rotate-mismatch').exists()).toBe(false)
  })

  it.each([
    [' k3y', ' k3y'],
    ['k3y ', 'k3y '],
    ['\tk3y', '\tk3y'],
  ])('refuses a key with whitespace at an edge: %j', async (key, again) => {
    const w = mount(AdminSettingsPage)
    await fill(w, key, again)
    expect(submitDisabled(w)).toBe(true)
    expect(byId(w, 'admin-rotate-edge-space').text()).toBe('A key cannot start or end with a space.')
  })

  it('allows spaces inside the key and sends the key exactly as typed', async () => {
    rotate.mockResolvedValue(true)
    const w = mount(AdminSettingsPage)
    await fill(w, 'pass  phrase', 'pass  phrase')
    expect(byId(w, 'admin-rotate-edge-space').exists()).toBe(false)
    expect(submitDisabled(w)).toBe(false)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(rotate).toHaveBeenCalledTimes(1)
    expect(rotate).toHaveBeenCalledWith('pass  phrase')
  })

  it('sends nothing when a submit skips the disabled button with a mismatch', async () => {
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abd')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(rotate).not.toHaveBeenCalled()
  })

  it('sends nothing when a submit skips the disabled button with a key that has an edge space', async () => {
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc ', 'abc ')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(rotate).not.toHaveBeenCalled()
  })

  it('clears both fields and says what changed after a rotation', async () => {
    rotate.mockResolvedValue(true)
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect((byId(w, 'admin-new-key').element as HTMLInputElement).value).toBe('')
    expect((byId(w, 'admin-new-key-confirm').element as HTMLInputElement).value).toBe('')
    expect(byId(w, 'admin-rotate-message').text()).toMatch(/rotated/i)
    expect(byId(w, 'admin-rotate-message').text()).toMatch(/this browser/i)
  })

  it('reads the configuration again after a rotation', async () => {
    rotate.mockResolvedValue(true)
    const w = mount(AdminSettingsPage)
    await flushPromises()
    configuration.mockClear()
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(configuration).toHaveBeenCalledTimes(1)
  })

  it('reads the configuration again after a setting was changed', async () => {
    const w = mount(AdminSettingsPage)
    await flushPromises()
    configuration.mockClear()
    await w.get('#page-settings button').trigger('click')
    await flushPromises()
    expect(configuration).toHaveBeenCalledTimes(1)
  })

  it('keeps the fields and shows the error when the rotation fails', async () => {
    rotate.mockRejectedValue(new Error('Admin authorization required'))
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect((byId(w, 'admin-new-key').element as HTMLInputElement).value).toBe('abc')
    expect((byId(w, 'admin-new-key-confirm').element as HTMLInputElement).value).toBe('abc')
    expect(byId(w, 'admin-rotate-message').text()).toBe('Admin authorization required')
  })

  it('shows why the server refused the rotation', async () => {
    const message = 'This installation is managed from outside: change the admin key where the server gets it'
    rotate.mockRejectedValue(
      Object.assign(new Error('Request failed with status code 403'), {
        response: { data: { success: false, error: { code: 'MANAGED_DEPLOYMENT', message } } }
      })
    )
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(byId(w, 'admin-rotate-message').text()).toBe(message)
  })

  // A validation refusal carries its reason in `details`; its message only says that validation failed.
  it('shows the reason of a validation refusal', async () => {
    const details = 'new_key must differ from security.metrics_api_key'
    rotate.mockRejectedValue(
      Object.assign(new Error('Request failed with status code 400'), {
        response: { data: { success: false, error: { code: 'VALIDATION_FAILED', message: 'Request validation failed', details } } }
      })
    )
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(byId(w, 'admin-rotate-message').text()).toBe(details)
  })

  it('disables the button while the call runs', async () => {
    let finish!: (v: boolean) => void
    rotate.mockReturnValue(new Promise<boolean>((resolve) => (finish = resolve)))
    const w = mount(AdminSettingsPage)
    await fill(w, 'abc', 'abc')
    await w.get('form').trigger('submit')
    expect(submitDisabled(w)).toBe(true)
    finish(true)
    await flushPromises()
  })
})
