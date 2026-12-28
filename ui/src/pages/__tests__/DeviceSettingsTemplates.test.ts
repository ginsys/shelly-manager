import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import * as configNewApi from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'
import { getDeviceTemplateFit, type TemplateFitTemplate } from '@/api/templates'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import { dismissNotice, notice } from '@/composables/useNotice'
import { forgetReads } from './deviceTabs'

vi.mock('@/api/deviceConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/deviceConfig')>()),
  getStoredDeviceConfig: vi.fn(),
  getTypedReading: vi.fn(),
  readDeviceSettings: vi.fn(),
}))
vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getConfigSchema: vi.fn(),
}))
vi.mock('@/api/templates', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/templates')>()),
  getDeviceTemplateFit: vi.fn(),
}))
vi.mock('@/api/configNew', () => ({
  getDeviceTemplatesNew: vi.fn(),
  addDeviceTemplateNew: vi.fn(),
  removeDeviceTemplateNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  setDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
  applyDeviceConfigNew: vi.fn(),
  deleteDeviceOverridesNew: vi.fn(),
}))

// ginsys/shelly-manager#1056: on the Settings tab a person picks a template by its name, sees which ones
// the device cannot take, and removes one by its name. Every name here is made up.
const api = vi.mocked(configNewApi)
const fit = vi.mocked(getDeviceTemplateFit)
enableAutoUnmount(afterEach)

const field = (type: string, more: Record<string, unknown> = {}) => ({ type, 'x-applicable': true, ...more })
const schema = {
  type: 'object',
  'x-device-type': 'SHPLG-S',
  'x-apply-supported': true,
  properties: {
    system: { type: 'object', title: 'System', properties: { name: field('string', { title: 'Name' }) } },
    mqtt: { type: 'object', title: 'MQTT', properties: { pass: field('string', { title: 'Password', format: 'password' }) } },
  },
} as unknown as ConfigSchema

const HOUSE = { id: 1, name: 'House Wi-Fi and MQTT', scope: 'global' }
const PLUGS = { id: 2, name: 'Plugs', scope: 'global' }
const row = (id: number, name: string, more: Partial<TemplateFitTemplate> = {}): TemplateFitTemplate => ({
  id, name, assigned: false, other_model: false, unknown_generation: false, blocked: [], already_refused: [], ...more,
})

let used: (typeof HOUSE)[]
let rows: TemplateFitTemplate[]
let inherited: Record<string, any>
let saved: Record<string, any>
let pending: boolean
let comparison: Record<string, unknown> | null

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  forgetReads()
  dismissNotice()
  used = [HOUSE]
  rows = [row(1, HOUSE.name, { assigned: true }), row(2, 'Plugs')]
  inherited = {}
  saved = {}
  pending = false
  comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [] }
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
  vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  fit.mockImplementation(async () => rows)
  api.getDeviceTemplatesNew.mockImplementation(async () => ({ templates: used, template_ids: used.map(t => t.id) }) as never)
  api.addDeviceTemplateNew.mockImplementation(async ({ templateId }) => {
    used = [...used, templateId === 2 ? PLUGS : HOUSE]
    pending = true
    return used as never
  })
  api.removeDeviceTemplateNew.mockImplementation(async (_device, templateId) => {
    used = used.filter(t => t.id !== templateId)
    pending = true
    return used as never
  })
  api.getDeviceOverridesNew.mockImplementation(async () => ({ overrides: JSON.parse(JSON.stringify(saved)) }) as never)
  api.getDesiredConfigNew.mockImplementation(async () => ({
    config: {}, sources: {}, inherited, inherited_sources: {}, comparison,
  }) as never)
  api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: !pending, pending_changes: pending }) as never)
  api.setDeviceOverridesNew.mockImplementation(async (_id, body) => {
    saved = JSON.parse(JSON.stringify(body))
    return { overrides: saved } as never
  })
})
afterEach(() => {
  vi.restoreAllMocks()
})

