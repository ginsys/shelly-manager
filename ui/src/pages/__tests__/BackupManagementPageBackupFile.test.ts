import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The client is mocked and the export module is not, so the real calls run (ginsys/shelly-manager#1114).
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const backup = {
  id: 1,
  backup_id: 'b1',
  name: 'nightly',
  format: 'sqlite',
  device_count: 3,
  encrypted: false,
  success: true,
  created_at: '2026-12-01T10:00:00Z',
}

async function page(database: string) {
  vi.mocked(api.get as any).mockImplementation((path: string) => {
    if (path === '/version') {
      return Promise.resolve({ data: { success: true, data: { database_provider_name: database } } })
    }
    if (path === '/export/backups') {
      return Promise.resolve({ data: { success: true, data: { backups: [backup] }, meta: {} } })
    }
    if (path === '/import/restore' && database !== 'SQLite') {
      return Promise.resolve({ data: { success: true, data: { applies: 'now', pending: null, last_result: null } } })
    }
    return Promise.resolve({ data: { success: true, data: {} } })
  })
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

const create = (wrapper: ReturnType<typeof mount>) =>
  wrapper.get('#create-backup .primary-button').trigger('click')

describe('the backup file on the backup page', () => {
  beforeEach(() => {
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.post as any).mockReset()
  })

  it.each(['SQLite', 'PostgreSQL', 'MySQL'])('says what the file holds and how it comes back, on %s', async (database) => {
    const content = { devices: 3, templates: 2, devices_only_here: 1, devices_only_in_file: 4 }
    vi.mocked(api.post as any).mockResolvedValue({
      data: { success: true, data: { backup_id: 'b1', name: 'nightly', valid: true, created_at: backup.created_at, content } },
    })
    const wrapper = await page(database)
    const other = database !== 'SQLite'

    expect(wrapper.get('#create-backup select').text()).toContain('Backup file')
    const notes = wrapper.get('[data-testid="backup-notes"]').text().replace(/\s+/g, ' ')
    expect(notes).toContain('passwords included')
    expect(notes).toContain('To put it back, press Restore in the list below. On another installation, upload it there first.')
    // The command is named where the page cannot take the file: by the refusal of a large one.
    expect(notes).not.toContain('shelly-manager restore')
    expect(notes.includes('made by whoever runs the database')).toBe(other)
    // A copy leaves the stored export files out; SQLite's own backup holds them.
    expect(notes.includes('the files made earlier on this page and on the export page are not in it')).toBe(other)
    // No date is promised: only a later export removes an old one.
    expect(notes.includes('removes this file from its list when a newer export is stored and the file is older than 30 days')).toBe(other)
    expect(wrapper.get('#create-backup').text().includes('Output Directory')).toBe(!other)
    expect(wrapper.find('[data-testid="restore-status"]').exists()).toBe(false)
    await wrapper.get('.restore-btn').trigger('click')
    await flushPromises()
    const restore = wrapper.get('.restore-modal').text().replace(/\s+/g, ' ')
    expect(restore.includes('Everything in Shelly Manager is replaced by what this file holds')).toBe(other)
    expect(restore.includes('A restore is applied when the server next starts.')).toBe(!other)
    expect(restore).not.toContain('Restore is not available')
    // A server database is checked as the window opens: the comparison is shown and Put back offered.
    expect(restore.includes('4 devices in the file are not here')).toBe(other)
    expect(wrapper.find('.stage-button').exists() && wrapper.get('.stage-button').text() === 'Put back').toBe(other)
    wrapper.unmount()
  })

  it('waits as long as the server does for the backup', async () => {
    vi.mocked(api.post as any).mockResolvedValue({ data: { success: true, data: { backup_id: 'b2' } } })
    const wrapper = await page('PostgreSQL')

    await create(wrapper)
    await flushPromises()

    const [path, , options] = vi.mocked(api.post as any).mock.calls[0]
    expect(path).toBe('/export/backup')
    expect(options.timeout).toBeGreaterThan(5 * 60 * 1000)
    wrapper.unmount()
  })

  // The file can be 32 MiB, which the client's ten seconds do not cover on a slow line.
  it('gives the download the same time', async () => {
    const wrapper = await page('PostgreSQL')

    await wrapper.get('.download-btn').trigger('click')
    await flushPromises()

    const call = vi.mocked(api.get as any).mock.calls.find(([path]) => path === '/export/backup/b1/download')
    expect(call?.[1].timeout).toBeGreaterThan(5 * 60 * 1000)
    wrapper.unmount()
  })

  it('shows the sentence of the server when the backup is not made', async () => {
    const sentence = 'The backup file could not be made. The server log says why.'
    vi.mocked(api.post as any).mockRejectedValue(
      Object.assign(new Error('Request failed with status code 500'), {
        response: { status: 500, data: { success: false, error: { message: sentence } } },
      }),
    )
    const wrapper = await page('PostgreSQL')

    await create(wrapper)
    await flushPromises()

    expect(wrapper.get('.form-error').text()).toContain(sentence)
    expect(wrapper.get('.form-error').text()).not.toContain('status code')
    wrapper.unmount()
  })
})
