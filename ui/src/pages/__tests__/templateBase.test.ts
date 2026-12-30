import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'

// ginsys/shelly-manager#1120: one template is marked as the base template.

const route = vi.hoisted(() => ({ path: '/templates/1', params: { id: '1' } as { id?: string } }))

vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ push: vi.fn() }),
}))

const base = vi.hoisted(() => ({ mark: vi.fn(), unmark: vi.fn() }))

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return {
    ...actual,
    listTemplates: vi.fn(),
    listDeviceTypes: vi.fn(),
    getTemplate: vi.fn(),
    getTemplateFit: vi.fn(),
    updateTemplate: vi.fn(),
    deleteTemplate: vi.fn(),
    markBaseTemplate: base.mark,
    unmarkBaseTemplate: base.unmark,
  }
})

import {
  getTemplate, getTemplateFit, listDeviceTypes, listTemplates, updateTemplate, type ConfigTemplate,
} from '@/api/templates'
import TemplatesPage from '../TemplatesPage.vue'
import TemplateDetailPage from '../TemplateDetailPage.vue'

type Row = ConfigTemplate & { base_template?: boolean; base_refused?: string[] }

const template = (id: number, more: Partial<Row> = {}): Row => ({
  id, name: `made-up ${id}`, scope: 'global', created_at: '', updated_at: '', config: {},
  every_device: { fits: true, refused: [] }, base_template: false, ...more,
})

// The list's names are in the links, so the link stubs show their content.
const options = { global: { stubs: { 'router-link': true }, renderStubDefaultSlot: true } }

const page = async (stored: Row) => {
  vi.mocked(getTemplate).mockResolvedValue(stored)
  const wrapper = mount(TemplateDetailPage, { global: { stubs: { 'router-link': true, ConfigEditor: true } } })
  await flushPromises()
  return wrapper
}

const card = '[data-testid="every-device"] '

beforeEach(() => {
  Object.assign(route, { path: '/templates/1', params: { id: '1' } })
  setActivePinia(createPinia())
  vi.mocked(listDeviceTypes).mockResolvedValue([])
  vi.mocked(getTemplateFit).mockResolvedValue([])
  base.mark.mockReset().mockResolvedValue({})
  base.unmark.mockReset().mockResolvedValue(undefined)
  vi.restoreAllMocks()
})