type Page = VueWrapper<any>
let router: ReturnType<typeof createRouter>
async function mountTab(): Promise<Page> {
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/devices/:id', component: DeviceSettingsTab }] })
  router.push('/devices/7')
  await router.isReady()
  // The test setup replaces document.body.appendChild, so `attachTo: document.body` would attach nothing,
  // and its `a` elements cannot be rendered.
  const host = document.createElement('div')
  document.body.append(host)
  const wrapper = mount(RouterView, {
    global: { plugins: [router], stubs: { RouterLink: { props: ['to'], template: '<span :data-to="to"><slot /></span>' } } },
    attachTo: host,
  })
  await flushPromises()
  return wrapper
}
const line = (w: Page) => w.get('[data-testid="templates-line"]')
const said = (w: Page) => w.get('[data-testid="templates-said"]').text()
const choice = (w: Page) => w.get('[data-testid="add-template"]')
const removeButton = (w: Page, name: string) => w.get(`button[aria-label="Remove template ${name}"]`)
const list = (w: Page) => w.find('[data-testid="template-choice"]')
const entry = (w: Page, name: string) => list(w).findAll('li button').find(b => b.text() === name)!
const reason = (w: Page, name: string) => {
  const id = entry(w, name).attributes('aria-describedby')
  return id ? w.get(`#${id}`).text() : ''
}
async function press(target: { element: Element; trigger: (e: string) => Promise<void> }) {
  ;(target.element as HTMLElement).focus()
  await target.trigger('click')
  await flushPromises()
}
const nameBox = async (w: Page) => {
  const toggle = w.get('[data-group="system"] button.toggle')
  if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
  return w.get<HTMLInputElement>('tr[data-path="system.name"] input')
}
const readAgain = (w: Page) => w.findAll('button').filter(b => b.text() === 'Read again')
// A promise that answers when the test says so.
function held<T>() {
  let answer!: (value: T) => void
  let fail!: (reason: Error) => void
  const promise = new Promise<T>((resolve, reject) => {
    answer = resolve
    fail = reject
  })
  return { promise, answer, fail }
}

describe('the line of templates', () => {
  it('names the templates in use in their order, by name, before this device', async () => {
    used = [HOUSE, PLUGS]
    const wrapper = await mountTab()
    const text = line(wrapper).text()

    expect(text).toContain('Values come from, in this order:')
    expect(text.indexOf('1 · House Wi-Fi and MQTT')).toBeLessThan(text.indexOf('2 · Plugs'))
    expect(text.indexOf('2 · Plugs')).toBeLessThan(text.indexOf('then this device'))
    expect(removeButton(wrapper, 'Plugs').text()).toBe('×')
  })

  it('names this device alone when no template is in use', async () => {
    used = []
    const wrapper = await mountTab()

    expect(line(wrapper).text()).toContain('Values come from: this device')
    expect(line(wrapper).text()).not.toContain('in this order')
    expect(line(wrapper).text()).not.toContain('then')
  })

  it('takes the place of the two cards, and asks for no number', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))

    for (const gone of ['Last Applied', 'Overrides:', 'template(s)', 'Templates (', 'Template ID', 'Position']) {
      expect(wrapper.text()).not.toContain(gone)
    }
    expect(line(wrapper).find('input').exists()).toBe(false)
    expect(wrapper.find('.modal-overlay').exists()).toBe(false)
  })
})

