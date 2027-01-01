import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// A backup whose passwords are encrypted with another key (ginsys/shelly-manager#1220). The client is
// mocked and the export module is not, so the real calls run.
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const backup = {
  id: 1,
  backup_id: 'b1',
  name: 'Monday',
  format: 'sqlite',
  device_count: 3,
  encrypted: false,
  success: true,
  created_at: '2026-12-01T10:00:00Z',
}

const OLD_KEY = 'b2xkLWtleQ=='
const REFUSAL = 'The old key is not the key of this backup (k1a2b3). Nothing was changed.'
const content = { devices: 3, templates: 2, devices_only_here: 0, devices_only_in_file: 0 }

const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })
const refused = () =>
  Promise.reject({ response: { status: 422, data: { success: false, error: { message: REFUSAL } } } })

describe.each([
  ['PostgreSQL', true],
  ['SQLite', false],
])('restoring a backup of another key, on %s', (database, live) => {
  let restore: () => Promise<unknown>

  beforeEach(() => {
    restore = () => ok(live ? { applies: 'now', kept_as: 'Before putting back Monday' } : { applies: 'at the next start' })
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.post as any).mockReset()
    vi.mocked(api.get as any).mockImplementation((path: string) => {
      if (path === '/version') return ok({ database_provider_name: database })
      if (path === '/export/backups') return ok({ backups: [backup] })
      if (path === '/import/restore') return ok({ applies: live ? 'now' : 'next_start', pending: null, last_result: null })
      return ok({})
    })
    vi.mocked(api.post as any).mockImplementation((path: string) =>
      path === '/import/restore-preview'
        ? ok({ backup_id: 'b1', name: 'Monday', valid: true, other_key: 'k1a2b3', ...(live ? { content } : {}) })
        : restore(),
    )
  })

  async function openChecked() {
    const wrapper = mount(BackupManagementPage)
    await flushPromises()
    await wrapper.get('.restore-btn').trigger('click')
    await flushPromises()
    if (!live) {
      const check = wrapper.findAll('.restore-modal button').find((b) => b.text() === 'Check backup')!
      await check.trigger('click')
      await flushPromises()
    }
    return wrapper
  }

  const sent = () => vi.mocked(api.post as any).mock.calls.filter(([p]) => p === '/import/restore').map((c) => c[1])

  it('sends the old key with the restore', async () => {
    const wrapper = await openChecked()

    await wrapper.get('[data-testid="old-key"]').setValue(OLD_KEY)
    await wrapper.get('[data-testid="restore-with-old-key"]').trigger('click')
    await flushPromises()

    expect(sent()).toEqual([{ backup_id: 'b1', old_key: OLD_KEY }])
    expect(wrapper.find('[data-testid="old-key"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('sends the choice to restore without the passwords', async () => {
    const wrapper = await openChecked()

    await wrapper.get('[data-testid="restore-without-passwords"]').trigger('click')
    await flushPromises()

    expect(sent()).toEqual([{ backup_id: 'b1', without_passwords: true }])
    expect(wrapper.get('.restore-modal').text()).toContain('The passwords of this backup are not restored.')
    wrapper.unmount()
  })

  it('shows why the server refused, keeps the key and puts it nowhere else', async () => {
    restore = refused
    const wrapper = await openChecked()
    const stored = vi.spyOn(Storage.prototype, 'setItem')

    await wrapper.get('[data-testid="old-key"]').setValue(OLD_KEY)
    await wrapper.get('[data-testid="restore-with-old-key"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('.restore-modal').text()).toContain(REFUSAL)
    expect((wrapper.get('[data-testid="old-key"]').element as HTMLInputElement).value).toBe(OLD_KEY)
    expect(wrapper.text()).not.toContain(OLD_KEY)
    expect(window.location.href).not.toContain(OLD_KEY)
    expect(stored.mock.calls.flat().join()).not.toContain(OLD_KEY)
    stored.mockRestore()
    wrapper.unmount()
  })
})
