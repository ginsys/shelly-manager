import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The devices file takes the place of the JSON and YAML exports (ginsys/shelly-manager#1216).
vi.mock('@/api/client', () => ({
  default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import api from '@/api/client'
import BackupManagementPage from '../BackupManagementPage.vue'

const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })
const realCreateElement = Document.prototype.createElement.bind(document)

async function open() {
  const wrapper = mount(BackupManagementPage)
  await flushPromises()
  return wrapper
}

describe('the Backups page and the devices file', () => {
  beforeEach(() => {
    vi.mocked(document.createElement).mockImplementation(
      ((tag: string, opts?: ElementCreationOptions) => realCreateElement(tag, opts)) as any,
    )
    vi.mocked(api.get as any).mockReset()
    vi.mocked(api.get as any).mockImplementation((path: string, config?: any) => {
      if (path === '/export/backups') return ok({ backups: [] })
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
})
