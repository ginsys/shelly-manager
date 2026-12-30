import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return { ...actual, listTemplates: vi.fn(), listDeviceTypes: vi.fn() }
})

import { listTemplates, type ConfigTemplate } from '@/api/templates'
import TemplatesPage from '../TemplatesPage.vue'

const template = (id: number, more: Partial<ConfigTemplate>): ConfigTemplate => ({
  id, name: `made-up ${id}`, scope: 'global', created_at: '', updated_at: `${10 - id}`, config: {}, ...more,
})

// One of all models, one that fits not every device, one of one model, two without a setting.
const kinds: Partial<ConfigTemplate>[] = [
  { every_device: { fits: true, refused: [] } },
  { every_device: { fits: false, refused: [] } },
  { scope: 'device_type', device_type: 'SHPLG-S', model_name: 'Shelly Plug S' },
  { no_settings: true },
  { scope: 'device_type', device_type: 'SHPLG-S', model_name: 'Shelly Plug S', no_settings: true },
]
const fits = [
  'Fits every device',
  'Does not fit every device',
  'Only Shelly Plug S',
  'No settings yet',
  'No settings yet',
]

const rowsOf = async (templates: ConfigTemplate[]) => {
  vi.mocked(listTemplates).mockResolvedValue(templates)
  const wrapper = mount(TemplatesPage, {
    global: { stubs: { 'router-link': true }, renderStubDefaultSlot: true },
  })
  await flushPromises()
  return wrapper.findAll('tbody tr')
}

beforeEach(() => setActivePinia(createPinia()))

describe('the columns Devices and Fits', () => {
  it.each([[0, 'none'], [1, '1 device'], [9, '9 devices']])(
    'say for every kind of template: %i devices and what it fits',
    async (count, said) => {
      const rows = await rowsOf(kinds.map((kind, i) => template(i + 1, { ...kind, device_count: count })))

      expect(rows.map(r => r.find('[data-testid="devices-count"]').text())).toEqual(kinds.map(() => said))
      expect(rows.map(r => r.find('[data-testid="every-device-mark"]').text())).toEqual(fits)
      expect(rows.map(r => r.find('[data-testid="devices-count"] router-link-stub').attributes('to')))
        .toEqual(kinds.map((_, i) => `/templates/${i + 1}#devices`))
      for (const row of rows) expect(row.findAll('td').map(td => td.text())).not.toContain('')
    },
  )

  it('say "not known" where the answer holds neither, with no link', async () => {
    const [row] = await rowsOf([template(1, {})])

    expect(row.find('[data-testid="devices-count"]').text()).toBe('not known')
    expect(row.find('[data-testid="devices-count"] router-link-stub').exists()).toBe(false)
    expect(row.find('[data-testid="every-device-mark"]').text()).toBe('not known')
  })
})
