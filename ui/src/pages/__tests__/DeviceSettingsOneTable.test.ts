import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import * as configNewApi from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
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

// ginsys/shelly-manager#1067: each setting is shown once, in the table, and nothing a person saved is
// out of reach there. Every device and address here is made up, and nothing leaves the test.
const api = vi.mocked(configNewApi)
enableAutoUnmount(afterEach)

const field = (type: string, more: Record<string, unknown> = {}) => ({ type, 'x-applicable': true, ...more })
const texts = field('array', { title: 'Schedule Rules', items: { type: 'string' } })
const schema = {
  type: 'object',
  'x-device-type': 'SHSW-25',
  'x-apply-supported': true,
  properties: {
    mqtt: { type: 'object', title: 'MQTT', properties: { server: field('string', { title: 'Server' }), port: field('integer', { title: 'Port' }) } },
    relay: {
      type: 'object',
      title: 'Relay',
      properties: {
        relays: {
          type: 'array',
          items: { type: 'object', properties: { id: field('integer'), name: field('string', { title: 'Name' }), schedule_rules: texts } },
        },
      },
    },
    power_metering: { type: 'object', title: 'Power', properties: { max_power: field('integer', { title: 'Power limit' }) } },
    actions: {
      type: 'array',
      title: 'Actions',
      items: {
        type: 'object',
        properties: {
          name: field('string'), index: field('integer'), enabled: field('boolean'),
          secret_urls: field('array', { items: { type: 'string' } }),
        },
      },
    },
  },
} as unknown as ConfigSchema

const MASK = '********'
const HALL = { name: 'out_on_url', index: 0, enabled: true, secret_urls: [MASK] }
const line = (path: string, more: Record<string, unknown> = {}) => ({ path, state: 'same', set: 'x', device: 'x', ...more })
const NAME_LINE = line('relay.relays.0.name', { state: 'not_set', set: undefined, item: 3 })

let saved: Record<string, any>
let inherited: Record<string, any>
let comparison: Record<string, unknown> | null

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  forgetReads()
  saved = { mqtt: { server: 'broker.example' } }
  inherited = {}
  comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('mqtt.server'), NAME_LINE] }
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
  vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  api.getDeviceTemplatesNew.mockResolvedValue({ templates: [], template_ids: [] } as never)
  api.getDeviceOverridesNew.mockImplementation(async () => ({ overrides: JSON.parse(JSON.stringify(saved)) }) as never)
  api.getDesiredConfigNew.mockImplementation(async () => ({
    config: {}, sources: {}, inherited, inherited_sources: {}, comparison,
  }) as never)
  api.getConfigStatusNew.mockResolvedValue({ config_applied: true, pending_changes: false } as never)
  api.setDeviceOverridesNew.mockImplementation(async (_id, body) => {
    saved = JSON.parse(JSON.stringify(body))
    return { overrides: saved } as never
  })
  api.deleteDeviceOverridesNew.mockImplementation(async () => { saved = {} })
})
afterEach(() => {
  vi.restoreAllMocks()
})

async function mountTab() {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/devices/:id', component: DeviceSettingsTab }] })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } }, attachTo: document.body })
  await flushPromises()
  return wrapper
}

type Page = VueWrapper<any>
const rowOf = (path: string) => `tr[data-path="${path}"]`
async function open(wrapper: Page, path: string) {
  const toggle = wrapper.get(`[data-group="${path.split('.')[0]}"] button.toggle`)
  if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
}
const setCell = (wrapper: Page, path: string) => wrapper.get(`${rowOf(path)} [data-cell="set"]`)
const box = (wrapper: Page, path: string) => setCell(wrapper, path).get<HTMLInputElement>('input, select, textarea')
async function type(wrapper: Page, path: string, value: string) {
  await open(wrapper, path)
  await box(wrapper, path).setValue(value)
  await flushPromises()
}
const button = (wrapper: Page, within: string, text: string) =>
  wrapper.get(within).findAll('button').find((b) => b.text() === text)