describe('the choice of a template', () => {
  beforeEach(() => {
    rows = [
      row(1, HOUSE.name, { assigned: true }),
      row(2, 'Plugs'),
      row(3, 'Relays', { other_model: true, device_type: 'SHSW-25' }),
      row(4, 'Broker port', { blocked: [{ path: 'mqtt.port', name: 'MQTT server port', in_template: true }] }),
      row(5, 'Old', { check_failed: 'the template cannot be read' }),
      row(6, 'Lights', { already_refused: [{ path: 'wifi.ap.pass', name: 'Wi-Fi AP password', in_template: false }] }),
      row(7, 'Stale', { unknown_generation: true }),
    ]
  })

  it('names every template not in use and says why one cannot be picked', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))

    expect(list(wrapper).findAll('li button').map(b => b.text()))
      .toEqual(['Plugs', 'Relays', 'Broker port', 'Old', 'Lights', 'Stale'])
    expect(entry(wrapper, 'Plugs').attributes('aria-disabled')).toBeUndefined()
    expect(reason(wrapper, 'Relays')).toBe('This template is made for SHSW-25.')
    expect(reason(wrapper, 'Broker port')).toBe('This device cannot take: MQTT server port. Remove it from the template.')
    expect(reason(wrapper, 'Old')).toBe('Could not be checked: the template cannot be read.')
    expect(reason(wrapper, 'Stale'))
      .toBe('Its stored settings give no device generation that Shelly Manager can send settings to.')
    expect(reason(wrapper, 'Lights')).toBe('This device already cannot take, also without this template: Wi-Fi AP password.')
    expect(entry(wrapper, 'Lights').attributes('aria-disabled')).toBeUndefined()
  })

  it('links to the template whose settings the device cannot take, and to no other', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))

    const links = list(wrapper).findAll('[data-testid="open-template"]')
    expect(links.map(link => [link.text(), link.attributes('data-to')]))
      .toEqual([['Open the template', '/templates/4']])
  })

  it('adds nothing when one that cannot be picked is pressed', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    for (const name of ['Relays', 'Broker port', 'Old', 'Stale']) {
      expect(entry(wrapper, name).attributes('aria-disabled')).toBe('true')
      await press(entry(wrapper, name))
      expect(api.addDeviceTemplateNew).not.toHaveBeenCalled()
    }
  })

  it('says so when there is no other template', async () => {
    rows = [row(1, HOUSE.name, { assigned: true })]
    const wrapper = await mountTab()
    await press(choice(wrapper))

    expect(list(wrapper).text()).toContain('No other template. Make one on the Templates page.')
  })

  it('says when the list could not be checked, and asks again', async () => {
    fit.mockRejectedValueOnce(new Error('no answer'))
    const wrapper = await mountTab()
    await press(choice(wrapper))
    expect(list(wrapper).text()).toContain('The templates could not be checked: no answer')

    await press(list(wrapper).findAll('button').find(b => b.text() === 'Try again')!)

    expect(entry(wrapper, 'Plugs')).toBeDefined()
    expect(fit).toHaveBeenCalledTimes(2)
  })

  it('is asked for anew each time it opens, and an answer for a closed list changes nothing', async () => {
    const first = held<TemplateFitTemplate[]>()
    fit.mockImplementationOnce(() => first.promise)
    const wrapper = await mountTab()
    await press(choice(wrapper))
    expect(list(wrapper).text()).toContain('Checking which templates this device can take…')
    await press(choice(wrapper))
    expect(list(wrapper).exists()).toBe(false)

    await press(choice(wrapper))
    expect(fit).toHaveBeenCalledTimes(2)
    // The answer for the list that was closed arrives after the new one.
    first.answer([row(9, 'Late')])
    await flushPromises()

    expect(list(wrapper).text()).not.toContain('Late')
    expect(entry(wrapper, 'Plugs')).toBeDefined()
  })

  it('does not take the answer for the device shown before', async () => {
    // Neither device has a template, so nothing but the change of device can close the list.
    used = []
    const first = held<TemplateFitTemplate[]>()
    fit.mockImplementationOnce(() => first.promise)
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await router.push('/devices/8')
    await flushPromises()
    first.answer([row(9, 'Late')])
    await flushPromises()

    expect(list(wrapper).exists()).toBe(false)
    await press(choice(wrapper))
    expect(fit).toHaveBeenLastCalledWith('8')
    expect(wrapper.text()).not.toContain('Late')
  })

  it('closes on Escape and takes the focus back', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    ;(entry(wrapper, 'Plugs').element as HTMLElement).focus()
    await entry(wrapper, 'Plugs').trigger('keydown', { key: 'Escape' })
    await flushPromises()

    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(choice(wrapper).element)
  })

  it('closes on Escape right after it opened, with the focus still on the button', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await choice(wrapper).trigger('keydown', { key: 'Escape' })
    await flushPromises()

    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(choice(wrapper).element)
  })
})