describe('the base template on the page of one template', () => {
  it('offers to mark a template that can be it, and says what it is for', async () => {
    const wrapper = await page(template(1))
    const button = wrapper.find(card + '[data-testid="use-base"]')

    expect(button.text()).toBe('Use as base template')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(wrapper.find(card + '[data-testid="base-note"]').text())
      .toBe('Searches, checks and reads of a device try the login of the base template. ' +
        'A session that sets up new devices chooses this template first: it gives them its Wi-Fi, ' +
        'and the rest of its settings once they joined.')
    expect(wrapper.find(card + '[data-testid="base-refused"]').exists()).toBe(false)

    vi.mocked(getTemplate).mockResolvedValue(template(1, { base_template: true }))
    await button.trigger('click')
    await flushPromises()

    expect(base.mark).toHaveBeenCalledWith(1)
    expect(wrapper.find(card + '[data-testid="base-state"]').text()).toBe('This is the base template.')
    expect(wrapper.find(card + '[data-testid="use-base"]').exists()).toBe(false)
    expect(wrapper.find(card + '[data-testid="base-moved"]').exists()).toBe(false)
  })

  it('names the template that had the mark before', async () => {
    base.mark.mockResolvedValue({ previous: 'made-up 2' })
    const wrapper = await page(template(1))

    vi.mocked(getTemplate).mockResolvedValue(template(1, { base_template: true }))
    await wrapper.find(card + '[data-testid="use-base"]').trigger('click')
    await flushPromises()

    expect(wrapper.find(card + '[data-testid="base-moved"]').text())
      .toBe('Base template: made-up 1. It was made-up 2.')
  })

  it('leaves the button off and says why', async () => {
    const wrapper = await page(template(1, {
      every_device: undefined, base_refused: ['It holds no setting.'],
    }))

    expect(wrapper.find(card + '[data-testid="use-base"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find(card + '[data-testid="base-state"]').text()).toBe('Cannot be the base template:')
    expect(wrapper.findAll(card + '[data-testid="base-refused"] li').map(li => li.text()))
      .toEqual(['It holds no setting.'])
  })

  it('says that the marked one can no longer be it, and takes the mark off', async () => {
    const wrapper = await page(template(1, {
      base_template: true, base_refused: ['It does not fit every device.'],
    }))

    expect(wrapper.find(card + '[data-testid="base-state"]').text())
      .toBe('This is the base template, but it can no longer be one:')
    expect(wrapper.findAll(card + '[data-testid="base-refused"] li').map(li => li.text()))
      .toEqual(['It does not fit every device.'])

    const stop = wrapper.find(card + '[data-testid="stop-base"]')
    expect(stop.text()).toBe('Stop using as base template')
    vi.mocked(getTemplate).mockResolvedValue(template(1))
    await stop.trigger('click')
    await flushPromises()

    expect(base.unmark).toHaveBeenCalledWith(1)
    expect(wrapper.find(card + '[data-testid="use-base"]').exists()).toBe(true)
  })

  it('shows the reasons a save brought, with no reload by hand', async () => {
    const wrapper = await page(template(1, { base_template: true }))
    vi.mocked(updateTemplate).mockResolvedValue({ template: template(1) })
    await wrapper.findAll('.toolbar .btn').find(b => b.text() === 'Edit')!.trigger('click')

    vi.mocked(getTemplate).mockResolvedValue(template(1, {
      base_template: true, base_refused: ['It does not fit every device.'],
    }))
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()

    expect(wrapper.find(card + '[data-testid="base-state"]').text())
      .toBe('This is the base template, but it can no longer be one:')
  })

  it('shows why a press did not work', async () => {
    base.mark.mockRejectedValue(new Error('It does not fit every device.'))
    const wrapper = await page(template(1))

    await wrapper.find(card + '[data-testid="use-base"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="template-action-error"]').text())
      .toContain('It does not fit every device.')
  })

  it('reads the template again after a refusal, so the card says what the server found', async () => {
    base.mark.mockRejectedValue(new Error('It does not fit every device.'))
    const wrapper = await page(template(1))

    vi.mocked(getTemplate).mockResolvedValue(template(1, { base_refused: ['It does not fit every device.'] }))
    await wrapper.find(card + '[data-testid="use-base"]').trigger('click')
    await flushPromises()

    expect(wrapper.find(card + '[data-testid="use-base"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="template-action-error"]').text())
      .toContain('It does not fit every device.')
  })

  it.each([
    ['the list', '/templates', {}],
    ['a device with the same number', '/devices/1/settings', { id: '1' }],
  ])('reads nothing when the person has left for %s before the mark is written', async (_, path, params) => {
    let written = () => {}
    base.mark.mockReturnValue(new Promise(resolve => { written = () => resolve({}) }))
    const wrapper = await page(template(1))

    await wrapper.find(card + '[data-testid="use-base"]').trigger('click')
    vi.mocked(getTemplate).mockClear()
    Object.assign(route, { path, params })
    written()
    await flushPromises()

    expect(getTemplate).not.toHaveBeenCalled()
  })

  it.each([
    [true, 'Delete this template? It is the base template.'],
    [false, 'Delete this template?'],
  ])('asks before a delete, marked %s', async (marked, question) => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const wrapper = await page(template(1, { base_template: marked }))

    await wrapper.find('.btn.danger').trigger('click')

    expect(confirm).toHaveBeenCalledWith(question)
  })
})

describe('the base template in the list', () => {
  it('stands beside its name, and its delete question says so', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    vi.mocked(listTemplates).mockResolvedValue([template(1, { base_template: true }), template(2)])
    const wrapper = mount(TemplatesPage, options)
    await flushPromises()

    const names = wrapper.findAll('tbody tr').map(row => row.find('td').text())
    expect(names).toEqual(['made-up 1 Base template', 'made-up 2'])

    for (const button of wrapper.findAll('.action-btn.danger')) await button.trigger('click')

    expect(confirm.mock.calls.map(call => call[0])).toEqual([
      'Delete this template? It is the base template. This will fail if assigned to devices.',
      'Delete this template? This will fail if assigned to devices.',
    ])
  })
})