async function press(wrapper: Page, within: string, text: string) {
  await button(wrapper, within, text)!.trigger('click')
  await flushPromises()
}
const bar = (wrapper: Page) => wrapper.get('[data-testid="change-bar"]').text()
const saveButton = (wrapper: Page) => wrapper.get('[data-testid="save-overrides"]')
async function save(wrapper: Page) {
  await saveButton(wrapper).trigger('click')
  await flushPromises()
}
const sent = () => api.setDeviceOverridesNew.mock.calls.map((call) => call[1])

describe('the card "Device Overrides" is gone', () => {
  it('offers no second editor and no button that clears at once', async () => {
    const wrapper = await mountTab()

    expect(wrapper.text()).not.toContain('Device Overrides')
    expect(wrapper.findAll('button').map((b) => b.text())).not.toEqual(expect.arrayContaining(['Show form']))
    expect(wrapper.findAll('button').map((b) => b.text())).not.toContain('Clear All')
  })
})

describe('a list of text values has its box in its line', () => {
  it('takes one rule per line and names the change without the rules', async () => {
    const wrapper = await mountTab()
    await type(wrapper, 'relay.relays.3.schedule_rules', '0700-0123456-on\n2300-0123456-off')

    expect(bar(wrapper)).toContain('Relay 3 › Schedule Rules: changed')
    await save(wrapper)
    expect(sent()[0].relay).toEqual({ relays: [{ id: 3, schedule_rules: ['0700-0123456-on', '2300-0123456-off'] }] })
  })

  it('can set an empty list over the rules of a template', async () => {
    inherited = { relay: { relays: [{ id: 3, schedule_rules: ['0700-0123456-on'] }] } }
    const wrapper = await mountTab()
    await open(wrapper, 'relay')
    await press(wrapper, rowOf('relay.relays.3.schedule_rules'), 'Use an empty list')
    await save(wrapper)

    expect(sent()[0].relay).toEqual({ relays: [{ id: 3, schedule_rules: [] }] })
  })
})

