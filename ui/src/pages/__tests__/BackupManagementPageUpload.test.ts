import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// A person gives the page a backup file from their computer (ginsys/shelly-manager#1114).
// The client is mocked and the export module is not, so the real calls run.
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })
const refusal = (status: number, message?: string) =>
  Promise.reject({ response: { status, data: message ? { success: false, error: { message } } : '<html></html>' } })

let applies = 'restart'
let running = false
let answer: () => Promise<unknown>

function reads(path: string) {
  return vi.mocked(api.get as any).mock.calls.filter(([p]) => p === path).length
}

async function open() {
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

async function choose(wrapper: ReturnType<typeof mount>, size = 100) {
  const input = wrapper.get('[data-testid="backup-upload-input"]')
  const file = new File(['made up'], 'house.sqlite.gz')
  Object.defineProperty(file, 'size', { value: size })
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
  await flushPromises()
}

const said = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-testid="backup-upload-message"]').text()

describe('uploading a backup file', () => {
  beforeEach(() => {
    applies = 'restart'
    running = false
    answer = () => ok({ backup_id: 'b9', name: 'house' })
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.post as any).mockReset()
    vi.mocked(api.get as any).mockImplementation((path: string) => {
      if (path === '/export/backups') return ok({ backups: [] })
      if (path === '/import/restore') return ok({ applies, running, pending: null, last_result: null })
      return ok({})
    })
    vi.mocked(api.post as any).mockImplementation(() => answer())
  })

  afterEach(() => vi.useRealTimers())

  it('sends the file and reads the list again', async () => {
    const wrapper = await open()
    const before = reads('/export/backups')

    await choose(wrapper)

    const [path, form] = vi.mocked(api.post as any).mock.calls[0]
    expect(path).toBe('/import/backup-file')
    expect((form as FormData).get('file')).toBeInstanceOf(File)
    expect(said(wrapper)).toBe('Uploaded "house". Restore it from the list.')
    expect(reads('/export/backups')).toBe(before + 1)
    wrapper.unmount()
  })

  it('does not send a file above the limit, and names the command for SQLite', async () => {
    const wrapper = await open()

    await choose(wrapper, 32 * 1024 * 1024 + 1)

    expect(api.post).not.toHaveBeenCalled()
    expect(said(wrapper)).toBe(
      'This file is larger than 32 MiB, the most the page takes. Nothing was added. To put it back, stop the server and run this on the server itself: shelly-manager restore <file>',
    )
    wrapper.unmount()
  })

  it('names no command where a backup is put back at once, and says how long the upload is kept', async () => {
    applies = 'now'
    const wrapper = await open()

    await choose(wrapper, 32 * 1024 * 1024 + 1)

    expect(said(wrapper)).toBe('This file is larger than 32 MiB, the most the page takes. Nothing was added.')
    expect(wrapper.get('[data-testid="backup-upload"]').text()).toContain('the newest 50. An upload counts as one.')
    wrapper.unmount()
  })

  it('neither names the command nor says to restore where the server cannot restore', async () => {
    vi.mocked(api.get as any).mockImplementation((path: string) => {
      if (path === '/export/backups') return ok({ backups: [] })
      if (path === '/import/restore') return refusal(501, 'Restore is not available')
      return ok({})
    })
    const wrapper = await open()

    await choose(wrapper, 32 * 1024 * 1024 + 1)
    expect(said(wrapper)).toBe('This file is larger than 32 MiB, the most the page takes. Nothing was added.')

    await choose(wrapper)
    expect(said(wrapper)).toBe('Uploaded "house".')
    wrapper.unmount()
  })

  // The history keeps the newest 50, so an upload can push an older export out.
  it('reads the content exports again', async () => {
    const wrapper = await open()
    const before = reads('/export/history')

    await choose(wrapper)

    expect(reads('/export/history')).toBe(before + 2)
    wrapper.unmount()
  })

  // A put back that another window started refuses the upload.
  it('reads the restore status after an upload', async () => {
    applies = 'now'
    const wrapper = await open()
    running = true
    answer = () => refusal(503, 'A backup is being put back. Try again when it is done.')

    await choose(wrapper)

    expect(wrapper.find('[data-testid="restore-running"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows what the server said', async () => {
    answer = () => refusal(422, 'This file is damaged or is no backup. Nothing was added.')
    const wrapper = await open()

    await choose(wrapper)

    expect(said(wrapper)).toBe('This file is damaged or is no backup. Nothing was added.')
    wrapper.unmount()
  })

  it.each([
    ['nothing', () => Promise.reject(new Error('Network Error'))],
    ['a timeout answer', () => refusal(408, 'Request timeout')],
    ['a gateway error', () => refusal(502)],
  ])('does not say the file was refused after %s', async (_, given) => {
    answer = given
    const wrapper = await open()

    await choose(wrapper)

    expect(said(wrapper)).toBe('No answer from the server. Reload the page: the file is in the list if it arrived.')
    wrapper.unmount()
  })

  it('says so when a proxy refuses the size', async () => {
    answer = () => refusal(413)
    const wrapper = await open()

    await choose(wrapper)

    expect(said(wrapper)).toBe('The file is too large for a proxy in front of the server. Nothing was added.')
    wrapper.unmount()
  })

  it('shows a put back that is still running and reads the page again when it is done', async () => {
    vi.useFakeTimers()
    applies = 'now'
    running = true
    const wrapper = await open()
    const before = reads('/export/backups')
    expect(wrapper.get('[data-testid="restore-running"]').text()).toBe(
      'A backup is being put back. This page updates when it is done.',
    )

    running = false
    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()

    expect(wrapper.find('[data-testid="restore-running"]').exists()).toBe(false)
    expect(reads('/export/backups')).toBe(before + 1)
    wrapper.unmount()
  })
})
