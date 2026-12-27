import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import * as configNewApi from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import { TemplateSaveError } from '@/api/templates'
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
vi.mock('@/api/configNew', () => ({
  getDeviceTemplatesNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  setDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
  applyDeviceConfigNew: vi.fn(),
  deleteDeviceOverridesNew: vi.fn(),
}))

// ginsys/shelly-manager#1067: a person changes a value in its line of the settings table, and one bar says
// what a save will write. Every device and address here is made up, and nothing leaves the test.
const api = vi.mocked(configNewApi)
enableAutoUnmount(afterEach)

const field = (type: string, more: Record<string, unknown> = {}) => ({ type, 'x-applicable': true, ...more })
const schema = {
  type: 'object',
  'x-device-type': 'SHSW-25',
  'x-apply-supported': true,
  properties: {
    wifi: {
      type: 'object',
      title: 'Wi-Fi',
      properties: {
        ssid: field('string', { title: 'Network name' }),
        password: field('string', { format: 'password', title: 'Password' }),
      },
    },
    mqtt: {
      type: 'object',
      title: 'MQTT',
      properties: {
        enable: field('boolean', { title: 'Enabled' }),
        server: field('string', { title: 'Server' }),
        port: field('integer', { title: 'Port' }),
      },
    },
    relay: {
      type: 'object',
      title: 'Relay',
      properties: {
        relays: { type: 'array', items: { type: 'object', properties: { id: field('integer'), name: field('string', { title: 'Name' }) } } },
      },
    },
  },
} as unknown as ConfigSchema

const SAVED = { wifi: { password: '********' }, mqtt: { enable: true, server: 'broker.example' } }
const INHERITED = { wifi: { ssid: 'Home' }, mqtt: { port: 1883 } }
const line = (path: string, more: Record<string, unknown> = {}) => ({ path, state: 'same', set: 'x', device: 'x', ...more })
// One channel, whose number is 3 although it stands first in the list.
const LINES = [
  line('wifi.ssid', { source: 'House' }),
  line('wifi.password', { state: 'not_checked', secret: true, set: '********', device: undefined }),
  line('mqtt.enable', { set: true }),
  line('mqtt.server', { set: 'broker.example' }),
  line('mqtt.port', { source: 'House' }),
  line('relay.relays.0.name', { state: 'not_set', set: undefined, item: 3 }),
]

let saved: Record<string, any>
let pending: boolean

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  forgetReads()
  saved = JSON.parse(JSON.stringify(SAVED))
  pending = false
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
  vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  api.getDeviceTemplatesNew.mockResolvedValue({ templates: [], template_ids: [] } as never)
  api.getDeviceOverridesNew.mockImplementation(async () => ({ overrides: JSON.parse(JSON.stringify(saved)) }) as never)
  api.getDesiredConfigNew.mockImplementation(async () => ({
    config: {}, sources: {}, inherited: INHERITED, inherited_sources: { 'wifi.ssid': 'House', 'mqtt.port': 'House' },
    comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: LINES },
  }) as never)
  api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: !pending, pending_changes: pending }) as never)
  api.setDeviceOverridesNew.mockImplementation(async (_id, body) => {
    saved = JSON.parse(JSON.stringify(body))
    pending = true
    return { overrides: saved } as never
  })
})
afterEach(() => {
  vi.restoreAllMocks()
})

async function mountTab(stubs: Record<string, boolean> = {}) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceSettingsTab }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, {
    global: { plugins: [router], stubs: { ConfigEditor: true, ConfigView: true, RouterLink: true, ...stubs } },
    attachTo: document.body,
  })
  await flushPromises()
  return { wrapper, router }
}

const openGroup = async (wrapper: VueWrapper<any>, key: string) => {
  const toggle = wrapper.get(`[data-group="${key}"] button.toggle`)
  if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
}
const cell = (wrapper: VueWrapper<any>, path: string, name: string) => wrapper.get(`tr[data-path="${path}"] [data-cell="${name}"]`)
const box = (wrapper: VueWrapper<any>, path: string) => cell(wrapper, path, 'set').get<HTMLInputElement>('input, select, textarea')
// Opens the group of a line and types into its box, or picks from it.
async function type(wrapper: VueWrapper<any>, path: string, value: string) {
  await openGroup(wrapper, path.split('.')[0])
  await box(wrapper, path).setValue(value)
  await flushPromises()
}
const bar = (wrapper: VueWrapper<any>) => wrapper.find('[data-testid="change-bar"]')
const saveButton = (wrapper: VueWrapper<any>) => wrapper.get('[data-testid="save-overrides"]')
async function save(wrapper: VueWrapper<any>) {
  await saveButton(wrapper).trigger('click')
  await flushPromises()
}
const sent = () => api.setDeviceOverridesNew.mock.calls.map((call) => call[1])

