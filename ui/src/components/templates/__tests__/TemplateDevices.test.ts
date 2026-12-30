import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return { ...actual, getTemplateFit: vi.fn(), assignTemplateToDevice: vi.fn() }
})

vi.mock('@/api/configNew', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/configNew')>()
  return { ...actual, removeDeviceTemplateNew: vi.fn() }
})

import { assignTemplateToDevice, getTemplateFit, type TemplateFitDevice } from '@/api/templates'
import { removeDeviceTemplateNew } from '@/api/configNew'
import { dismissNotice, notice } from '@/composables/useNotice'
import TemplateDevices from '../TemplateDevices.vue'

const device = (id: number, name: string, over: Partial<TemplateFitDevice> = {}): TemplateFitDevice => ({
  id,
  name,
  model: 'SHSW-1',
  assigned: false,
  other_model: false,
  unknown_generation: false,
  blocked: [],
  already_refused: [],
  ...over,
})

const fleet = () => [
  device(1, 'Porch plug', { assigned: true }),
  device(2, 'Hall switch'),
  device(3, 'Attic plug', { already_refused: [{ path: 'mqtt.keep_alive', name: 'MQTT › Keep Alive', in_template: false }] }),
  device(4, 'Desk lamp', { model: 'SHDM-2', other_model: true }),
  device(5, 'Shed relay', { check_failed: 'its overrides cannot be read' }),
  device(6, 'Gate relay', { blocked: [{ path: 'system.sntp.server', name: 'System › NTP Server', in_template: true }] }),
]

async function mountList() {
  const wrapper = mount(TemplateDevices, { props: { templateId: 7, deviceType: 'SHSW-1' }, attachTo: document.body })
  await flushPromises()
  return wrapper
}

const group = (wrapper: Awaited<ReturnType<typeof mountList>>, name: string) =>
  wrapper.find(`[data-testid="group-${name}"]`)

const submit = async (wrapper: Awaited<ReturnType<typeof mountList>>) => {
  await wrapper.find('form').trigger('submit')
  await flushPromises()
}

