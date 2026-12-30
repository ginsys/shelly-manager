import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'

vi.mock('@/api/import', () => ({
  listImportHistory: vi.fn().mockResolvedValue({ items: [] }),
  getImportStatistics: vi.fn().mockResolvedValue({ total: 0, success: 0, failure: 0, by_plugin: {} }),
}))

import BackupCreateForm from '../backup/BackupCreateForm.vue'
import BackupFilterBar from '../backup/BackupFilterBar.vue'
import ImportHistoryPage from '@/pages/ImportHistoryPage.vue'

// The SMA archive is gone from the web UI (ginsys/shelly-manager#1218).
const offered = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAll('option').map(option => option.attributes('value'))

describe('without the SMA archive', () => {
  it('offers no SMA export to create', () => {
    const wrapper = mount(BackupCreateForm, {
      props: {
        createType: 'backup', createName: '', createDesc: '', createCompression: 'none', createOutputDir: '',
        exportOutputDir: '', jsonOptions: { pretty: true, include_discovered: true },
        yamlOptions: { include_discovered: true }, jsonCompression: 'none', yamlCompression: 'none',
        submitting: false, error: '',
      },
    })
    expect(offered(wrapper).slice(0, 3)).toEqual(['backup', 'json', 'yaml'])
    expect(offered(wrapper)).not.toContain('sma')
  })

  it('offers no SMA filter for the content exports', () => {
    const wrapper = mount(BackupFilterBar, { props: { filters: { format: '' } } })
    expect(offered(wrapper)).not.toContain('sma')
  })

  it('has no file check on the import history', async () => {
    setActivePinia(createPinia())
    const wrapper = mount(ImportHistoryPage, { global: { stubs: { FilterBar: true, 'router-link': true } } })
    await flushPromises()
    expect(wrapper.find('form').exists()).toBe(false)
  })
})
