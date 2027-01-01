import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// A database where a backup is put back at once, PostgreSQL or MySQL (ginsys/shelly-manager#1114).
// The client is mocked and the export module is not, so the real calls run.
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

const content = { devices: 3, templates: 2, devices_only_here: 1, devices_only_in_file: 4 }

const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })

let lastResult: unknown = null
let putBack: () => Promise<unknown>

function reads(path: string) {
  return vi.mocked(api.get as any).mock.calls.filter(([p]) => p === path).length
}

async function openWindow() {
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  await wrapper.get('.restore-btn').trigger('click')
  await flushPromises()
  return wrapper
}

const words = (wrapper: ReturnType<typeof mount>) => wrapper.get('.restore-modal').text().replace(/\s+/g, ' ')

async function press(wrapper: ReturnType<typeof mount>) {
  await wrapper.get('.stage-button').trigger('click')
  await flushPromises()
}

describe('putting a backup back at once', () => {
  beforeEach(() => {
    lastResult = null
    putBack = () => ok({ backup_id: 'b1', applies: 'now', kept_as: 'Before putting back Monday' })
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.post as any).mockReset()
    vi.mocked(api.get as any).mockImplementation((path: string) => {
      if (path === '/version') return ok({ database_provider_name: 'PostgreSQL' })
      if (path === '/export/backups') return ok({ backups: [backup] })
      if (path === '/import/restore') return ok({ applies: 'now', pending: null, last_result: lastResult })
      return ok({})
    })
    vi.mocked(api.post as any).mockImplementation((path: string) =>
      path === '/import/restore-preview'
        ? ok({ backup_id: 'b1', name: 'Monday', valid: true, created_at: backup.created_at, content })
        : putBack(),
    )
  })

  it('says what the file holds as the window opens, and what putting it back does', async () => {
    const wrapper = await openWindow()

    const text = words(wrapper)
    expect(text).toContain(`Added to the list: ${new Date(backup.created_at).toLocaleString()}`)
    expect(text).toContain('Devices: 3')
    expect(text).toContain('Templates: 2')
    expect(text).toContain('1 device here is not in the file')
    expect(text).toContain('4 devices in the file are not here')
    expect(text).toContain(
      'Everything in Shelly Manager is replaced by what this file holds, except the list of backups and exports with their files, and the setup of new devices. Putting it back contacts no device. Timed searches and checks then follow the schedules in the file and the settings of the server.',
    )
    expect(text).not.toContain('next starts')
    expect(wrapper.get('.stage-button').text()).toBe('Put back')
    wrapper.unmount()
  })

  it('waits for the server, names the copy and reads the page again', async () => {
    const wrapper = await openWindow()
    const before = reads('/export/backups')

    await press(wrapper)

    const [, body, options] = vi.mocked(api.post as any).mock.calls.at(-1)
    expect(body).toEqual({ backup_id: 'b1' })
    expect(options.timeout).toBeGreaterThan(5 * 60 * 1000)
    expect(words(wrapper)).toContain("Monday was put back. What was there was kept as 'Before putting back Monday'.")
    expect(wrapper.find('.stage-button').exists()).toBe(false)
    // What the file was compared with is gone, so the comparison is too.
    expect(words(wrapper)).not.toContain('not in the file')
    expect(words(wrapper)).not.toContain('not here')
    expect(reads('/export/backups')).toBeGreaterThan(before)
    wrapper.unmount()
  })

  it.each([
    ['PostgreSQL', 'Put back'],
    ['SQLite', 'Stage restore'],
  ])('names what needs a password before the yes and after it, on %s', async (database, button) => {
    const before = ['Device kitchen (AA0000000001): login password', 'Template base: mqtt.pass']
    const after = ['Device kitchen (AA0000000001): login password']
    const live = database !== 'SQLite'
    vi.mocked(api.get as any).mockImplementation((path: string) => {
      if (path === '/version') return ok({ database_provider_name: database })
      if (path === '/export/backups') return ok({ backups: [backup] })
      if (path === '/import/restore') return ok({ applies: live ? 'now' : 'next_start', pending: null, last_result: null })
      return ok({})
    })
    vi.mocked(api.post as any).mockImplementation((path: string) =>
      path === '/import/restore-preview'
        ? ok({ backup_id: 'b1', name: 'Monday', valid: true, created_at: backup.created_at, content: live ? content : undefined, need_password: before })
        : ok({ backup_id: 'b1', applies: live ? 'now' : 'at the next start', kept_as: 'Before putting back Monday', need_password: after }),
    )
    const wrapper = await openWindow()
    if (!live) {
      await wrapper.get('.restore-modal .primary-button').trigger('click')
      await flushPromises()
    }
    const named = () => wrapper.findAll('[data-testid="need-passwords"] li').map((line) => line.text())

    expect(words(wrapper)).toContain('These need a password:')
    expect(named()).toEqual(before)
    expect(wrapper.get('.stage-button').text()).toBe(button)
    await press(wrapper)

    // The answer of the restore itself is what counts: it was read at that moment.
    expect(named()).toEqual(after)
    wrapper.unmount()
  })

  const report = {
    new_devices: ['Kitchen plug (AABBCC000001)'], new_templates: [], different: [], same_devices: 0,
    same_templates: 0, followers: [], send_again: [], need_password: [], unreadable_templates: [],
  }
  const offered = '[data-testid="devices-file-import"]'

  // The window open, and a devices file chosen and checked; `imported` answers an import.
  async function openWithCheckedFile(imported: () => Promise<unknown> = () => ok(report)) {
    const others = vi.mocked(api.post as any).getMockImplementation()!
    vi.mocked(api.post as any).mockImplementation((path: string, ...rest: unknown[]) => {
      if (path === '/devices-file/check') return ok(report)
      return path === '/devices-file/import' ? imported() : others(path, ...rest)
    })
    const wrapper = await openWindow()
    const input = wrapper.get('[data-testid="devices-file-input"]')
    Object.defineProperty(input.element, 'files', {
      value: [new File(['format: made up'], 'house.yaml')],
      configurable: true,
    })
    await input.trigger('change')
    // The browser reads a file over several turns of the event loop, which flushPromises does not wait for.
    await vi.waitFor(() => expect(wrapper.find(offered).exists()).toBe(true))
    return wrapper
  }

  it('drops a checked devices file, which was compared with what is replaced', async () => {
    const wrapper = await openWithCheckedFile()

    await press(wrapper)

    expect(wrapper.find(offered).exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps the report of a devices file import that runs while a put back is refused', async () => {
    let answer = () => {}
    putBack = () => Promise.reject({ response: { status: 409, data: { success: false, error: { message: 'No.' } } } })
    const wrapper = await openWithCheckedFile(
      () => new Promise((done) => (answer = () => done(ok(report)))),
    )
    await wrapper.get(offered).trigger('click')

    await press(wrapper)
    answer()
    await flushPromises()

    expect(wrapper.get('[data-testid="devices-file-outcome"]').text()).toContain('Imported 1 device.')
    wrapper.unmount()
  })

  // A put back with no answer goes on, and a file can be checked before the server closes its doors.
  it('drops a devices file checked while a put back ran, once that has ended', async () => {
    const others = vi.mocked(api.get as any).getMockImplementation()!
    let running = true
    vi.mocked(api.get as any).mockImplementation((path: string, ...rest: unknown[]) =>
      path === '/import/restore'
        ? ok({ applies: 'now', pending: null, running, last_result: null })
        : others(path, ...rest),
    )
    vi.useFakeTimers()
    const wrapper = await openWithCheckedFile()

    // While a put back runs, the page reads the status every five seconds.
    running = false
    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()

    expect(wrapper.find(offered).exists()).toBe(false)
    wrapper.unmount()
    vi.useRealTimers()
  })

  it.each([
    [409, 'Stop the other Shelly Manager servers first: 2 run on this database. Nothing was changed.'],
    [500, 'A copy of what is there now could not be made. Nothing was changed.'],
  ])('shows the sentence of the server on a %i', async (status, sentence) => {
    putBack = () => Promise.reject({ response: { status, data: { success: false, error: { message: sentence } } } })
    const wrapper = await openWindow()

    await press(wrapper)

    expect(wrapper.get('.restore-modal .form-error').text()).toBe(`Error: ${sentence}`)
    wrapper.unmount()
  })

  // A proxy in front of the server can answer for it while the work goes on.
  it.each([undefined, { status: 408 }, { status: 502 }, { status: 504 }])('says so when no answer comes (%o)', async (response) => {
    putBack = () => Promise.reject(Object.assign(new Error('timeout'), { response }))
    const wrapper = await openWindow()

    await press(wrapper)

    expect(wrapper.get('.restore-modal .form-error').text()).toBe(
      'Error: No answer yet. Reload the page to see the result.',
    )
    wrapper.unmount()
  })

  it('checks the file when the status arrives after Restore was pressed', async () => {
    const answers = vi.mocked(api.get as any).getMockImplementation()
    let arrive = () => {}
    vi.mocked(api.get as any).mockImplementation((path: string) =>
      path === '/import/restore' ? new Promise((done) => (arrive = () => done(answers(path)))) : answers(path),
    )
    const wrapper = await openWindow()

    arrive()
    await flushPromises()

    expect(words(wrapper)).toContain('Devices: 3')
    expect(wrapper.get('.stage-button').text()).toBe('Put back')
    wrapper.unmount()
  })

  it('keeps the answer of a put back when the status arrives while it runs', async () => {
    const answers = vi.mocked(api.get as any).getMockImplementation()
    let arrive = () => {}
    vi.mocked(api.get as any).mockImplementation((path: string) =>
      path === '/import/restore' ? new Promise((done) => (arrive = () => done(answers(path)))) : answers(path),
    )
    let answer = () => {}
    putBack = () =>
      new Promise((done) => {
        answer = () => done(ok({ applies: 'now', kept_as: 'Before putting back Monday' }))
      })
    const wrapper = await openWindow()
    await wrapper.get('.restore-modal .primary-button').trigger('click') // Check backup
    await flushPromises()
    await press(wrapper)

    arrive()
    await flushPromises()
    answer()
    await flushPromises()

    expect(words(wrapper)).toContain('Monday was put back.')
    wrapper.unmount()
  })

  // Only the answer of a put back that happened says so: a staged one, or another body, does not.
  it.each([{ applies: 'at the next start' }, undefined])('reports no success for the answer %o', async (data) => {
    putBack = () => ok(data)
    const wrapper = await openWindow()

    await press(wrapper)

    expect(wrapper.get('.restore-modal .form-error').text()).toBe(
      'Error: No answer yet. Reload the page to see the result.',
    )
    expect(words(wrapper)).not.toContain('was put back')
    wrapper.unmount()
  })

  it('shows how the last one ended', async () => {
    lastResult = {
      status: 'applied',
      backup_id: 'b1',
      at: backup.created_at,
      kept_as: 'Before putting back Monday',
    }
    const wrapper = mount(BackupManagementPage)
    await flushPromises()

    expect(wrapper.get('[data-testid="restore-last-result"]').text()).toContain(
      "What was there was kept as 'Before putting back Monday'.",
    )
    wrapper.unmount()
  })
})