describe('a change made in a line of the settings table', () => {
  it('saves a channel value changed in the form under the channel by its number, and names it in the bar', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')
    await wrapper.findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')

    wrapper.getComponent({ name: 'ConfigEditor' }).vm.$emit('update:modelValue', { ...SAVED, relay: { relays: [{ id: 3, name: 'Porch' }] } })
    await flushPromises()

    expect(bar(wrapper).text()).toContain('Relay 3 › Name: not set → Porch')
    await save(wrapper)
    expect(sent()).toEqual([{ ...SAVED, relay: { relays: [{ id: 3, name: 'Porch' }] } }])
  })

  it('leaves out what is emptied or put back to "Not set"', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', '')
    await type(wrapper, 'mqtt.enable', '')
    await save(wrapper)

    expect(sent()).toEqual([{ wifi: { password: '********' } }])
  })

  it('shows the template value in the empty box, with the name of the template beside it', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(box(wrapper, 'mqtt.port').element.value).toBe('')
    expect(box(wrapper, 'mqtt.port').attributes('placeholder')).toBe('1883')
    expect(cell(wrapper, 'mqtt.port', 'set').get('.source').text()).toBe('House')
    expect(cell(wrapper, 'mqtt.server', 'set').get('.source').text()).toBe('this device')
  })

  it('names each change old and new, and shows no password anywhere', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    await type(wrapper, 'wifi.password', 'hunter2-made-up')

    expect(bar(wrapper).text()).toContain('2 changes, not saved:')
    expect(bar(wrapper).text()).toContain('MQTT › Server: broker.example → other.example')
    expect(bar(wrapper).text()).toContain('Wi-Fi › Password: new password')
    expect(box(wrapper, 'wifi.password').attributes('type')).toBe('password')
    // Everything on the page but what the password box itself holds: text, titles and labels.
    const shown = () => wrapper.html().replace(/ value="[^"]*"/g, '')
    expect(shown()).not.toContain('hunter2')
    await save(wrapper)
    expect(wrapper.html()).toContain('Saved here.')
    expect(shown()).not.toContain('hunter2')
  })

  it('warns about the network for a Wi-Fi station change only', async () => {
    const { wrapper } = await mountTab()
    const warning = () => wrapper.find('[data-testid="network-warning"]')
    await type(wrapper, 'mqtt.server', 'other.example')
    expect(warning().exists()).toBe(false)

    await type(wrapper, 'wifi.ssid', 'Cellar')
    expect(warning().text()).toContain('cuts the device off from Shelly Manager')
  })

  it('leaves a saved password as it is unless it is removed, and removes it with null', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'wifi')
    expect(box(wrapper, 'wifi.password').element.value).toBe('')
    await type(wrapper, 'mqtt.server', 'other.example')
    await save(wrapper)
    expect(sent()[0]).toEqual({ wifi: { password: '********' }, mqtt: { enable: true, server: 'other.example' } })

    await cell(wrapper, 'wifi.password', 'set').get('[data-action="reset"]').trigger('click')
    await flushPromises()
    expect(bar(wrapper).text()).toContain('Wi-Fi › Password: not set')
    await save(wrapper)
    expect(sent()[1]).toEqual({ wifi: { password: null }, mqtt: { enable: true, server: 'other.example' } })
  })

  it('keeps an open change through Refresh and through a read of the device', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    saved = { mqtt: { server: 'third.example' } }
    await wrapper.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="settings-read"]').trigger('click')
    await flushPromises()

    expect(box(wrapper, 'mqtt.server').element.value).toBe('other.example')
    expect(wrapper.get('[data-testid="overrides-stale"]').text()).toContain('saved overrides changed')
  })

  it('saves nothing over a value saved elsewhere since the page read it', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    saved = { mqtt: { server: 'third.example' } }

    await save(wrapper)

    expect(sent()).toEqual([])
    expect(wrapper.find('[data-testid="overrides-stale"]').exists()).toBe(true)
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()
    expect(bar(wrapper).exists()).toBe(false)
    expect(box(wrapper, 'mqtt.server').element.value).toBe('third.example')
  })

  it('starts another device without the changes of the first', async () => {
    const { wrapper, router } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    await router.push('/devices/8')
    await flushPromises()

    expect(bar(wrapper).exists()).toBe(false)
    await openGroup(wrapper, 'mqtt')
    expect(box(wrapper, 'mqtt.server').element.value).toBe('broker.example')
  })

  it('names the refused field at its line, in a group it opens', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new TemplateSaveError('Validation failed', [{ path: 'mqtt.server', message: 'no such host' }]))
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    await wrapper.get('[data-group="mqtt"] button.toggle').trigger('click')

    await save(wrapper)

    expect(cell(wrapper, 'mqtt.server', 'set').get('.field-error').text()).toBe('no such host')
    expect(wrapper.get('[data-testid="override-save-errors"]').text()).toContain('MQTT › Server: no such host')
    expect(box(wrapper, 'mqtt.server').element.value).toBe('other.example')
  })

  it('sends one save for two quick presses, and takes no typing while it runs', async () => {
    let answer: (value: unknown) => void = () => {}
    api.setDeviceOverridesNew.mockReturnValue(new Promise((resolve) => (answer = resolve)) as never)
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    void saveButton(wrapper).trigger('click')
    await save(wrapper)

    expect(sent()).toHaveLength(1)
    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeDefined()
    answer({ overrides: saved })
    await flushPromises()
    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeUndefined()
  })

  it('still saves to the device that was left while the saved settings were being read', async () => {
    const { wrapper, router } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    let read: () => void = () => {}
    api.getDeviceOverridesNew.mockReturnValueOnce(new Promise((resolve) => (read = () => resolve({ overrides: saved }))) as never)

    await saveButton(wrapper).trigger('click')
    await router.push('/devices/8')
    await flushPromises()
    read()
    await flushPromises()

    expect(api.setDeviceOverridesNew.mock.calls).toEqual([['7', { ...SAVED, mqtt: { enable: true, server: 'other.example' } }]])
  })

  it('names each box by its setting, and says once that changes are not saved', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    expect(box(wrapper, 'mqtt.server').attributes('aria-label')).toBe('MQTT › Server')
    // Two sections can have a "Password": the box and its button say which.
    await openGroup(wrapper, 'wifi')
    expect(box(wrapper, 'wifi.password').attributes('aria-label')).toBe('Wi-Fi › Password')
    expect(cell(wrapper, 'wifi.password', 'set').get('[data-action="reset"]').attributes('aria-label')).toBe('Reset Wi-Fi › Password')

    const status = () => wrapper.get('span.said[role="status"]').text()
    expect(status()).toBe('')
    await type(wrapper, 'mqtt.server', 'o')
    expect(status()).toBe('You have changes that are not saved.')
    await type(wrapper, 'mqtt.server', 'ot')
    expect(status()).toBe('You have changes that are not saved.')
  })

  it('keeps the boxes off until the save that runs has answered, whatever an earlier one still does', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    let refreshed: () => void = () => {}
    api.getConfigStatusNew.mockReturnValueOnce(new Promise((resolve) => (refreshed = () => resolve({ pending_changes: true } as never))) as never)
    await save(wrapper)

    await type(wrapper, 'mqtt.port', '8883')
    api.setDeviceOverridesNew.mockReturnValueOnce(new Promise(() => {}) as never)
    await save(wrapper)
    refreshed()
    await flushPromises()

    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeDefined()
  })

  it('takes no typing while the overrides are cleared', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    api.deleteDeviceOverridesNew.mockReturnValue(new Promise(() => {}) as never)
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    await wrapper.findAll('button').find((b) => b.text() === 'Clear All')!.trigger('click')

    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeDefined()
  })

  it('shows the newer saved value when an outdated change is typed back', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    saved = { mqtt: { server: 'third.example' } }
    await wrapper.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()

    await type(wrapper, 'mqtt.server', 'broker.example')

    expect(bar(wrapper).exists()).toBe(false)
    expect(box(wrapper, 'mqtt.server').element.value).toBe('third.example')
  })

  it('puts a saved password back when what was typed over it is deleted again', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'x')
    await type(wrapper, 'wifi.password', '')

    expect(bar(wrapper).exists()).toBe(false)
  })

  // The server sets a port from the address, and a model-wide power limit on each channel.
  it('gives no box to a value that another setting puts there', async () => {
    api.getDesiredConfigNew.mockResolvedValue({
      config: {}, sources: {}, inherited: {}, inherited_sources: {},
      comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('mqtt.port', { set: 8883, source: 'device-override' })] },
    } as never)
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(wrapper.find('tr[data-path="mqtt.port"] input').exists()).toBe(false)
    expect(cell(wrapper, 'mqtt.port', 'set').text()).toContain('8883')
  })

  it('shows no JSON view while a password typed in a line is not saved', async () => {
    const { wrapper } = await mountTab()
    await wrapper.findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    const formOnly = () => wrapper.getComponent({ name: 'ConfigEditor' }).props('formOnly')
    await type(wrapper, 'mqtt.server', 'other.example')
    expect(formOnly()).toBe(false)

    await type(wrapper, 'wifi.password', 'hunter2-made-up')
    expect(formOnly()).toBe(true)

    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()
    expect(formOnly()).toBe(false)
  })

  it('says what is wrong with a box to someone who comes back to it', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new TemplateSaveError('Validation failed', [{ path: 'mqtt.server', message: 'no such host' }]))
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    await save(wrapper)

    const input = box(wrapper, 'mqtt.server')
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(wrapper.get(`[id="${input.attributes('aria-describedby')}"]`).text()).toBe('no such host')
  })

  it('keeps an emptied password emptied when something typed over it is deleted again', async () => {
    saved = { wifi: { password: '' } }
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'x')
    await type(wrapper, 'wifi.password', '')

    expect(bar(wrapper).exists()).toBe(false)
  })

  it('gives no box to a port in the server address when the server sends no comparison', async () => {
    saved = { mqtt: { server: 'broker.example:8883' } }
    api.getDesiredConfigNew.mockResolvedValue({ config: {}, sources: {}, inherited: {}, inherited_sources: {}, comparison: null } as never)
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(wrapper.find('tr[data-path="mqtt.server"] input').exists()).toBe(true)
    expect(wrapper.find('tr[data-path="mqtt.port"] input').exists()).toBe(false)
  })

  it('opens the JSON view again once the typed password is taken back', async () => {
    const { wrapper } = await mountTab()
    await wrapper.findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    const formOnly = () => wrapper.getComponent({ name: 'ConfigEditor' }).props('formOnly')
    await type(wrapper, 'mqtt.server', 'other.example')
    await type(wrapper, 'wifi.password', 'x')
    await type(wrapper, 'wifi.password', '')

    expect(formOnly()).toBe(false)
  })

  it('says in the bar why it will not save, also when the line is gone', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.port', '1.5')

    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="override-save-errors"]').text()).toContain('MQTT › Port')
  })

  it('offers no apply over an open change, and says where a saved one is', async () => {
    pending = true
    const { wrapper } = await mountTab()
    const apply = () => wrapper.findAll('button').find((b) => b.text() === 'Send to device')!
    expect(apply().attributes('disabled')).toBeUndefined()

    await type(wrapper, 'mqtt.server', 'other.example')
    expect(apply().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="apply-off-why"]').text()).toBe('Save or discard your changes first.')

    await save(wrapper)
    expect(bar(wrapper).exists()).toBe(false)
    expect(wrapper.get('[data-testid="saved-here"]').text()).toBe('Saved here. Not on the device yet: press "Send to device".')
    expect(apply().attributes('disabled')).toBeUndefined()
  })
})

