import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The devices file takes the place of the JSON and YAML exports; the older ones stay downloadable
// (ginsys/shelly-manager#1216).
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })
const old = { id: 1, export_id: 'e1', plugin_name: 'yaml', format: 'yaml', success: true, created_at: '2026-01-02T03:04:05Z' }
const realCreateElement = Document.prototype.createElement.bind(document)

let history: () => Promise<unknown>

async function open() {
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

const exportsPart = '[data-testid="older-exports"]'

describe('the Backups page and the devices file', () => {
  beforeEach(() => {
    history = () => ok({ history: [] })
    vi.mocked(document.createElement).mockImplementation(
      ((tag: string, opts?: ElementCreationOptions) => realCreateElement(tag, opts)) as any,
    )
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.get as any).mockImplementation((path: string, config?: any) => {
      if (path === '/export/history') return config.params.plugin === 'yaml' ? history() : ok({ history: [] })
      if (path === '/export/backups') return ok({ backups: [] })
      if (path === '/export/e1/download') return Promise.resolve({ data: new Blob(['x']), headers: {} })
      return ok({})
    })
    vi.mocked(api.post as any).mockReset().mockImplementation(() => ok({ name: 'house' }))
  })

  afterEach(() => vi.restoreAllMocks())

  it('has the devices file part, and no JSON or YAML choice in the create form', async () => {
    const wrapper = await open()
    expect(wrapper.text()).toContain('Devices and templates as a file')
    const offered = wrapper.get('#create-backup').findAll('option').map((o) => o.attributes('value'))
    expect(offered).toEqual(['none', 'gzip', 'zip'])
    wrapper.unmount()
  })

  it('shows no table where there is no older export', async () => {
    const wrapper = await open()
    expect(wrapper.find(exportsPart).exists()).toBe(false)
    wrapper.unmount()
  })

  it('lists an older export and downloads it', async () => {
    history = () => ok({ history: [old] })
    const wrapper = await open()

    const part = wrapper.get(exportsPart)
    expect(part.text()).toContain('Older JSON and YAML exports')
    await part.get('.download-btn').trigger('click')
    await flushPromises()

    expect(api.get).toHaveBeenCalledWith('/export/e1/download', { responseType: 'blob' })
    wrapper.unmount()
  })

  // An upload reads the lists again: the server keeps the newest 50, so it can push one out.
  async function upload(wrapper: Awaited<ReturnType<typeof open>>) {
    const input = wrapper.get('[data-testid="backup-upload-input"]')
    Object.defineProperty(input.element, 'files', { value: [new File(['made up'], 'house.sqlite')], configurable: true })
    await input.trigger('change')
    await flushPromises()
  }

  it('reads the older exports again after an upload', async () => {
    history = () => Promise.reject(new Error('Network Error'))
    const wrapper = await open()
    history = () => ok({ history: [old] })
    await upload(wrapper)

    expect(wrapper.get(exportsPart).find('.download-btn').exists()).toBe(true)
    expect(wrapper.get(exportsPart).text()).not.toContain('could not be read')
    wrapper.unmount()
  })

  it('keeps what a later read brought where an earlier read fails after it', async () => {
    let fail = () => {}
    history = () => new Promise((_, reject) => (fail = () => reject(new Error('Network Error'))))
    const wrapper = await open()
    history = () => ok({ history: [old] })
    await upload(wrapper)

    fail()
    await flushPromises()

    expect(wrapper.get(exportsPart).find('.download-btn').exists()).toBe(true)
    expect(wrapper.get(exportsPart).text()).not.toContain('could not be read')
    wrapper.unmount()
  })

  it('says so where the older exports cannot be read', async () => {
    history = () => Promise.reject(new Error('Network Error'))
    const wrapper = await open()
    expect(wrapper.get(exportsPart).text()).toContain('The older exports could not be read.')
    wrapper.unmount()
  })
})
