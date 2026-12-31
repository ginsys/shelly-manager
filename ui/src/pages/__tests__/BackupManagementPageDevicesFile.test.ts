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
const old = { id: 1, export_id: 'e1', plugin_name: 'yaml', format: 'yaml', created_at: '2026-01-02T03:04:05Z' }
const realCreateElement = Document.prototype.createElement.bind(document)

let history: () => Promise<unknown>

async function open() {
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

const exportsPart = '[data-testid="older-exports"]'

describe('Backup Management and the devices file', () => {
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

  it('reads the older exports again at Refresh', async () => {
    history = () => Promise.reject(new Error('Network Error'))
    const wrapper = await open()
    history = () => ok({ history: [old] })
    await wrapper.findAll('button').find((b) => b.text().includes('Refresh'))!.trigger('click')
    await flushPromises()

    expect(wrapper.get(exportsPart).find('.download-btn').exists()).toBe(true)
    expect(wrapper.get(exportsPart).text()).not.toContain('could not be read')
    wrapper.unmount()
  })

  it('keeps what Refresh read where an earlier read fails after it', async () => {
    let fail = () => {}
    history = () => new Promise((_, reject) => (fail = () => reject(new Error('Network Error'))))
    const wrapper = await open()
    history = () => ok({ history: [old] })
    await wrapper.findAll('button').find((b) => b.text().includes('Refresh'))!.trigger('click')
    await flushPromises()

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