// Every writer of the body being edited, and of the saved copy the changes are counted against.
describe('the lines after a write from somewhere else', () => {
  const press = async (wrapper: VueWrapper<any>, label: string) => {
    await wrapper.findAll('button').find((b) => b.text() === label)!.trigger('click')
    await flushPromises()
  }
  const editor = (wrapper: VueWrapper<any>) => wrapper.getComponent({ name: 'ConfigEditor' })
  const serverBox = (wrapper: VueWrapper<any>) => box(wrapper, 'mqtt.server').element.value
  const changedElsewhere = () => (saved = { wifi: { password: '********' }, mqtt: { enable: true, server: 'third.example' } })

  it('shows what the form or the JSON view writes, and names it in the bar', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    await press(wrapper, 'Show form')

    editor(wrapper).vm.$emit('update:modelValue', { ...SAVED, mqtt: { enable: true, server: 'form.example' } })
    await flushPromises()

    expect(serverBox(wrapper)).toBe('form.example')
    expect(bar(wrapper).text()).toContain('MQTT › Server: broker.example → form.example')
  })

  it.each([
    ['typed into', async (wrapper: VueWrapper<any>) => type(wrapper, 'mqtt.server', 'other.example')],
    ['reset', async (wrapper: VueWrapper<any>) => cell(wrapper, 'mqtt.server', 'set').get('[data-action="reset"]').trigger('click')],
    ['discarded', async (wrapper: VueWrapper<any>) => wrapper.get('[data-testid="discard-changes"]').trigger('click')],
    ['half typed into', async (wrapper: VueWrapper<any>) => {
      Object.defineProperty(box(wrapper, 'mqtt.port').element, 'validity', { value: { badInput: true }, configurable: true })
      await box(wrapper, 'mqtt.port').setValue('')
    }],
  ])('drops JSON text that does not parse when a line is %s', async (_name, act) => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    await press(wrapper, 'Show form')
    editor(wrapper).vm.$emit('update:draft', '{ broken')
    await flushPromises()
    expect(bar(wrapper).exists()).toBe(true)

    await act(wrapper)
    await flushPromises()

    expect(editor(wrapper).props('draft')).toBe(null)
  })

  it('empties the boxes and drops the open change once Clear All has answered', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { wrapper } = await mountTab()
    api.deleteDeviceOverridesNew.mockImplementation(async () => {
      saved = null as never
      api.getDesiredConfigNew.mockResolvedValue({ config: {}, inherited: {}, comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [] } } as never)
    })
    await type(wrapper, 'mqtt.server', 'other.example')

    await press(wrapper, 'Clear All')

    expect(bar(wrapper).exists()).toBe(false)
    expect(serverBox(wrapper)).toBe('')
    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeUndefined()
  })

  it('shows what a Refresh brings when no change is open', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    changedElsewhere()

    await press(wrapper, 'Refresh')

    expect(serverBox(wrapper)).toBe('third.example')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('keeps the box of an unsaved value when a Refresh brings one saved elsewhere', async () => {
    saved = { wifi: { password: '********' } }
    api.getDesiredConfigNew.mockResolvedValueOnce({ config: {}, inherited: {}, comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [] } } as never)
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    changedElsewhere()

    await press(wrapper, 'Refresh')

    expect(serverBox(wrapper)).toBe('other.example')
  })

  it('shows what the server kept, not what was sent', async () => {
    api.setDeviceOverridesNew.mockImplementation(async () => ({ overrides: changedElsewhere() }) as never)
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    // The answer of the save, not the read of the page that follows it.
    api.getConfigStatusNew.mockRejectedValue(new Error('no answer'))

    await save(wrapper)

    expect(serverBox(wrapper)).toBe('third.example')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('keeps the change in its box when the save fails', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new Error('no answer'))
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    await save(wrapper)

    expect(serverBox(wrapper)).toBe('other.example')
    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeUndefined()
    expect(bar(wrapper).text()).toContain('1 change, not saved:')
  })
})

