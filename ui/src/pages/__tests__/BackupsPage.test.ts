import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// One page for backups, with the upload beside the button that makes one (ginsys/shelly-manager#1211).
// The client is mocked and the export module is not, so the real calls run.
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const ok = (data: unknown, meta?: unknown) => Promise.resolve({ data: { success: true, data, meta } })
const realCreateElement = Document.prototype.createElement.bind(document)

const backup = {
  id: 1, backup_id: 'b1', name: 'nightly', format: 'sqlite', device_count: 3, encrypted: false,
  success: true, created_at: '2026-11-19T10:00:00Z',
}
const failedBackup = { ...backup, id: 2, backup_id: 'b2', name: 'broken', success: false, error_message: 'disk is full' }
const oldExport = { id: 3, export_id: 'e1', plugin_name: 'json', format: 'json', success: true, created_at: '2026-01-02T03:04:05Z' }

let database = 'SQLite'
let backups: unknown[] = []
let older: unknown[] = []
let more = false
let wrapper: VueWrapper

async function open() {
  wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

const makeButton = () => wrapper.findAll('button').find((b) => b.text() === 'Make a backup')!
const listReads = () => vi.mocked(api.get as any).mock.calls.filter(([p]) => p === '/export/backups').length

describe('the Backups page', () => {
  beforeEach(() => {
    database = 'SQLite'
    backups = [backup]
    older = []
    more = false
    vi.mocked(document.createElement).mockImplementation(
      ((tag: string, opts?: ElementCreationOptions) => realCreateElement(tag, opts)) as any,
    )
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.post as any).mockReset().mockImplementation(() => ok({ backup_id: 'b9' }))
    vi.mocked(api.get as any).mockImplementation((path: string, config?: any) => {
      if (path === '/export/backups') return ok({ backups })
      if (path === '/export/history') {
        const json = config.params.plugin === 'json'
        return ok({ history: json ? older : [] }, { pagination: { has_next: json && more } })
      }
      if (path === '/version') return ok({ database_provider_name: database, database_provider_version: '1' })
      return ok({})
    })
  })

  afterEach(() => {
    wrapper.unmount()
    vi.restoreAllMocks()
  })

  it('is called Backups and has one part for the backups', async () => {
    await open()
    expect(wrapper.get('h1').text()).toBe('Backups')
    expect(wrapper.get('#create-backup h2').text()).toBe('Backup')
  })

  it('has the upload beside the button that makes a backup, and the options closed', async () => {
    await open()
    const row = wrapper.get('[data-testid="backup-actions"]')
    expect(row.findAll('button').map((b) => b.text())).toEqual(['Make a backup', 'Upload a backup file'])
    const options = wrapper.get('#create-backup details')
    expect(options.attributes('open')).toBeUndefined()
    expect(options.get('summary').text()).toBe('Options')
    expect(options.findAll('input').length).toBe(3)
  })

  it('makes a backup at one press and reads the list again', async () => {
    await open()
    const before = listReads()
    await makeButton().trigger('click')
    await flushPromises()

    expect(api.post).toHaveBeenCalledWith('/export/backup', expect.objectContaining({ format: 'sqlite' }), expect.anything())
    expect(listReads()).toBe(before + 1)
  })

  it('lists no format or encryption, and has no filter and no counts', async () => {
    await open()
    expect(wrapper.findAll('th').map((th) => th.text())).toEqual(['Name', 'Devices', 'Size', 'Status', 'Created', 'Actions'])
    expect(wrapper.text()).not.toMatch(/Refresh|All statuses|Total:/)
    expect(vi.mocked(api.get as any).mock.calls.map(([p]) => p)).not.toContain('/export/backup-statistics')
  })

  it('shows Failed and the reason for an older export that failed, and no Download', async () => {
    older = [{ ...oldExport, success: false, error_message: 'no space left' }]
    await open()
    const part = wrapper.get('[data-testid="older-exports"]')
    expect(part.find('.download-btn').exists()).toBe(false)
    expect(part.text()).toContain('Failed')
    expect(part.text()).toContain('no space left')
  })

  it('says that only the newest 50 of each format are listed where there are more', async () => {
    older = [oldExport]
    more = true
    await open()
    expect(wrapper.get('[data-testid="older-exports"]').text()).toContain('Only the newest 50 of each format are listed.')
  })

  it('says nothing about 50 where all older exports are listed', async () => {
    older = [oldExport]
    await open()
    expect(wrapper.get('[data-testid="older-exports"]').text()).not.toContain('newest 50')
  })

  const note =
    "The file is a SQLite file, also when the server runs on PostgreSQL or MySQL. Restore puts its data back into the server's own database."

  it.each(['PostgreSQL', 'MySQL'])('says what the file is on %s', async (name) => {
    database = name
    await open()
    expect(wrapper.get('[data-testid="backup-notes"]').text()).toContain(note)
    expect(wrapper.text()).not.toContain('export page')
  })

  it('does not say it on SQLite', async () => {
    await open()
    expect(wrapper.text()).not.toContain(note)
  })

  it.each([
    [{ response: { status: 500, data: { error: { message: 'the disk is full' } } } }, 'the disk is full'],
    [new Error('Network Error'), 'Network Error'],
  ])('says beside the button why a backup was not made, and reads the list again', async (failure, said) => {
    await open()
    vi.mocked(api.post as any).mockImplementation(() => Promise.reject(failure))
    const before = listReads()
    await makeButton().trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="backup-actions"]').text()).toContain(said)
    expect(listReads()).toBe(before + 1)
  })

  it('keeps the reason on the row of a backup that failed', async () => {
    backups = [failedBackup]
    await open()
    const row = wrapper.get('tbody tr')
    expect(row.text()).toContain('Failed')
    expect(row.text()).toContain('disk is full')
    expect(row.find('.download-btn').exists()).toBe(false)
  })

  it('asks before it deletes a backup, then reads the list again', async () => {
    await open()
    vi.mocked(api.delete as any).mockReset().mockResolvedValue({ status: 204 })
    const before = listReads()
    await wrapper.get('.delete-btn').trigger('click')
    expect(api.delete).not.toHaveBeenCalled()
    await wrapper.get('.danger-button').trigger('click')
    await flushPromises()

    expect(api.delete).toHaveBeenCalledWith('/export/backup/b1')
    expect(listReads()).toBe(before + 1)
  })
})
