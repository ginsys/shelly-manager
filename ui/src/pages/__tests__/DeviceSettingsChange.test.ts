import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import * as configNewApi from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import { TemplateSaveError } from '@/api/templates'
import { getPasswordsToEnter } from '@/api/passwords'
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

vi.mock('@/api/passwords', () => ({ getPasswordsToEnter: vi.fn() }))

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
  vi.mocked(getPasswordsToEnter).mockResolvedValue({ places: [], storedReadable: false })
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

async function mountTab() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceSettingsTab }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, {
    global: { plugins: [router], stubs: { RouterLink: true } },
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
    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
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
    api.deleteDeviceOverridesNew.mockReturnValue(new Promise(() => {}) as never)
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    await wrapper.get('[data-testid="reset-everything"]').trigger('click')

    await save(wrapper)

    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeDefined()
  })

  it('shows the newer saved value when an outdated change is typed back', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    saved = { mqtt: { server: 'third.example' } }
    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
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
  const serverBox = (wrapper: VueWrapper<any>) => box(wrapper, 'mqtt.server').element.value
  const changedElsewhere = () => (saved = { wifi: { password: '********' }, mqtt: { enable: true, server: 'third.example' } })

  it('empties the boxes and drops the open change once everything set on the device is cleared', async () => {
    const { wrapper } = await mountTab()
    api.deleteDeviceOverridesNew.mockImplementation(async () => {
      saved = null as never
      api.getDesiredConfigNew.mockResolvedValue({ config: {}, inherited: {}, comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [] } } as never)
    })
    await type(wrapper, 'mqtt.server', 'other.example')
    await wrapper.get('[data-testid="reset-everything"]').trigger('click')

    await save(wrapper)

    expect(bar(wrapper).exists()).toBe(false)
    expect(serverBox(wrapper)).toBe('')
    expect(box(wrapper, 'mqtt.server').attributes('disabled')).toBeUndefined()
  })

  it('shows what a Refresh brings when no change is open', async () => {
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    changedElsewhere()

    await press(wrapper, 'Read again')

    expect(serverBox(wrapper)).toBe('third.example')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('keeps the box of an unsaved value when a Refresh brings one saved elsewhere', async () => {
    saved = { wifi: { password: '********' } }
    api.getDesiredConfigNew.mockResolvedValueOnce({ config: {}, inherited: {}, comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [] } } as never)
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    changedElsewhere()

    await press(wrapper, 'Read again')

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
  it.each(['[2001:db8::1]:8883', '[fd00::1]'])('gives no port box beside the address %s', async (server) => {
    saved = { mqtt: { server } }
    api.getDesiredConfigNew.mockResolvedValue(compared(null))
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(portBox(wrapper).exists()).toBe(false)
  })

  it('offers "Reset", and no box, for a port the body holds beside an address with a port', async () => {
    saved = { mqtt: { server: 'broker.example:8883', port: 1883 } }
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')
    expect(portBox(wrapper).exists()).toBe(false)

    await cell(wrapper, 'mqtt.port', 'set').get('button.reset').trigger('click')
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

  // Without a schema nothing knows that an empty one is a secret, and the server keeps a secret that is absent.
  it('sends null for a saved empty password that is reset while the list of settings does not load', async () => {
    saved = { ...SAVED, wifi: { password: '' } }
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('no answer'))
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'wifi')
    await cell(wrapper, 'wifi.password', 'set').get('button').trigger('click')

    await save(wrapper)

    expect(sent()).toEqual([{ ...SAVED, wifi: { password: null } }])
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
    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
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
    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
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
    saved = { relay: { relays: [{ id: 3, name: 'A' }, { id: 3, auto_off: 5 }] } }
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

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

    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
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

// ginsys/shelly-manager#1220: a password of this device whose saved value is gone is read as the same mask as a
// stored one. The list of passwords to enter again says which it is.
describe('a lost password of this device', () => {
  const lose = (...fields: string[]) => vi.mocked(getPasswordsToEnter)
    .mockResolvedValue({ places: [{ kind: 'device_settings', id: 7, name: 'Kitchen', missing: [], fields }], storedReadable: false })
  const passwordCellOf = (wrapper: VueWrapper<any>, path: string) => cell(wrapper, path, 'set')
  const passwordCell = (wrapper: VueWrapper<any>) => passwordCellOf(wrapper, 'wifi.password')

  it('reads as not saved, with an empty box and no mask, and is kept by a save of something else', async () => {
    lose('wifi.password')
    const { wrapper } = await mountTab()
    // The closed group shows the line's value too, where nothing can be typed.
    expect(wrapper.get('[data-group="wifi"]').text()).toContain('Not saved here.')
    expect(wrapper.get('[data-group="wifi"]').text()).not.toContain('Type it again')
    await openGroup(wrapper, 'wifi')

    expect(passwordCell(wrapper).get('[data-note="lost"]').text()).toBe('Not saved here. Type it again.')
    expect(box(wrapper, 'wifi.password').element.value).toBe('')
    expect(box(wrapper, 'wifi.password').attributes('placeholder')).toBe('')
    expect(passwordCell(wrapper).text()).not.toContain('••••')
    await type(wrapper, 'mqtt.server', 'other.example')
    await save(wrapper)

    expect(sent()[0]).toEqual({ wifi: { password: '********' }, mqtt: { enable: true, server: 'other.example' } })
    // Read again, for what the save ended.
    expect(getPasswordsToEnter).toHaveBeenCalledTimes(2)
  })

  it('goes back to what the server gave when it is typed and emptied again', async () => {
    lose('wifi.password')
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'x')
    expect(passwordCell(wrapper).find('[data-note="lost"]').exists()).toBe(false)
    await type(wrapper, 'wifi.password', '')

    expect(passwordCell(wrapper).find('[data-note="lost"]').exists()).toBe(true)
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('is read again once "Save and send" has saved, while the send still runs', async () => {
    lose('wifi.password')
    api.applyDeviceConfigNew.mockReturnValue(new Promise(() => {}) as never)
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'hunter2-made-up')
    await wrapper.get('[data-testid="save-and-send"]').trigger('click')
    await flushPromises()

    expect(api.applyDeviceConfigNew).toHaveBeenCalledTimes(1)
    expect(getPasswordsToEnter).toHaveBeenCalledTimes(2)
  })

  it('reads as not saved, not as "Set", in a line that has no box', async () => {
    // A password the schema does not name: its line has no box, and only "Reset" changes it.
    saved.mqtt.pass = '********'
    lose('mqtt.pass')
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'mqtt')

    expect(passwordCellOf(wrapper, 'mqtt.pass').text()).toContain('Not saved here.')
    expect(passwordCellOf(wrapper, 'mqtt.pass').text()).not.toContain('Type it again')
    expect(passwordCellOf(wrapper, 'mqtt.pass').find('button.reset').exists()).toBe(true)
    expect(passwordCellOf(wrapper, 'mqtt.pass').text()).not.toMatch(/\bSet\b/)
  })

  it('does the same for a lost value that is no password', async () => {
    saved.mqtt.server = '********'
    lose('mqtt.server')
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'x')
    await type(wrapper, 'mqtt.server', '')

    expect(box(wrapper, 'mqtt.server').element.value).toBe('')
    expect(bar(wrapper).exists()).toBe(false)
  })

  // The password a template gives the device is typed on the template page, so its line names the template.
  const loseIn = (name: string, ...fields: string[]) => vi.mocked(getPasswordsToEnter)
    .mockResolvedValue({ places: [{ kind: 'template', id: 2, name, missing: [], fields }], storedReadable: false })
  const inheritsPassword = () => {
    delete saved.wifi
    api.getDesiredConfigNew.mockResolvedValue({
      config: {}, sources: {}, inherited: { wifi: { password: '********' } },
      inherited_sources: { 'wifi.password': 'House' },
      comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: LINES },
    } as never)
  }

  it('reads as not saved where a template gives it, beside the name of the template', async () => {
    inheritsPassword()
    loseIn('House', 'wifi.password')
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'wifi')

    expect(passwordCell(wrapper).get('[data-note="lost"]').text()).toBe('Not saved here.')
    expect(box(wrapper, 'wifi.password').attributes('placeholder')).toBe('')
    expect(passwordCell(wrapper).text()).toContain('House')
    await type(wrapper, 'wifi.password', 'x')
    await type(wrapper, 'wifi.password', '')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('keeps nothing of a lost value that is no password and comes from a template', async () => {
    api.getDesiredConfigNew.mockResolvedValue({
      config: {}, sources: {}, inherited: { mqtt: { server: 'enc:lost' } },
      inherited_sources: { 'mqtt.server': 'House' },
      comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: LINES },
    } as never)
    delete saved.mqtt.server
    loseIn('House', 'mqtt.server')
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'x')
    await type(wrapper, 'mqtt.server', '')

    expect(bar(wrapper).exists()).toBe(false)
  })

  it('counts only the line of whoever gives the value', async () => {
    // The device's own password is saved: what its template has lost says nothing of it.
    loseIn('House', 'wifi.password')
    const own = await mountTab()
    await openGroup(own.wrapper, 'wifi')
    expect(passwordCell(own.wrapper).find('[data-note="lost"]').exists()).toBe(false)
    own.wrapper.unmount()

    // The template gives it: what is lost of the device's own says nothing of it.
    inheritsPassword()
    lose('wifi.password')
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'wifi')
    expect(passwordCell(wrapper).find('[data-note="lost"]').exists()).toBe(false)
  })

  it('reads as not saved in the row of the one action that lost its address', async () => {
    const action = (at: number) => line(`actions.${at}.secret_urls`,
      { state: 'not_checked', secret: true, set: '********', device: undefined, source: 'device-override' })
    api.getDesiredConfigNew.mockResolvedValue({
      config: {}, sources: {}, inherited: {}, inherited_sources: {},
      comparison: { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [action(0), action(1)] },
    } as never)
    lose('actions.1.secret_urls')
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'actions')

    expect(passwordCellOf(wrapper, 'actions.1.secret_urls').text()).toContain('Not saved here.')
    expect(passwordCellOf(wrapper, 'actions.0.secret_urls').text()).not.toContain('Not saved here')
  })

  it('keeps the lost label of a channel that is typed and emptied again', async () => {
    saved.relay = { relays: [{ id: 3, name: 'enc:lost' }] }
    lose('relay.relays.3.name')
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'relay')
    await type(wrapper, 'relay.relays.3.name', 'x')
    await type(wrapper, 'relay.relays.3.name', '')

    expect(box(wrapper, 'relay.relays.3.name').element.value).toBe('')
    expect(bar(wrapper).exists()).toBe(false)
  })

  it('says that it could not check', async () => {
    vi.mocked(getPasswordsToEnter).mockRejectedValue(new Error('no answer'))
    const { wrapper } = await mountTab()

    expect(wrapper.get('[data-testid="lost-unknown"]').text()).toBe('Could not check which passwords are missing here.')
  })

  it('shows nothing new where the lost password is another device\'s', async () => {
    vi.mocked(getPasswordsToEnter)
      .mockResolvedValue({ places: [{ kind: 'device_settings', id: 8, name: 'Hall', missing: [], fields: ['wifi.password'] }], storedReadable: false })
    const { wrapper } = await mountTab()
    await openGroup(wrapper, 'wifi')

    expect(wrapper.text()).not.toContain('Not saved here')
    expect(wrapper.find('[data-testid="lost-unknown"]').exists()).toBe(false)
  })
})