describe('what a save must not get wrong', () => {
  const compared = (lines: unknown[] | null, inherited: Record<string, unknown> = {}) => ({
    config: {}, sources: {}, inherited, inherited_sources: {},
    comparison: lines && { read_at: '2026-12-01T10:00:00Z', differs: 0, lines },
  }) as never
  const portBox = (wrapper: VueWrapper<any>) => wrapper.find('tr[data-path="mqtt.port"] input')

  it('keeps an empty password of the device that equals the template, when something typed over it is deleted', async () => {
    saved = { wifi: { password: '' } }
    api.getDesiredConfigNew.mockResolvedValue(compared([], { wifi: { password: '' } }))
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'x')
    await type(wrapper, 'wifi.password', '')

    expect(bar(wrapper).exists()).toBe(false)
  })

  it('takes the port box away once a port is typed into the server address', async () => {
    api.getDesiredConfigNew.mockResolvedValue(compared([line('mqtt.port', { state: 'not_set', set: undefined })]))
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    expect(portBox(wrapper).exists()).toBe(true)

    await type(wrapper, 'mqtt.server', 'broker.example:8883')

    expect(portBox(wrapper).exists()).toBe(false)
  })

  // Apply refuses these texts (apply_service.go), so no second port is offered beside them.
  it.each(['2001:db8::1', '[fd00::1]'])('gives no port box beside the address %s', async (server) => {
    saved = { mqtt: { server } }
    api.getDesiredConfigNew.mockResolvedValue(compared(null))
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(portBox(wrapper).exists()).toBe(false)
  })

  it('keeps the box of a port the body holds beside an address with a port, so it can be reset', async () => {
    saved = { mqtt: { server: 'broker.example:8883', port: 1883 } }
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    expect(portBox(wrapper).exists()).toBe(true)

    await cell(wrapper, 'mqtt.port', 'set').get('[data-action="reset"]').trigger('click')
    await flushPromises()

    expect(portBox(wrapper).exists()).toBe(false)
    expect(bar(wrapper).text()).toContain('MQTT › Port: 1883 → ')
  })

  it('gives an empty box, not the old text, after a value removed elsewhere is discarded', async () => {
    api.getDesiredConfigNew.mockResolvedValueOnce(compared([line('mqtt.server', { set: 'broker.example' })]))
    api.getDesiredConfigNew.mockResolvedValue(compared([]))
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    saved = { wifi: { password: '********' } }

    await save(wrapper)
    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()

    expect(box(wrapper, 'mqtt.server').element.value).toBe('')
  })

  it('does not reset a number while what is typed is no number yet', async () => {
    saved = { mqtt: { server: 'broker.example', port: 8883 } }
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    const input = box(wrapper, 'mqtt.port')
    Object.defineProperty(input.element, 'validity', { value: { badInput: true }, configurable: true })

    await input.setValue('')

    expect(bar(wrapper).text()).toContain('MQTT › Port: Enter a complete number.')
    expect(cell(wrapper, 'mqtt.port', 'set').get('.field-error').text()).toBe('Enter a complete number.')
    await type(wrapper, 'mqtt.server', 'other.example')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()

    Object.defineProperty(input.element, 'validity', { value: { badInput: false }, configurable: true })
    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()
    expect(cell(wrapper, 'mqtt.port', 'set').find('.field-error').exists()).toBe(false)
  })

  it.each([
    ['it is reset', async (wrapper: VueWrapper<any>) => cell(wrapper, 'mqtt.port', 'set').get('[data-action="reset"]').trigger('click')],
    ['a whole number is typed', async (wrapper: VueWrapper<any>) => {
      Object.defineProperty(box(wrapper, 'mqtt.port').element, 'validity', { value: { badInput: false }, configurable: true })
      await box(wrapper, 'mqtt.port').setValue('1884')
    }],
  ])('lets Save on again after an incomplete number once %s', async (_name, act) => {
    saved = { mqtt: { server: 'broker.example', port: 8883 } }
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    Object.defineProperty(box(wrapper, 'mqtt.port').element, 'validity', { value: { badInput: true }, configurable: true })
    await box(wrapper, 'mqtt.port').setValue('')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()

    await act(wrapper)
    await flushPromises()

    expect(saveButton(wrapper).attributes('disabled')).toBeUndefined()
  })

  it('keeps the box of a half-typed port when the server address takes a port', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    Object.defineProperty(box(wrapper, 'mqtt.port').element, 'validity', { value: { badInput: true }, configurable: true })
    await box(wrapper, 'mqtt.port').setValue('')

    await type(wrapper, 'mqtt.server', 'other.example:8883')

    expect(portBox(wrapper).exists()).toBe(true)
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('keeps Save off on what the form refuses when the table has no schema', async () => {
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('no answer'))
    const { wrapper } = await mountTab()
    await wrapper.findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    const editor = wrapper.getComponent({ name: 'ConfigEditor' })

    editor.vm.$emit('update:modelValue', { ...SAVED, mqtt: { enable: true } })
    editor.vm.$emit('update:valid', false)
    await flushPromises()

    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  const toggleForm = async (wrapper: VueWrapper<any>) => {
    await wrapper.findAll('button').find((b) => b.text() === 'Show form' || b.text() === 'Hide form')!.trigger('click')
    await flushPromises()
  }

  // Without a schema nothing knows that an empty one is a secret, and the server keeps a secret that is absent.
  it('sends null for a password reset in the form, also when the form is hidden and the table has no schema', async () => {
    saved = { ...SAVED, wifi: { password: '' } }
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('no answer'))
    const { wrapper } = await mountTab({ ConfigEditor: false })
    await toggleForm(wrapper)
    await wrapper.get('[data-section="wifi"] [data-path="wifi.password"] [data-action="reset"]').trigger('click')
    await toggleForm(wrapper)

    await save(wrapper)

    expect(sent()).toEqual([{ ...SAVED, wifi: { password: null } }])
  })

  it('names in the bar what the form refuses, also when it is hidden and the table has no schema', async () => {
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('no answer'))
    const { wrapper } = await mountTab({ ConfigEditor: false })
    await toggleForm(wrapper)
    wrapper.getComponent({ name: 'ConfigEditor' }).vm.$emit('update:modelValue', { mqtt: { port: 'not a number' } })
    await flushPromises()

    await toggleForm(wrapper)

    expect(bar(wrapper).get('[data-testid="override-save-errors"]').text()).toContain('MQTT › Port')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('judges the next device by no schema of the last one', async () => {
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('no answer'))
    const { wrapper, router } = await mountTab({ ConfigEditor: false })
    await toggleForm(wrapper)
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('no answer'))
    await router.push('/devices/8')
    await flushPromises()
    await toggleForm(wrapper)

    wrapper.getComponent({ name: 'ConfigEditor' }).vm.$emit('update:modelValue', { mqtt: { port: 'not a number' } })
    await flushPromises()

    expect(saveButton(wrapper).attributes('disabled')).toBeUndefined()
  })
})