describe('TemplateDevices', () => {
  beforeEach(() => {
    vi.mocked(getTemplateFit).mockReset()
    vi.mocked(getTemplateFit).mockResolvedValue(fleet())
    vi.mocked(assignTemplateToDevice).mockReset()
    vi.mocked(removeDeviceTemplateNew).mockReset()
    dismissNotice()
  })

  // The number in the list of templates links to this card, whose place is known after the first read.
  it.each([['#devices', 1], ['', 0], ['#other', 0]])('with the address ending in "%s" scrolls to itself %i times', async (hash, times) => {
    const scrolled: Element[] = []
    Element.prototype.scrollIntoView = function (this: Element) { scrolled.push(this) }
    window.location.hash = hash
    let answer: (devices: TemplateFitDevice[]) => void = () => {}
    vi.mocked(getTemplateFit).mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    const wrapper = await mountList()
    expect(scrolled).toEqual([])

    answer(fleet())
    await flushPromises()
    expect(scrolled).toEqual(Array(times).fill(wrapper.element))
    await wrapper.setProps({ revision: 2 })
    await flushPromises()

    expect(getTemplateFit).toHaveBeenCalledTimes(2)
    expect(scrolled).toEqual(Array(times).fill(wrapper.element))
    window.location.hash = ''
    wrapper.unmount()
  })

  it('shows each device by name in its group, with the reason', async () => {
    const wrapper = await mountList()

    expect(group(wrapper, 'uses').text()).toContain('Porch plug (SHSW-1)')
    expect(group(wrapper, 'can').text()).toContain('Hall switch (SHSW-1)')
    expect(group(wrapper, 'can').text()).toContain(
      'This device already cannot take, also without this template: Keep Alive (MQTT).',
    )
    expect(group(wrapper, 'cannot').text()).toContain('Desk lamp (SHDM-2)')
    expect(group(wrapper, 'cannot').text()).toContain('This template is made for SHSW-1')
    expect(group(wrapper, 'cannot').text())
      .toContain('This device cannot take: NTP Server (System). Remove it from the template.')
    expect(wrapper.find('[data-testid="open-template"]').exists()).toBe(false)
    expect(group(wrapper, 'unchecked').text()).toContain('Shed relay')
    expect(group(wrapper, 'unchecked').text()).toContain('its overrides cannot be read')
  })

  it('offers only a device that can take it, never one that uses it', async () => {
    const wrapper = await mountList()

    const offered = wrapper.findAll('input[type="checkbox"]').map(box => box.element.parentElement!.textContent!.trim())
    expect(offered).toEqual(['Hall switch (SHSW-1)', 'Attic plug (SHSW-1)'])
  })

  it('has a labelled checkbox per device and submits as a form', async () => {
    const wrapper = await mountList()

    const boxes = wrapper.findAll('input[type="checkbox"]')
    expect(boxes.every(box => box.element.closest('label') !== null)).toBe(true)
    const button = wrapper.find('form button')
    expect(button.attributes('type')).toBe('submit')
    expect(button.attributes('disabled')).toBeDefined()
    await boxes[0].setValue(true)
    expect(button.attributes('disabled')).toBeUndefined()
  })

  it('assigns every ticked device and gives one result each when one fails', async () => {
    vi.mocked(assignTemplateToDevice)
      .mockRejectedValueOnce(new Error('device not found'))
      .mockResolvedValueOnce(undefined)
    const wrapper = await mountList()
    for (const box of wrapper.findAll('input[type="checkbox"]')) await box.setValue(true)

    await submit(wrapper)

    expect(vi.mocked(assignTemplateToDevice).mock.calls.map(call => call[0])).toEqual([
      { deviceId: 2, templateId: 7 },
      { deviceId: 3, templateId: 7 },
    ])
    const lines = wrapper.findAll('[data-testid="assign-results"] li').map(line => line.text())
    expect(lines).toEqual([
      'Hall switch (SHSW-1): not assigned: device not found',
      'Attic plug (SHSW-1): assigned',
    ])
    expect(getTemplateFit).toHaveBeenCalledTimes(2)
    expect(notice.value).toBeNull()
  })

  it('removes the template from a device that uses it and reads the list again', async () => {
    vi.mocked(removeDeviceTemplateNew).mockResolvedValue([])
    const wrapper = await mountList()
    vi.mocked(getTemplateFit).mockResolvedValue([device(1, 'Porch plug')])

    await wrapper.find('[aria-label="Remove from Porch plug"]').trigger('click')
    await flushPromises()

    expect(removeDeviceTemplateNew).toHaveBeenCalledWith(1, 7)
    expect(wrapper.find('[data-testid="assign-results"]').text()).toBe('Porch plug (SHSW-1): removed')
    expect(group(wrapper, 'uses').exists()).toBe(false)
    expect(group(wrapper, 'can').text()).toContain('Porch plug')
  })

  it('says in the app notice that an assign failed after the page was left', async () => {
    let fail!: (reason: unknown) => void
    vi.mocked(assignTemplateToDevice).mockReturnValue(new Promise((_, reject) => { fail = reject }))
    const wrapper = await mountList()
    await wrapper.find('input[type="checkbox"]').setValue(true)
    await wrapper.find('form').trigger('submit')

    wrapper.unmount()
    fail(new Error('device not found'))
    await flushPromises()

    expect(notice.value?.message).toContain('device not found')
  })

  // The app holds one notice, so one notice names every device that failed.
  it('names every failed device in the one notice after the page was left', async () => {
    let fail!: (reason: unknown) => void
    vi.mocked(assignTemplateToDevice)
      .mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
      .mockRejectedValueOnce(new Error('device locked'))
    const wrapper = await mountList()
    for (const box of wrapper.findAll('input[type="checkbox"]')) await box.setValue(true)
    await wrapper.find('form').trigger('submit')

    wrapper.unmount()
    vi.mocked(getTemplateFit).mockRejectedValue(new Error('server down'))
    fail(new Error('device not found'))
    await flushPromises()

    expect(notice.value?.message).toContain('Hall switch (SHSW-1): device not found')
    expect(notice.value?.message).toContain('Attic plug (SHSW-1): device locked')
  })

  it('takes no action while it reads the list again', async () => {
    const wrapper = await mountList()
    await wrapper.find('input[type="checkbox"]').setValue(true)
    vi.mocked(getTemplateFit).mockReturnValue(new Promise(() => {}))

    await wrapper.setProps({ revision: 2 })

    expect(wrapper.find('fieldset').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[aria-label="Remove from Porch plug"]').attributes('disabled')).toBeDefined()
  })

  it('drops the error of a failed read once a later read works', async () => {
    vi.mocked(getTemplateFit).mockRejectedValueOnce(new Error('server down'))
    const wrapper = await mountList()
    expect(wrapper.text()).toContain('server down')

    await wrapper.setProps({ revision: 2 })
    await flushPromises()

    expect(wrapper.text()).not.toContain('server down')
    expect(group(wrapper, 'can').exists()).toBe(true)
  })

  // A read that fails after the page was left has nothing to tell, and must not take the one notice.
  it('keeps a failed read out of the app notice after the page was left', async () => {
    let fail!: (reason: unknown) => void
    vi.mocked(getTemplateFit).mockReturnValue(new Promise((_, reject) => { fail = reject }))
    const wrapper = await mountList()

    wrapper.unmount()
    fail(new Error('server down'))
    await flushPromises()

    expect(notice.value).toBeNull()
  })

  it('claims nothing about a template it did not check against a device', async () => {
    vi.mocked(getTemplateFit).mockResolvedValue([
      device(4, 'Desk lamp', {
        other_model: true,
        already_refused: [{ path: 'cloud.server', name: 'Cloud › Server', in_template: false }],
      }),
    ])
    const wrapper = await mountList()

    expect(group(wrapper, 'cannot').text()).toContain('This device already cannot take: Server (Cloud).')
    expect(group(wrapper, 'cannot').text()).not.toContain('without this template')
  })

  it('shows a failed check instead of an empty list', async () => {
    vi.mocked(getTemplateFit).mockRejectedValue(new Error('server down'))
    const wrapper = await mountList()

    expect(wrapper.text()).toContain('server down')
    expect(wrapper.text()).not.toContain('No devices are known yet')
  })
})