describe('adding and removing', () => {
  it('closes the list when a template is removed, so that it is asked for anew', async () => {
    used = [HOUSE, PLUGS]
    fit.mockImplementation(async () => [HOUSE, PLUGS].map(t => row(t.id, t.name, { assigned: used.some(u => u.id === t.id) })))
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(removeButton(wrapper, HOUSE.name))

    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(removeButton(wrapper, 'Plugs').element)
    await press(choice(wrapper))
    expect(entry(wrapper, HOUSE.name)).toBeDefined()
  })

  it('takes the focus to the choice when the list it stood in closes after a removal', async () => {
    used = [HOUSE, PLUGS]
    const pending = held<any>()
    api.removeDeviceTemplateNew.mockReturnValueOnce(pending.promise)
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(removeButton(wrapper, HOUSE.name))
    ;(list(wrapper).find('li button').element as HTMLElement).focus()
    used = [PLUGS]
    pending.answer(used)
    await flushPromises()

    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(choice(wrapper).element)
  })

  it('adds by name, stored at once, and says so once', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))

    expect(api.addDeviceTemplateNew).toHaveBeenCalledWith({ deviceId: '7', templateId: 2, position: undefined })
    expect(said(wrapper)).toBe('Plugs added. Not on the device yet.')
    expect(line(wrapper).text()).toContain('2 · Plugs')
    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(choice(wrapper).element)
  })

  it('removes by name without a question, and keeps the focus in the line', async () => {
    used = [HOUSE, PLUGS]
    const asked = vi.spyOn(window, 'confirm')
    const wrapper = await mountTab()
    await press(removeButton(wrapper, HOUSE.name))

    expect(asked).not.toHaveBeenCalled()
    expect(api.removeDeviceTemplateNew).toHaveBeenCalledWith('7', 1)
    expect(said(wrapper)).toBe('House Wi-Fi and MQTT removed. Not on the device yet.')
    expect(document.activeElement).toBe(removeButton(wrapper, 'Plugs').element)

    await press(removeButton(wrapper, 'Plugs'))
    expect(document.activeElement).toBe(choice(wrapper).element)
  })

  it('shows the line as the server holds it after an add that failed once stored', async () => {
    api.addDeviceTemplateNew.mockImplementation(async () => {
      used = [HOUSE, PLUGS]
      throw new Error('the settings could not be worked out')
    })
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))

    expect(line(wrapper).text()).toContain('2 · Plugs')
    expect(list(wrapper).exists()).toBe(false)
    expect(said(wrapper)).toBe('Plugs added, with an error. Not on the device yet.')
    expect(wrapper.get('[data-testid="config-action-error"]').text()).toContain('the settings could not be worked out')
  })

  it('says a removal that failed once stored was made', async () => {
    used = [HOUSE, PLUGS]
    api.removeDeviceTemplateNew.mockImplementation(async () => {
      used = [HOUSE]
      throw new Error('the settings could not be worked out')
    })
    const wrapper = await mountTab()
    await press(removeButton(wrapper, 'Plugs'))

    expect(wrapper.find('button[aria-label="Remove template Plugs"]').exists()).toBe(false)
    expect(said(wrapper)).toBe('Plugs removed, with an error. Not on the device yet.')
    expect(wrapper.get('[data-testid="config-action-error"]').text()).toContain('the settings could not be worked out')
  })

  it('loads the line again when the device was left and shown again before a failed answer', async () => {
    const pendingAdd = held<never>()
    api.addDeviceTemplateNew.mockReturnValueOnce(pendingAdd.promise)
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))
    await router.push('/devices/8')
    await flushPromises()
    await router.push('/devices/7')
    await flushPromises()
    used = [HOUSE, PLUGS]
    pendingAdd.fail(new Error('the settings could not be worked out'))
    await flushPromises()

    expect(line(wrapper).text()).toContain('2 · Plugs')
  })

  it('leaves the focus on a remove button the person went to while an add ran', async () => {
    const pendingAdd = held<any>()
    api.addDeviceTemplateNew.mockReturnValueOnce(pendingAdd.promise)
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))
    ;(removeButton(wrapper, HOUSE.name).element as HTMLElement).focus()
    used = [HOUSE, PLUGS]
    pendingAdd.answer(used)
    await flushPromises()

    expect(list(wrapper).exists()).toBe(false)
    expect(document.activeElement).toBe(removeButton(wrapper, HOUSE.name).element)
  })

  it.each(['save', 'send'])('closes the list once a %s starts, so that it is asked for anew', async (kind) => {
    if (kind === 'save') api.setDeviceOverridesNew.mockReturnValue(new Promise(() => {}) as never)
    else {
      pending = true
      api.applyDeviceConfigNew.mockReturnValue(new Promise(() => {}) as never)
    }
    const wrapper = await mountTab()
    if (kind === 'save') await (await nameBox(wrapper)).setValue('porch')
    await press(choice(wrapper))
    await press(wrapper.get(`[data-testid="${kind === 'save' ? 'save-overrides' : 'send-to-device'}"]`))

    expect(list(wrapper).exists()).toBe(false)
  })

  it('does nothing on the choice while the line waits, an open list included', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    api.getDeviceTemplatesNew.mockReturnValue(new Promise(() => {}) as never)
    await press(readAgain(wrapper)[0]!)
    expect(choice(wrapper).attributes('aria-disabled')).toBe('true')
    await press(choice(wrapper))

    expect(list(wrapper).exists()).toBe(true)
  })

  it('does not call the boxes invalid while a template is stored', async () => {
    used = [HOUSE, PLUGS]
    api.removeDeviceTemplateNew.mockReturnValue(new Promise(() => {}) as never)
    const wrapper = await mountTab()
    await (await nameBox(wrapper)).setValue('porch')
    await press(removeButton(wrapper, 'Plugs'))

    for (const id of ['save-overrides', 'save-and-send']) {
      const button = wrapper.get(`[data-testid="${id}"]`)
      expect(button.attributes('disabled')).toBeDefined()
      expect(button.attributes('title')).toBe('Off until the page is up to date.')
    }
  })

  it('shows a failed add, keeps the list and says it gave an error', async () => {
    api.addDeviceTemplateNew.mockRejectedValue(new Error('no such template'))
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))

    const panel = wrapper.get('[data-testid="config-action-error"]').text()
    expect(panel).toContain('no such template')
    expect(panel).toContain('Add template')
    expect(said(wrapper)).toBe('Adding Plugs gave an error.')
    expect(list(wrapper).exists()).toBe(true)
    expect(document.activeElement).toBe(entry(wrapper, 'Plugs').element)
  })

  it('shows a failed removal and keeps the template in the line', async () => {
    api.removeDeviceTemplateNew.mockRejectedValue(new Error('remove refused'))
    const wrapper = await mountTab()
    await press(removeButton(wrapper, HOUSE.name))

    expect(wrapper.get('[data-testid="config-action-error"]').text()).toContain('Remove template')
    expect(said(wrapper)).toBe('Removing House Wi-Fi and MQTT gave an error.')
    expect(document.activeElement).toBe(removeButton(wrapper, HOUSE.name).element)
  })

  it('leaves the next device alone when the answer comes after the page moved', async () => {
    const removal = held<never>()
    api.removeDeviceTemplateNew.mockImplementation(() => removal.promise)
    const wrapper = await mountTab()
    await press(removeButton(wrapper, HOUSE.name))
    await router.push('/devices/8')
    await flushPromises()
    removal.answer([] as never)
    await flushPromises()

    expect(said(wrapper)).toBe('')
    expect(line(wrapper).text()).toContain(HOUSE.name)
  })

  it('waits while it is stored, and holds Save and the boxes meanwhile', async () => {
    used = [HOUSE, PLUGS]
    const removal = held<never>()
    api.removeDeviceTemplateNew.mockImplementation(() => removal.promise)
    const wrapper = await mountTab()
    await (await nameBox(wrapper)).setValue('porch')
    await press(removeButton(wrapper, 'Plugs'))

    expect(wrapper.get('[data-testid="save-overrides"]').attributes('disabled')).toBeDefined()
    expect((await nameBox(wrapper)).element.disabled).toBe(true)
    expect(removeButton(wrapper, HOUSE.name).attributes('aria-disabled')).toBe('true')
    await press(removeButton(wrapper, HOUSE.name))
    expect(api.removeDeviceTemplateNew).toHaveBeenCalledTimes(1)

    removal.answer([HOUSE] as never)
    await flushPromises()
    expect(wrapper.get('[data-testid="save-overrides"]').attributes('disabled')).toBeUndefined()
  })

  it.each(['save', 'send'])('waits while a %s runs, and says so', async (kind) => {
    const running = held<never>()
    if (kind === 'save') api.setDeviceOverridesNew.mockImplementation(() => running.promise)
    else {
      pending = true
      api.applyDeviceConfigNew.mockImplementation(() => running.promise)
    }
    const wrapper = await mountTab()
    if (kind === 'save') {
      await (await nameBox(wrapper)).setValue('porch')
      await press(wrapper.get('[data-testid="save-overrides"]'))
    } else {
      await press(wrapper.get('[data-testid="send-to-device"]'))
    }

    for (const target of [choice(wrapper), removeButton(wrapper, HOUSE.name)]) {
      expect(target.attributes('aria-disabled')).toBe('true')
      expect(target.attributes('title')).toBe('Off while settings are saved or sent.')
      await press(target)
    }
    expect(list(wrapper).exists()).toBe(false)
    expect(api.removeDeviceTemplateNew).not.toHaveBeenCalled()
  })

  it('drops "Not on the device yet" once a send starts', async () => {
    const wrapper = await mountTab()
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))
    api.applyDeviceConfigNew.mockReturnValue(new Promise(() => {}) as never)
    await press(wrapper.get('[data-testid="send-to-device"]'))

    expect(said(wrapper)).toBe('')
  })
})

