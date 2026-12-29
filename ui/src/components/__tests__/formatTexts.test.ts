import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({ listPlugins: vi.fn(), getPluginSchema: vi.fn() }))

vi.mock('@/api/plugin', () => mocks)
vi.mock('@/api/client', () => ({
  default: { get: vi.fn().mockResolvedValue({ data: { success: true, data: { history: [] } } }) },
}))

import ExportPreviewForm from '../ExportPreviewForm.vue'
import BackupCreateForm from '../backup/BackupCreateForm.vue'
import GitOpsExportPage from '@/pages/GitOpsExportPage.vue'

// What a person reads under the chosen export format (ginsys/shelly-manager#1115).
const texts: Record<string, string> = {
  backup: 'A copy of the data of Shelly Manager, passwords included. Shelly Manager can put it back, from Backup Management.',
  json: 'Devices, templates and discovered devices in one JSON file, for your own scripts and tools. Shelly Manager cannot import it.',
  yaml: 'Devices, templates and discovered devices in one YAML file, for your own scripts and tools. Shelly Manager cannot import it.',
  sma: 'An archive of devices, templates and discovered devices, with integrity data. Shelly Manager can import it through its API only, without the passwords that were left out of the file.',
  gitops: 'Device configurations as YAML files in folders, to keep in Git. Shelly Manager cannot import them.',
  opnsense: 'Address reservations and a firewall alias, sent to an OPNsense router. It may not work with a current OPNsense version. Shelly Manager cannot import from it.',
}
const SERVER = 'What the server says about this one'

const shown = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAll('[data-testid="format-text"]').map(node => node.text())

describe('the text of an export format', () => {
  it.each([...Object.entries(texts), ['another', SERVER]])('is shown on the preview form for %s', async (name, text) => {
    mocks.listPlugins.mockResolvedValue({
      plugins: [{ name, display_name: name, description: SERVER, capabilities: [name] }],
      categories: [],
    })
    mocks.getPluginSchema.mockResolvedValue({ version: '1', properties: {}, required: [] })
    const wrapper = mount(ExportPreviewForm)
    await flushPromises()
    expect(shown(wrapper)).toEqual([])
    await wrapper.get('#export-plugin').setValue(name)
    await flushPromises()
    expect(shown(wrapper)).toEqual([text])
  })

  const createForm = (createType: string) => mount(BackupCreateForm, {
    props: {
      createType, createName: '', createDesc: '', createCompression: 'none', createOutputDir: '', exportOutputDir: '',
      jsonOptions: { pretty: true, include_discovered: true }, yamlOptions: { include_discovered: true },
      jsonCompression: 'none', yamlCompression: 'none',
      smaOptions: { compression_level: 6, include_discovered: true, exclude_sensitive: true },
      submitting: false, error: '',
    },
  })

  it.each(['json', 'yaml', 'sma'])('is shown on Backup Management for %s', type => {
    expect(shown(createForm(type))).toEqual([texts[type]])
  })

  it('is left to the notes for the backup file', () => {
    const wrapper = createForm('backup')
    expect(shown(wrapper)).toEqual([])
    expect(wrapper.find('[data-testid="backup-notes"]').exists()).toBe(true)
  })

  it('is shown on the GitOps page', async () => {
    const wrapper = mount(GitOpsExportPage)
    await flushPromises()
    expect(shown(wrapper)).toEqual([texts.gitops])
  })
})