// ginsys/shelly-manager#1067: a box for each channel setting, known by the channel's id.
describe('a change made in the line of a channel', () => {
  const channel = { type: 'object', properties: { id: field('integer'), name: field('string', { title: 'Name' }),
    auto_off: field('integer', { title: 'Auto off' }), max_power: field('integer', { title: 'Max power' }) } }
  const withChannels = { ...schema, properties: {
    ...schema.properties,
    system: { type: 'object', title: 'System', properties: { device: { type: 'object', properties: { mode: field('string') } } } },
    power_metering: { type: 'object', title: 'Power', properties: { max_power: field('integer', { title: 'Power limit' }) } },
    relay: { type: 'object', title: 'Relay', properties: { relays: { type: 'array', items: channel } } },
  } } as unknown as ConfigSchema
  const of = (place: number, key: string, id: number, more: Record<string, unknown> = {}) =>
    line(`relay.relays.${place}.${key}`, { state: 'not_set', set: undefined, item: id, ...more })
  // What the server compares next; a test changes it to move or remove the places.
  let served: Record<string, unknown>
  const serve = (lines: unknown[], more: Record<string, unknown> = {}, inherited: Record<string, unknown> = {}, sources = {}) => {
    served = { inherited, inherited_sources: sources, comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines, ...more } }
  }
  beforeEach(() => {
    saved = {}
    vi.mocked(getConfigSchema).mockResolvedValue(withChannels)
    serve([of(0, 'name', 1), of(1, 'name', 3)])
    api.getDesiredConfigNew.mockImplementation(async () => ({ config: {}, sources: {}, ...served }) as never)
  })
  const refresh = async (wrapper: VueWrapper<any>) => {
    await wrapper.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()
  }
  async function halfType(wrapper: VueWrapper<any>, path: string) {
    const element = box(wrapper, path).element
    Object.defineProperty(element, 'validity', { value: { badInput: true }, configurable: true })
    await box(wrapper, path).setValue('')
    await flushPromises()
  }

  it('saves a channel of a device with nothing set under its id, and channel 0 first', async () => {
    serve([of(0, 'name', 0), of(1, 'name', 1)])
    const { wrapper } = await mountTab()

    await type(wrapper, 'relay.relays.1.name', 'Porch')
    await type(wrapper, 'relay.relays.0.name', 'Hall')
    expect(bar(wrapper).text()).toContain('Relay 1 › Name: not set → Porch')
    await save(wrapper)

    expect(sent()).toEqual([{ relay: { relays: [{ id: 0, name: 'Hall' }, { id: 1, name: 'Porch' }] } }])
  })

  it('keeps what is typed at its channel when the places move and when the comparison fails', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'relay.relays.3.name', 'Porch')

    serve([of(0, 'name', 0), of(1, 'name', 1), of(2, 'name', 3)])
    await refresh(wrapper)
    expect(box(wrapper, 'relay.relays.3.name').element.value).toBe('Porch')

    serve([], { reason: 'The reading cannot be compared.' })
    await refresh(wrapper)
    expect(box(wrapper, 'relay.relays.3.name').element.value).toBe('Porch')

    await save(wrapper)
    expect(sent()).toEqual([{ relay: { relays: [{ id: 3, name: 'Porch' }] } }])
  })

  it('never saves a half-typed number and keeps the saved value, also when the rows go', async () => {
    saved = { relay: { relays: [{ id: 3, auto_off: 60 }] } }
    serve([of(0, 'auto_off', 3, { state: 'same', set: 60 })])
    pending = true
    const { wrapper } = await mountTab()
    await type(wrapper, 'relay.relays.3.auto_off', '9')
    await halfType(wrapper, 'relay.relays.3.auto_off')

    await box(wrapper, 'relay.relays.3.auto_off').trigger('blur')
    serve([], { reason: 'The reading cannot be compared.' })
    await refresh(wrapper)
    await wrapper.get('[data-group="relay"] button.toggle').trigger('click')

    expect(cell(wrapper, 'relay.relays.3.auto_off', 'set').get('.field-error').text()).toBe('Enter a complete number.')
    expect(bar(wrapper).text()).toContain('Relay 3 › Auto off: Enter a complete number.')
    expect(bar(wrapper).findAll('li')).toHaveLength(1)
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.attributes('disabled')).toBeDefined()

    // The other box of the channel can be saved once the number is gone; the saved one stays.
    await box(wrapper, 'relay.relays.3.auto_off').trigger('input')
    await type(wrapper, 'relay.relays.3.name', 'Porch')
    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()
    await type(wrapper, 'relay.relays.3.name', 'Porch')
    await save(wrapper)
    expect(sent()).toEqual([{ relay: { relays: [{ id: 3, auto_off: 60, name: 'Porch' }] } }])
  })

  it('writes nothing over half-typed text, and empties the box at Discard', async () => {
    saved = { relay: { relays: [{ id: 3, auto_off: 60 }] } }
    serve([of(0, 'auto_off', 3, { state: 'same', set: 60 })])
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')
    const element = box(wrapper, 'relay.relays.3.auto_off').element
    const emptied = vi.fn()
    Object.defineProperty(element, 'value', { get: () => '', set: emptied, configurable: true })
    emptied.mockClear()
    await halfType(wrapper, 'relay.relays.3.auto_off')
    await box(wrapper, 'relay.relays.3.auto_off').trigger('blur')
    // The saved 60 stands in the body again, and is not written into the box: the one write is the test's own.
    expect(emptied.mock.calls).toEqual([['']])
    emptied.mockClear()

    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()

    expect(emptied).toHaveBeenCalledWith('')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('removes the entry with its last setting, and shows the template value with its name again', async () => {
    saved = { relay: { relays: [{ id: 3, name: 'Porch' }] } }
    serve([of(0, 'name', 3, { state: 'same', set: 'Porch' })], {}, { relay: { relays: [{ id: 3, name: 'Lamp' }] } }, { 'relay.relays.0.name': 'House' })
    const { wrapper } = await mountTab()

    await type(wrapper, 'relay.relays.3.name', '')

    expect(box(wrapper, 'relay.relays.3.name').attributes('placeholder')).toBe('Lamp')
    expect(cell(wrapper, 'relay.relays.3.name', 'set').text()).toContain('House')
    await save(wrapper)
    expect(sent()).toEqual([{}])
  })

  it('says the limit for all channels in the bar, not "not set"', async () => {
    serve([line('system.device.mode', { state: 'not_set', set: undefined, device: 'relay' }),
      of(0, 'max_power', 0, { state: 'same', set: 1000, device: 1000 })], {}, { power_metering: { max_power: 1000 } })
    const { wrapper } = await mountTab()

    await type(wrapper, 'relay.relays.0.max_power', '500')
    expect(bar(wrapper).text()).toContain('Relay 0 › Max power: 1000 (all channels) → 500')
    await save(wrapper)
    await cell(wrapper, 'relay.relays.0.max_power', 'set').get('[data-action="reset"]').trigger('click')

    expect(bar(wrapper).text()).toContain('Relay 0 › Max power: 500 → 1000 (all channels)')
    expect(box(wrapper, 'relay.relays.0.max_power').attributes('placeholder')).toBe('1000')
  })

  it('names the channel of a refused setting, not its place', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new TemplateSaveError('Validation failed', [{ path: 'relay.relays.0.name', message: 'too long' }]))
    const { wrapper } = await mountTab()
    await type(wrapper, 'relay.relays.3.name', 'Porch')

    await save(wrapper)

    expect(cell(wrapper, 'relay.relays.3.name', 'set').get('.field-error').text()).toBe('too long')
    expect(bar(wrapper).get('[data-testid="override-save-errors"]').text()).toBe('Relay 3 › Name: too long')
  })

  it.each([
    ['half typed', async (wrapper: VueWrapper<any>) => {
      await halfType(wrapper, 'relay.relays.3.auto_off')
      Object.defineProperty(box(wrapper, 'relay.relays.3.auto_off').element, 'validity', { value: { badInput: false }, configurable: true })
      await box(wrapper, 'relay.relays.3.auto_off').setValue('')
    }],
    ['typed and emptied', async (wrapper: VueWrapper<any>) => {
      await type(wrapper, 'relay.relays.3.auto_off', '5')
      await type(wrapper, 'relay.relays.3.auto_off', '')
    }],
  ])('keeps a saved channel entry that holds only its id when a number is %s', async (_name, act) => {
    saved = { relay: { relays: [{ id: 3 }] } }
    serve([of(0, 'auto_off', 3)])
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')

    await act(wrapper)
    await flushPromises()

    expect(bar(wrapper).exists()).toBe(false)
    await type(wrapper, 'mqtt.server', 'other.example')
    await save(wrapper)
    expect(sent()).toEqual([{ relay: { relays: [{ id: 3 }] }, mqtt: { server: 'other.example' } }])
  })

  it('keeps a half-typed box, and Save off, when a refresh finds its channel gone', async () => {
    saved = { relay: { relays: [{ id: 3, auto_off: 60 }] } }
    serve([of(0, 'auto_off', 3, { state: 'same', set: 60 })])
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')
    await halfType(wrapper, 'relay.relays.3.auto_off')

    serve([line('relay.relays.0', { state: 'differs', why: 'not_on_device', item: 3 })])
    await refresh(wrapper)

    expect(bar(wrapper).text()).toContain('Relay 3 › Auto off: Enter a complete number.')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('tr[data-path="relay.relays.3.auto_off"] input').exists()).toBe(false)
  })

  it('names the place of a refused setting where two entries have one id', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new TemplateSaveError('Validation failed', [{ path: 'relay.relays.1.auto_off', message: 'Must be a whole number' }]))
    const { wrapper } = await mountTab()
    await wrapper.findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    wrapper.getComponent({ name: 'ConfigEditor' }).vm.$emit('update:modelValue',
      { relay: { relays: [{ id: 3, name: 'A' }, { id: 3, auto_off: 'bad' }] } })
    await flushPromises()

    await save(wrapper)

    expect(bar(wrapper).get('[data-testid="override-save-errors"]').text()).toContain('relay.relays.1.auto_off: Must be a whole number')
  })

  it('removes an entry with its last setting, also after another box was typed in and emptied', async () => {
    saved = { relay: { relays: [{ id: 1, name: 'Lamp' }] } }
    serve([of(0, 'name', 1, { state: 'same', set: 'Lamp' }), of(0, 'auto_off', 1)])
    const { wrapper } = await mountTab()

    await type(wrapper, 'relay.relays.1.name', '')
    await type(wrapper, 'relay.relays.1.auto_off', '5')
    await type(wrapper, 'relay.relays.1.auto_off', '')
    await save(wrapper)

    expect(sent()).toEqual([{}])
  })

  it('keeps the saved order of the channels when a value is typed and emptied', async () => {
    saved = { relay: { relays: [{ id: 1 }, { id: 0, name: 'Lamp' }] } }
    serve([of(0, 'auto_off', 1), of(1, 'name', 0, { state: 'same', set: 'Lamp' })])
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')

    await type(wrapper, 'relay.relays.1.auto_off', '5')
    await type(wrapper, 'relay.relays.1.auto_off', '')

    expect(bar(wrapper).exists()).toBe(false)
  })

  it('keeps the box of an unsaved value when a refresh finds its channel gone', async () => {
    serve([of(0, 'auto_off', 3)])
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')
    await halfType(wrapper, 'relay.relays.3.auto_off')
    serve([line('relay.relays.0', { state: 'differs', why: 'not_on_device', item: 3 })])
    await refresh(wrapper)

    Object.defineProperty(box(wrapper, 'relay.relays.3.auto_off').element, 'validity', { value: { badInput: false }, configurable: true })
    await box(wrapper, 'relay.relays.3.auto_off').setValue('5')
    await flushPromises()

    expect(box(wrapper, 'relay.relays.3.auto_off').element.value).toBe('5')
    expect(bar(wrapper).text()).toContain('Relay 3 › Auto off')
  })
})
