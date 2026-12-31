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

  it('says that there are no backups yet', async () => {
    backups = []
    await open()
    expect(wrapper.get('tbody').text()).toBe('No backups yet.')
  })

  it('names the delete button for a screen reader', async () => {
    await open()
    expect(wrapper.get('.delete-btn').attributes('aria-label')).toBe('Delete backup nightly')
  })

  it('does not speak of the newest 50 after the older exports could not be read', async () => {
    older = [oldExport]
    more = true
    await open()
    const read = vi.mocked(api.get as any).getMockImplementation()!
    vi.mocked(api.get as any).mockImplementation((path: string, config?: any) =>
      path === '/export/history' ? Promise.reject(new Error('gone')) : read(path, config),
    )
    await makeButton().trigger('click')
    await flushPromises()

    const part = wrapper.get('[data-testid="older-exports"]')
    expect(part.text()).toContain('The older exports could not be read.')
    expect(part.text()).not.toContain('newest 50')
  })

  it('keeps the newer list when an older read answers late', async () => {
    const read = vi.mocked(api.get as any).getMockImplementation()!
    let answerLate = () => {}
    vi.mocked(api.get as any).mockImplementationOnce(
      () => new Promise((resolve) => { answerLate = () => resolve(ok({ backups: [failedBackup] })) }),
    )
    await open()
    vi.mocked(api.get as any).mockImplementation(read)
    await makeButton().trigger('click')
    await flushPromises()
    answerLate()
    await flushPromises()

    expect(wrapper.get('tbody').text()).toContain('nightly')
    expect(wrapper.get('tbody').text()).not.toContain('broken')
  })

  it('goes back one page when the last backup of a page is deleted', async () => {
    let pages = [
      [backup],
      [{ ...backup, id: 5, backup_id: 'b5', name: 'middle' }],
      [{ ...backup, id: 9, backup_id: 'b9', name: 'oldest' }],
    ]
    const read = vi.mocked(api.get as any).getMockImplementation()!
    vi.mocked(api.get as any).mockImplementation((path: string, config?: any) => {
      if (path !== '/export/backups') return read(path, config)
      const page = config.params.page
      return ok(
        { backups: pages[page - 1] ?? [] },
        { pagination: { page, total_pages: pages.length, has_next: page < pages.length, has_previous: page > 1 } },
      )
    })
    vi.mocked(api.delete as any).mockReset().mockImplementation((path: string) => {
      pages = pages
        .map((rows) => rows.filter((r) => `/export/backup/${r.backup_id}` !== path))
        .filter((rows) => rows.length)
      return Promise.resolve({ status: 204 })
    })
    await open()
    const next = () => wrapper.findAll('button').find((b) => b.text() === 'Next')!.trigger('click')
    await next()
    await flushPromises()
    await next()
    await flushPromises()
    expect(wrapper.get('tbody').text()).toContain('oldest')

    await wrapper.get('.delete-btn').trigger('click')
    await wrapper.get('.danger-button').trigger('click')
    await flushPromises()

    expect(api.delete).toHaveBeenCalledWith('/export/backup/b9')
    expect(wrapper.get('tbody').text()).toContain('middle')
  })

  it('asks the server once, also when the question is confirmed twice', async () => {
    await open()
    vi.mocked(api.delete as any).mockReset().mockImplementation(() => new Promise(() => {}))
    await wrapper.get('.delete-btn').trigger('click')
    await wrapper.get('.danger-button').trigger('click')
    await wrapper.get('.danger-button').trigger('click')

    expect(api.delete).toHaveBeenCalledTimes(1)
  })

  it('says nothing about the kind of database when the server does not name it', async () => {
    database = ''
    await open()
    const notes = wrapper.get('[data-testid="backup-notes"]').text()
    expect(notes).toContain('The file holds passwords.')
    expect(notes).not.toContain('all data')
    expect(notes).not.toMatch(/SQLite|PostgreSQL|MySQL/)
  })

  it('names the backup it deleted, also when another question is open by then', async () => {
    backups = [backup, { ...backup, id: 4, backup_id: 'b4', name: 'weekly' }]
    await open()
    let answer = () => {}
    vi.mocked(api.delete as any).mockReset().mockImplementation(
      () => new Promise((resolve) => { answer = () => resolve({ status: 204 }) }),
    )
    const ask = wrapper.findAll('.delete-btn')
    await ask[0].trigger('click')
    await wrapper.get('.danger-button').trigger('click')
    await wrapper.get('.secondary-button').trigger('click')
    await ask[1].trigger('click')
    answer()
    await flushPromises()

    expect(wrapper.text()).toContain('Backup "nightly" deleted successfully')
    expect(wrapper.get('.confirm-modal').text()).toContain('weekly')
  })

  it('closes the question for a deleted backup, also when the list was read again since', async () => {
    await open()
    let answer = () => {}
    vi.mocked(api.delete as any).mockReset().mockImplementation(
      () => new Promise((resolve) => { answer = () => resolve({ status: 204 }) }),
    )
    await wrapper.get('.delete-btn').trigger('click')
    await wrapper.get('.danger-button').trigger('click')
    await wrapper.get('.secondary-button').trigger('click')
    backups = [{ ...backup }] // a server sends another object at every read
    await makeButton().trigger('click')
    await flushPromises()
    await wrapper.get('.delete-btn').trigger('click')
    answer()
    await flushPromises()

    expect(wrapper.find('.confirm-modal').exists()).toBe(false)
  })

  describe('downloading an older export', () => {
    let clicked: HTMLAnchorElement[] = []

    async function download(answer: () => Promise<unknown>) {
      older = [oldExport]
      clicked = []
      vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
        clicked.push(this)
      })
      const read = vi.mocked(api.get as any).getMockImplementation()!
      vi.mocked(api.get as any).mockImplementation((path: string, config?: any) =>
        path === '/export/e1/download' ? answer() : read(path, config),
      )
      await open()
      await wrapper.get('[data-testid="older-exports"] .download-btn').trigger('click')
      await flushPromises()
    }

    it.each([
      [{ 'content-disposition': 'attachment; filename="export-2026.json"' }, 'export-2026.json'],
      [{}, 'export-e1'],
    ])('saves the file under the name the server sends, else a fixed one', async (headers, name) => {
      await download(() => Promise.resolve({ data: new Blob(['x']), headers }))
      expect(clicked.map((a) => a.download)).toEqual([name])
    })

    it('says why it could not be downloaded', async () => {
      // As the client throws it: the reason of the server lies in the Blob, not in the message.
      const body = { success: false, error: { code: 'UNAUTHORIZED', message: 'Admin authorization required' } }
      await download(() => Promise.reject(Object.assign(new Error('Request failed with status code 401'), {
        response: { data: new Blob([JSON.stringify(body)]) },
      })))
      expect(clicked).toEqual([])
      expect(wrapper.text()).toContain('Admin authorization required')
    })
  })
})