describe('the actions', () => {
  it('give the box no state of its own above the lines of the saved actions', async () => {
    saved = { actions: [HALL] }
    comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('actions.0.enabled', { item: 0, set: true, device: true })] }
    const wrapper = await mountTab()
    await open(wrapper, 'actions')

    expect(wrapper.get(`${rowOf('actions')} [data-cell="state"]`).text()).toBe('—')
  })

  it('count the settings of an action, not the box above them', async () => {
    comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('actions.0.enabled', { item: 0, state: 'not_set', set: undefined })] }
    const wrapper = await mountTab()

    expect(wrapper.get('[data-group="actions"]').text()).toContain('nothing set here, 2 settings')
  })

  it('have a box in their group also when none is saved, and the bar names no address', async () => {
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify([{ ...HALL, secret_urls: ['http://hall.example/on'] }]))

    expect(bar(wrapper)).toContain('Actions: changed')
    expect(bar(wrapper)).not.toContain('hall.example')
    await save(wrapper)
    expect(sent()[0].actions).toEqual([{ ...HALL, secret_urls: ['http://hall.example/on'] }])
  })

  it('can be removed with "Reset"', async () => {
    saved = { actions: [HALL] }
    const wrapper = await mountTab()
    await open(wrapper, 'actions')
    await press(wrapper, rowOf('actions'), 'Reset')
    await save(wrapper)

    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['an address added beside the saved ones', [{ ...HALL, secret_urls: [MASK, 'http://hall.example/on'] }]],
    ['a renamed action', [{ ...HALL, name: 'out_off_url' }]],
    ['another channel', [{ ...HALL, index: 1 }]],
    ['a second action that copies the mask', [HALL, { ...HALL, name: 'out_off_url' }]],
    ['one action named twice', [HALL, HALL]],
  ])('keeps Save off for %s', async (_case, actions) => {
    saved = { actions: [HALL] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify(actions))

    expect(bar(wrapper)).toContain('The saved addresses cannot be shown. To change them, enter all addresses again.')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('saves another field of an action whose addresses stay', async () => {
    saved = { actions: [HALL] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify([{ ...HALL, enabled: false }]))
    await save(wrapper)

    expect(sent()[0].actions).toEqual([{ ...HALL, enabled: false }])
  })

  it('keeps the saved addresses when a changed action reads like the one of a template', async () => {
    saved = { actions: [HALL] }
    inherited = { actions: [{ ...HALL, enabled: false }] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify([{ ...HALL, enabled: false }]))
    await save(wrapper)

    expect(sent()[0]?.actions).toEqual([{ ...HALL, enabled: false }])
  })

  it('sends null for an address list that was taken out of an action that stays', async () => {
    saved = { actions: [HALL] }
    const wrapper = await mountTab()
    const { secret_urls: _gone, ...kept } = HALL
    await type(wrapper, 'actions', JSON.stringify([kept]))
    await save(wrapper)

    expect(sent()[0]?.actions).toEqual([{ ...kept, secret_urls: null }])
  })

  // The server matches a key without regard to its case, so it reads these other than the page does.
  it.each([
    ['the mask under another spelling of the address list', [{ name: 'out_off_url', index: 0, SECRET_URLS: [MASK] }]],
    ['the channel under another spelling', [{ name: 'out_on_url', INDEX: 1, secret_urls: [MASK] }]],
    ['a twin that spells its name another way', [HALL, { NAME: 'out_on_url', index: 0, enabled: false }]],
    ['new addresses under another spelling', [{ name: 'out_on_url', index: 0, SECRET_URLS: ['http://hall.example/on'] }]],
  ])('keeps Save off for %s', async (_case, actions) => {
    saved = { actions: [HALL] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify(actions))

    expect(bar(wrapper)).toContain('An action has only name, index, enabled and secret_urls.')
    expect(bar(wrapper)).not.toContain('hall.example')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it.each([
    ['that is typed without its list', { ...HALL, secret_urls: ['http://hall.example/on'] }],
    ['whose address is typed as a key', { secret_urls: { 'http://hall.example/token': true } }],
  ])('never repeats an address of an action %s', async (_case, typed) => {
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify(typed))

    expect(wrapper.text()).not.toContain('hall.example')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('keeps an action that reads like the one of a template once its addresses are taken out', async () => {
    saved = { actions: [HALL] }
    const { secret_urls: _gone, ...kept } = HALL
    inherited = { actions: [kept] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify([kept]))
    await save(wrapper)

    expect(sent()[0]?.actions).toEqual([{ ...kept, secret_urls: null }])
  })

  it('keeps the addresses saved as none when the template\'s action is typed', async () => {
    saved = { actions: [{ ...HALL, secret_urls: [] }] }
    inherited = { actions: [HALL] }
    const wrapper = await mountTab()
    await type(wrapper, 'actions', JSON.stringify([HALL]))

    // The server keeps no address for this action, so the mask cannot be saved. The line stays the device's.
    expect(bar(wrapper)).toContain('The saved addresses cannot be shown.')
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('takes a saved name that holds the mask for no address', async () => {
    saved = { relay: { relays: [{ id: 3, name: MASK }] } }
    inherited = { relay: { relays: [{ id: 3, name: 'Porch' }] } }
    const wrapper = await mountTab()
    await type(wrapper, 'relay.relays.3.name', 'Porch')
    await save(wrapper)

    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
    expect(api.setDeviceOverridesNew).not.toHaveBeenCalled()
  })

  it('holds Save while a list of settings that failed is asked for again', async () => {
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('no answer'))
    vi.mocked(getConfigSchema).mockReturnValue(new Promise<ConfigSchema>(() => {}))
    const wrapper = await mountTab()
    await press(wrapper, '[data-testid="settings-summary"]', 'Read again')
    await open(wrapper, 'mqtt')
    await press(wrapper, rowOf('mqtt.server'), 'Reset')

    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })

  it('keeps Save off for text that does not parse, keeps the text over a "Read again" and does not repeat it', async () => {
    const wrapper = await mountTab()
    const half = '[{"name":"out_on_url","secret_urls":["http://hall.example/on"'
    await type(wrapper, 'actions', half)
    await press(wrapper, '[data-testid="settings-summary"]', 'Read again')

    expect(box(wrapper, 'actions').element.value).toBe(half)
    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
    expect(bar(wrapper)).toContain('Actions: Must be a JSON list')
    expect(bar(wrapper)).not.toContain('hall.example')
  })
})

describe('a saved value without a box', () => {
  it.each([['with a comparison', true], ['without one', false]])('is shown and can be reset, %s', async (_case, compared) => {
    if (!compared) comparison = null
    saved = { mqtt: { server: 'broker.example', legacy_mode: 'on' }, wifi: { ap: { pass: MASK } } }
    const wrapper = await mountTab()
    await open(wrapper, 'mqtt')
    await open(wrapper, 'wifi')

    expect(setCell(wrapper, 'mqtt.legacy_mode').text()).toContain('on')
    expect(setCell(wrapper, 'wifi.ap.pass').text()).toContain('Set')
    expect(setCell(wrapper, 'wifi.ap.pass').text()).not.toContain(MASK)
    await press(wrapper, rowOf('mqtt.legacy_mode'), 'Reset')
    await press(wrapper, rowOf('wifi.ap.pass'), 'Reset')

    expect(wrapper.get(`${rowOf('mqtt.legacy_mode')} [data-cell="state"]`).text()).toBe('Not saved')
    await save(wrapper)
    expect(sent()).toEqual([{ mqtt: { server: 'broker.example' }, wifi: { ap: { pass: null } } }])
  })

  it('is the whole list where the channels cannot be told apart', async () => {
    saved = { mqtt: { server: 'broker.example' }, relay: { relays: [{ id: 1, name: 'Porch' }, { id: 1, name: 'Yard' }] } }
    const wrapper = await mountTab()
    await open(wrapper, 'relay')

    expect(setCell(wrapper, 'relay.relays').text()).toContain('Porch')
    await press(wrapper, rowOf('relay.relays'), 'Reset the list')
    await save(wrapper)
    expect(sent()).toEqual([{ mqtt: { server: 'broker.example' } }])
  })

  it('is shown for a channel that the device does not have', async () => {
    saved = { relay: { relays: [{ id: 5, name: 'Gone' }] } }
    comparison = {
      read_at: '2026-12-01T10:00:00Z', differs: 1,
      lines: [line('relay.relays.0', { state: 'differs', why: 'not_on_device', item: 5, set: undefined })],
    }
    const wrapper = await mountTab()
    await open(wrapper, 'relay')

    expect(setCell(wrapper, 'relay.relays.5.name').text()).toContain('Gone')
    expect(setCell(wrapper, 'relay.relays.5.name').find('input').exists()).toBe(false)
    await press(wrapper, rowOf('relay.relays.5.name'), 'Reset')
    // A reset waiting for Save gives no box to write the channel again.
    expect(setCell(wrapper, 'relay.relays.5.name').find('input').exists()).toBe(false)
    await save(wrapper)
    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
  })

  it('is the whole list where a saved channel has an id that is none', async () => {
    saved = { mqtt: { server: 'broker.example' }, relay: { relays: [{ id: -1, name: 'Porch' }] } }
    const wrapper = await mountTab()
    await open(wrapper, 'relay')

    await press(wrapper, rowOf('relay.relays'), 'Reset the list')
    await save(wrapper)
    expect(sent()).toEqual([{ mqtt: { server: 'broker.example' } }])
  })

  it('is sent as removed when it is an empty password that the list of settings does not name', async () => {
    saved = { mqtt: { server: 'broker.example' }, wifi: { ap: { pass: '' } } }
    const wrapper = await mountTab()
    await open(wrapper, 'wifi')

    await press(wrapper, rowOf('wifi.ap.pass'), 'Reset')
    await save(wrapper)
    expect(sent()).toEqual([{ mqtt: { server: 'broker.example' }, wifi: { ap: { pass: null } } }])
  })

  it('is shown for the limit of all channels beside the limits per channel', async () => {
    saved = { power_metering: { max_power: 900 } }
    comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('relay.relays.0.max_power', { item: 0 })] }
    const wrapper = await mountTab()
    await open(wrapper, 'power_metering')

    expect(box(wrapper, 'power_metering.max_power').element.value).toBe('900')
  })
})

describe('"Reset everything set on this device"', () => {
  const everything = '[data-testid="reset-everything"]'

  it('opens changes only, which Discard takes back', async () => {
    saved = { mqtt: { server: 'broker.example', port: 1884 } }
    const wrapper = await mountTab()
    await wrapper.get(everything).trigger('click')
    await flushPromises()

    expect(bar(wrapper)).toContain('2 changes, not saved:')
    expect(api.deleteDeviceOverridesNew).not.toHaveBeenCalled()
    expect(api.setDeviceOverridesNew).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="discard-changes"]').trigger('click')
    await open(wrapper, 'mqtt')
    expect(box(wrapper, 'mqtt.port').element.value).toBe('1884')
    expect(wrapper.find('[data-testid="change-bar"]').exists()).toBe(false)
  })

  it('clears with the clear request on Save, and is then gone', async () => {
    const wrapper = await mountTab()
    await wrapper.get(everything).trigger('click')
    await save(wrapper)

    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
    expect(api.setDeviceOverridesNew).not.toHaveBeenCalled()
    expect(wrapper.find(everything).exists()).toBe(false)
  })

  it('clears a saved section that holds no setting', async () => {
    saved = { mqtt: {} }
    const wrapper = await mountTab()
    await wrapper.get(everything).trigger('click')
    await flushPromises()
    await save(wrapper)

    expect(api.deleteDeviceOverridesNew).toHaveBeenCalledTimes(1)
  })

  it('waits for the list of settings before Save, which says what a clear would miss', async () => {
    vi.mocked(getConfigSchema).mockReturnValue(new Promise(() => {}))
    const wrapper = await mountTab()
    await wrapper.get(everything).trigger('click')
    await flushPromises()

    expect(saveButton(wrapper).attributes('disabled')).toBeDefined()
  })
})

describe('the port beside the server', () => {
  it.each([
    ['fe80::1', true],
    ['broker.example', true],
    ['broker.example:1884', false],
    ['[fe80::1]:1884', false],
    ['[fe80::1]', false],
  ])('has a box for the server "%s": %s', async (server, offered) => {
    saved = { mqtt: { server } }
    const wrapper = await mountTab()
    await open(wrapper, 'mqtt')

    expect(setCell(wrapper, 'mqtt.port').find('input').exists()).toBe(offered)
  })

  it.each(['fe80::1', 'other.example'])('has its box once the address is typed as "%s", whatever the last reading said', async (typed) => {
    saved = { mqtt: { server: 'broker.example:1884' } }
    comparison = { read_at: '2026-12-01T10:00:00Z', differs: 0, lines: [line('mqtt.server'), line('mqtt.port', { set: 1884 })] }
    const wrapper = await mountTab()
    await type(wrapper, 'mqtt.server', typed)

    expect(setCell(wrapper, 'mqtt.port').find('input').exists()).toBe(true)
  })
})

describe('a list of settings that does not load', () => {
  it('says so, offers "Reset" only, and loads on "Read again"', async () => {
    saved = { mqtt: { server: 'broker.example' } }
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = await mountTab()
    const sentence = 'The list of settings could not be loaded. Press Read again to try again.'
    await open(wrapper, 'mqtt')

    expect(wrapper.text()).toContain(sentence)
    expect(setCell(wrapper, 'mqtt.server').find('input').exists()).toBe(false)
    expect(button(wrapper, rowOf('mqtt.server'), 'Reset')).toBeDefined()
    await press(wrapper, '[data-testid="settings-summary"]', 'Read again')

    expect(wrapper.text()).not.toContain(sentence)
    expect(setCell(wrapper, 'mqtt.server').find('input').exists()).toBe(true)
  })

  it('is asked for once while an answer is still out', async () => {
    vi.mocked(getConfigSchema).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = await mountTab()
    vi.mocked(getConfigSchema).mockReturnValue(new Promise(() => {}))
    await press(wrapper, '[data-testid="settings-summary"]', 'Read again')
    await press(wrapper, '[data-testid="settings-summary"]', 'Read again')

    expect(getConfigSchema).toHaveBeenCalledTimes(2)
  })
})