describe('an open change in the table', () => {
  it('stays when a template is added and when one is removed', async () => {
    const wrapper = await mountTab()
    await (await nameBox(wrapper)).setValue('porch')
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))
    await press(removeButton(wrapper, HOUSE.name))

    expect((await nameBox(wrapper)).element.value).toBe('porch')
    expect(wrapper.get('[data-testid="change-bar"]').text()).toContain('System › Name: not set → porch')
  })

  it("stays this device's own where the new template has the same value", async () => {
    const wrapper = await mountTab()
    await (await nameBox(wrapper)).setValue('porch')
    inherited = { system: { name: 'porch' } }
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))

    expect(wrapper.get('[data-testid="change-bar"]').text()).toContain('System › Name: porch, set on this device')
    await press(wrapper.get('[data-testid="save-overrides"]'))
    expect(api.setDeviceOverridesNew.mock.calls[0][1]).toEqual({ system: { name: 'porch' } })
  })

  it('shows no password, typed or saved, in the text, a title or a notice', async () => {
    const wrapper = await mountTab()
    const toggle = wrapper.get('[data-group="mqtt"] button.toggle')
    await toggle.trigger('click')
    await wrapper.get('tr[data-path="mqtt.pass"] input').setValue('hunter2-made-up')
    await press(choice(wrapper))
    await press(entry(wrapper, 'Plugs'))

    expect(wrapper.text()).not.toContain('hunter2-made-up')
    for (const titled of wrapper.element.querySelectorAll('[title], [aria-label]')) {
      expect(`${titled.getAttribute('title')} ${titled.getAttribute('aria-label')}`).not.toContain('hunter2-made-up')
    }
    expect(JSON.stringify(notice.value ?? null)).not.toContain('hunter2-made-up')
  })
})

