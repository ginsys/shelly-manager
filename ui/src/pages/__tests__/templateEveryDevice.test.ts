import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '1' } }),
  useRouter: () => ({ push: vi.fn() }),
}))

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return { ...actual, listTemplates: vi.fn(), listDeviceTypes: vi.fn(), getTemplate: vi.fn(), getTemplateFit: vi.fn() }
})

import { getTemplate, getTemplateFit, listDeviceTypes, listTemplates, type ConfigTemplate } from '@/api/templates'
import TemplatesPage from '../TemplatesPage.vue'
import TemplateDetailPage from '../TemplateDetailPage.vue'

const template = (id: number, more: Partial<ConfigTemplate> = {}): ConfigTemplate => ({
  id, name: `made-up ${id}`, scope: 'global', created_at: '', updated_at: '', config: {}, ...more,
})

const refused = {
  fits: false,
  refused: [{ path: 'mqtt.keep_alive', name: 'MQTT Settings › Keep Alive', second_gen: 'every' as const }],
}

const options = { global: { stubs: { 'router-link': true } } }

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(listDeviceTypes).mockResolvedValue([])
  vi.mocked(getTemplateFit).mockResolvedValue([])
})

describe('the template list', () => {
  it('says which templates fit every device', async () => {
    vi.mocked(listTemplates).mockResolvedValue([
      template(1, { every_device: { fits: true, refused: [] } }),
      template(2, { every_device: refused }),
      template(3, { every_device: { fits: false, refused: [], check_failed: 'the template cannot be read' } }),
    ])
    const wrapper = mount(TemplatesPage, options)
    await flushPromises()

    expect(wrapper.findAll('th').map(th => th.text())).toContain('Fits')
    expect(wrapper.findAll('[data-testid="every-device-mark"]').map(mark => mark.text()))
      .toEqual(['Fits every device', 'Does not fit every device', 'Could not be checked'])
  })
})

describe('the page of one template', () => {
  const card = async (stored: ConfigTemplate) => {
    vi.mocked(getTemplate).mockResolvedValue(stored)
    const wrapper = mount(TemplateDetailPage, options)
    await flushPromises()
    return wrapper
  }

  it('says that it fits every device', async () => {
    const wrapper = await card(template(1, { every_device: { fits: true, refused: [] } }))

    expect(wrapper.find('[data-testid="every-device"] p').text()).toBe('Fits every device.')
    expect(wrapper.findAll('[data-testid="every-device"] li')).toHaveLength(0)
  })

  it('names each setting that does not fit and what refuses it', async () => {
    const wrapper = await card(template(1, { every_device: refused }))

    expect(wrapper.find('[data-testid="every-device"] p').text()).toBe('Does not fit every device.')
    expect(wrapper.findAll('[data-testid="every-device"] li').map(li => li.text()))
      .toEqual(['Keep Alive (MQTT Settings): refused by every second generation device.'])
    // It is above the settings.
    const headings = wrapper.findAll('h2').map(h => h.text())
    expect(headings.indexOf('Every device')).toBeLessThan(headings.indexOf('Config'))
  })

  it('says that the check did not run, and why', async () => {
    const wrapper = await card(template(1, {
      every_device: { fits: false, refused: [], check_failed: 'the template cannot be read' },
    }))

    expect(wrapper.find('[data-testid="every-device"] p').text())
      .toBe('Could not be checked: the template cannot be read.')
  })

  it('shows nothing for a template of one model', async () => {
    const wrapper = await card(template(1, { scope: 'device_type', device_type: 'SHSW-25' }))

    expect(wrapper.findAll('h2').map(h => h.text())).toContain('Config')
    expect(wrapper.find('[data-testid="every-device"]').exists()).toBe(false)
  })

  it('leaves the answer on the saved template out while the form is open', async () => {
    const wrapper = await card(template(1, { every_device: refused }))

    await wrapper.findAll('.toolbar .btn').find(b => b.text() === 'Edit')!.trigger('click')

    expect(wrapper.find('[data-testid="every-device"]').exists()).toBe(false)
  })
})