describe('one button to read again', () => {
  it('reads the device and reloads the page', async () => {
    const wrapper = await mountTab()
    expect(readAgain(wrapper)).toHaveLength(1)
    expect(wrapper.findAll('button').map(b => b.text())).not.toContain('Refresh')
    expect(wrapper.findAll('button').map(b => b.text())).not.toContain('Read from device')
    api.getDeviceTemplatesNew.mockClear()
    vi.mocked(getStoredDeviceConfig).mockClear()

    await press(readAgain(wrapper)[0])

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(api.getDeviceTemplatesNew).toHaveBeenCalled()
    expect(getStoredDeviceConfig).toHaveBeenCalled()
  })

  it('still loads the page again while the device is being read, which it does not start twice', async () => {
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}) as never)
    const wrapper = await mountTab()
    api.getDeviceTemplatesNew.mockClear()
    await press(readAgain(wrapper)[0]!)

    expect(readAgain(wrapper)).toHaveLength(1)
    expect(readAgain(wrapper)[0]!.element.disabled).toBe(false)
    await press(readAgain(wrapper)[0]!)
    expect(api.getDeviceTemplatesNew).toHaveBeenCalledTimes(2)
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })

  it('is there when the server sends no comparison, and asks again for a list that failed', async () => {
    comparison = null
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = await mountTab()
    expect(wrapper.text()).toContain('The list of settings could not be loaded. Press Read again to try again.')
    expect(readAgain(wrapper)).toHaveLength(1)

    await press(readAgain(wrapper)[0])

    expect(wrapper.text()).not.toContain('The list of settings could not be loaded.')
  })
})
