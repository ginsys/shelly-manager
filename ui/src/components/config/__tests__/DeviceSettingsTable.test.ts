import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import DeviceSettingsTable from '../DeviceSettingsTable.vue'
import { getConfigSchema } from '@/api/typedConfig'
import type { ComparisonLine, KeptComparison } from '@/api/configNew'

vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getConfigSchema: vi.fn(),
}))

const schema = {
  type: 'object',
  properties: {
    system: { type: 'object', title: 'Name and time', properties: { name: { type: 'string', title: 'Name on the device', description: 'The name the device shows' } } },
    mqtt: { type: 'object', title: 'MQTT', properties: { server: { type: 'string', title: 'Server' }, pass: { type: 'string', title: 'Password' } } },
    cloud: { type: 'object', title: 'Shelly cloud', properties: { enable: { type: 'boolean', title: 'Use the cloud' } } },
  },
}

const at = '2026-12-25T09:12:00Z'
const comparison = (lines: ComparisonLine[], extra: Partial<KeptComparison> = {}): KeptComparison => ({
  read_at: at,
  differs: lines.filter((line) => line.state === 'differs').length,
  lines,
  ...extra,
})

const differing: ComparisonLine = { path: 'system.name', state: 'differs', set: 'hall', device: 'porch', source: 'device-override' }
const same: ComparisonLine = { path: 'mqtt.server', state: 'same', set: 'broker', device: 'broker', source: 'House' }
const password: ComparisonLine = { path: 'mqtt.pass', state: 'not_checked', secret: true, source: 'House' }
const deviceOnly: ComparisonLine = { path: 'cloud.enable', state: 'not_set', device: true }

async function table(value: KeptComparison | null | undefined, props: Record<string, unknown> = {}) {
  const wrapper = mount(DeviceSettingsTable, { props: { deviceId: 1, comparison: value, ...props } })
  await flushPromises()
  return wrapper
}
type Table = Awaited<ReturnType<typeof table>>
const cell = (wrapper: Table, path: string, name: string) => wrapper.get(`[data-path="${path}"] [data-cell="${name}"]`).text()
const summary = (wrapper: Table) => wrapper.get('[data-testid="settings-summary"]').text().replace(/\s+/g, ' ')
const group = (wrapper: Table, key: string) => wrapper.get(`[data-group="${key}"]`)
const open = async (wrapper: Table, key: string) => group(wrapper, key).get('button.toggle').trigger('click')

describe('DeviceSettingsTable', () => {
  beforeEach(() => {
    vi.mocked(getConfigSchema).mockReset().mockResolvedValue(schema as any)
  })

  it('is a table with headings, and shows a difference with both values, the source and the state as a word', async () => {
    const wrapper = await table(comparison([differing, same]))

    expect(wrapper.findAll('thead th').map((th) => th.text())).toEqual(['Setting', 'Set here', 'On the device', 'State'])
    expect(cell(wrapper, 'system.name', 'set')).toBe('hall this device')
    expect(cell(wrapper, 'system.name', 'device')).toBe('porch')
    expect(cell(wrapper, 'system.name', 'state')).toBe('Differs')
    expect(wrapper.get('[data-path="system.name"]').text()).toContain('Name on the device')
    expect(wrapper.get('[data-path="system.name"]').text()).toContain('The name the device shows')
  })

  it('opens the group with a difference and closes the others on a line naming what is set', async () => {
    const wrapper = await table(comparison([differing, same]))

    expect(wrapper.find('[data-path="system.name"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="mqtt.server"]').exists()).toBe(false)
    expect(group(wrapper, 'mqtt').text()).toContain('Server broker')
    expect(group(wrapper, 'mqtt').text()).toContain('Same')
    expect(group(wrapper, 'cloud').text()).toContain('nothing set here, 1 setting')
    await open(wrapper, 'mqtt')
    expect(cell(wrapper, 'mqtt.server', 'state')).toBe('Same')
    expect(cell(wrapper, 'mqtt.server', 'set')).toBe('broker House')
  })

  it('names a setting short on a closed line, with the value set apart', async () => {
    const field = (title: string) => ({ type: 'string', title })
    const nested = (title: string) => ({ type: 'object', title, properties: { ssid: field('Network name') } })
    vi.mocked(getConfigSchema).mockResolvedValue({ type: 'object', properties: {
      system: { type: 'object', title: 'Name and time', properties: { device: { type: 'object', title: 'Device', properties: { name: field('Device name') } } } },
      wifi: { type: 'object', title: 'Wi-Fi', properties: { sta: nested('Network'), ap: nested('Own network') } },
    } } as any)
    const wrapper = await table(comparison([
      { path: 'system.device.name', state: 'same', set: 'hall', device: 'hall' },
      { path: 'wifi.sta.ssid', state: 'same', set: 'home', device: 'home' },
      { path: 'wifi.ap.ssid', state: 'same', set: 'plug', device: 'plug' },
    ]))
    const line = (key: string) => group(wrapper, key).get('.set-summary')

    expect(line('system').text()).toBe('Device name hall')
    expect(line('system').get('strong').text()).toBe('hall')
    // Two settings of one short name keep their whole names.
    expect(line('wifi').text()).toBe('Network › Network name home · Own network › Network name plug')
  })

  it('shows the technical name only when asked for', async () => {
    const wrapper = await table(comparison([differing]))

    expect(wrapper.get('[data-path="system.name"]').find('code').exists()).toBe(false)
    await wrapper.get('[data-path="system.name"] button.info').trigger('click')
    expect(wrapper.get('[data-path="system.name"] code').text()).toBe('system.name')
  })

  it('says how many differ and when the device was read, and takes its number from the server', async () => {
    const one = await table(comparison([differing, same]))
    expect(summary(one)).toContain('1 setting differs.')
    expect(summary(one)).toContain(`Read ${new Date(at).toLocaleString()}.`)

    const none = await table(comparison([same]))
    expect(summary(none)).toContain('No difference found.')
    expect(none.text()).not.toMatch(/all is well/i)

    // The page compares nothing: two values that look different stay what the server called them.
    const judged = await table(comparison([{ ...same, set: 'a', device: 'b' }]))
    expect(summary(judged)).toContain('No difference found.')
  })

  it('shows what is not set here, and says once what that means', async () => {
    const wrapper = await table(comparison([deviceOnly]))
    await open(wrapper, 'cloud')

    expect(cell(wrapper, 'cloud.enable', 'set')).toBe('Not set')
    expect(cell(wrapper, 'cloud.enable', 'device')).toBe('Yes')
    expect(cell(wrapper, 'cloud.enable', 'state')).toBe('Not set here')
    expect(wrapper.text().match(/leaves that setting on the device alone/g)).toHaveLength(1)
    expect(summary(wrapper)).toContain('Nothing set here yet.')
  })

  it('never shows a password, and says passwords are not checked', async () => {
    const leaked = { ...password, set: 's3cret', device: 's3cret' } as ComparisonLine
    const wrapper = await table(comparison([leaked, same]))
    await open(wrapper, 'mqtt')

    expect(wrapper.html()).not.toContain('s3cret')
    expect(cell(wrapper, 'mqtt.pass', 'set')).toBe('Set House')
    expect(cell(wrapper, 'mqtt.pass', 'device')).toBe('The device never shows it')
    expect(cell(wrapper, 'mqtt.pass', 'state')).toBe('Not checked')
    expect(group(wrapper, 'mqtt').text()).toContain('Same · password not checked')
    expect(summary(wrapper)).toContain('1 password is not checked: the device never shows it.')
  })

  it('says a device was never read, and compares nothing', async () => {
    const wrapper = await table(comparison([{ path: 'system.name', state: 'not_read', set: 'hall' }], { read_at: null }))
    await open(wrapper, 'system')

    expect(summary(wrapper)).toContain('This device has not been read yet.')
    expect(cell(wrapper, 'system.name', 'device')).toBe('Not read yet')
    expect(cell(wrapper, 'system.name', 'state')).toBe('Not read yet')
    expect(wrapper.text()).not.toContain('No difference found')
  })

  it('gives the reason of a comparison that failed, with every line not checked', async () => {
    const wrapper = await table(comparison([{ path: 'system.name', state: 'not_checked', set: 'hall' }], { reason: 'The reading cannot be compared.' }))
    await open(wrapper, 'cloud')

    expect(summary(wrapper)).toContain('The reading cannot be compared.')
    expect(cell(wrapper, 'cloud.enable', 'state')).toBe('Not checked')
    expect(wrapper.text()).not.toContain('No difference found')
  })

  it('never reads an answer without a comparison as "same"', async () => {
    const wrapper = await table(null)
    await open(wrapper, 'cloud')

    expect(summary(wrapper)).toContain('No comparison from the server.')
    expect(cell(wrapper, 'cloud.enable', 'state')).toBe('Not checked')
    expect(wrapper.text()).not.toMatch(/Same|No difference found/)
  })

  it('lists a channel the device lacks as one line, and names channels', async () => {
    const channels = { type: 'object', properties: { relay: { type: 'object', title: 'Relay', properties: { relays: { type: 'array', items: { type: 'object', properties: { id: { type: 'integer' }, name: { type: 'string', title: 'Name' }, auto_off: { type: 'integer', title: 'Auto off' } } } } } } } }
    vi.mocked(getConfigSchema).mockResolvedValue(channels as any)
    const wrapper = await table(comparison([
      { path: 'relay.relays.0', state: 'differs', why: 'not_on_device', item: 3 },
      { path: 'relay.relays.1.name', state: 'not_set', device: 'lamp', item: 0 },
    ]))

    const rows = wrapper.findAll('[data-group="relay"] tr[data-path]')
    expect(rows.map((row) => row.attributes('data-path'))).toEqual(['relay.relays.0.name', 'relay.relays.0.auto_off', 'relay.relays.3'])
    expect(wrapper.get('[data-path="relay.relays.3"] th').text()).toContain('Relay 3')
    expect(cell(wrapper, 'relay.relays.3', 'device')).toBe('Not on the device')
  })

  it('puts what the model has no setting for in the last group, closed', async () => {
    const wrapper = await table(comparison([differing, { path: 'debug.level', state: 'not_set', device: 2 }]), { extra: { uptime: 4 } })

    const keys = wrapper.findAll('tbody[data-group]').map((body) => body.attributes('data-group'))
    expect(keys.at(-1)).toBe('also-reported')
    expect(wrapper.find('[data-path="uptime"]').exists()).toBe(false)
    await open(wrapper, 'also-reported')
    expect(cell(wrapper, 'debug.level', 'device')).toBe('2')
    expect(cell(wrapper, 'uptime', 'device')).toBe('4')
  })

  it('says what Apply Config would change before it is pressed, five by name', async () => {
    const lines = Array.from({ length: 7 }, (_, i): ComparisonLine => ({ path: `system.s${i}`, state: 'differs', set: 1, device: 2 }))
    const wrapper = await table(comparison([...lines, password]), { applyOffered: true })
    const will = wrapper.get('[data-testid="settings-apply-will"]').text()

    expect(will).toContain('it changes: Name and time › S0 from 2 to 1; ')
    expect(will).toContain('S4 from 2 to 1; and 2 more.')
    expect(will).not.toContain('S5')
    expect(will).toContain('Passwords set here are written too, although nobody can see whether they change.')

    const none = await table(comparison([same]), { applyOffered: true })
    expect(none.get('[data-testid="settings-apply-will"]').text()).toContain('no checked setting changes.')
    const off = await table(comparison([differing]))
    expect(off.find('[data-testid="settings-apply-will"]').exists()).toBe(false)
  })

  it('gives the number the server gave, not one of its own', async () => {
    const wrapper = await table(comparison([differing], { differs: 2 }))

    expect(summary(wrapper)).toContain('2 settings differ.')
  })

  it('calls the addresses of actions unchecked actions, never passwords', async () => {
    const action = { path: 'actions.0.secret_urls', state: 'not_checked', why: 'not_in_reading', secret: true, item: 0, name: 'out_on_url', set: 'http://hall/on' } as ComparisonLine
    const wrapper = await table(comparison([action]), { applyOffered: true })

    expect(summary(wrapper)).toContain('The actions set here are not checked')
    expect(group(wrapper, 'actions').text()).toContain('1 not checked')
    expect(group(wrapper, 'actions').text()).not.toContain('password')
    expect(wrapper.text()).not.toContain('Passwords set here are written too')
    await open(wrapper, 'actions')
    expect(wrapper.html()).not.toContain('http://hall/on')
  })

  it('keeps a password out of the sentence on Send to device', async () => {
    const leaked = { ...password, state: 'differs', set: 's3cret', device: 's3cret' } as ComparisonLine
    const wrapper = await table(comparison([leaked]), { applyOffered: true })

    expect(wrapper.get('[data-testid="settings-apply-will"]').text()).toContain('MQTT › Password to Set.')
    expect(wrapper.html()).not.toContain('s3cret')
  })

  it('says what Send to device writes also where nothing could be compared', async () => {
    const failed = await table(comparison([], { reason: 'The settings stored here cannot be compared.' }), { applyOffered: true })

    expect(failed.get('[data-testid="settings-apply-will"]').text()).toContain('Without a comparison nobody can say what it changes.')
    expect(group(failed, 'mqtt').text()).toContain('2 settings')
    expect(failed.text()).not.toContain('nothing set here')
    const none = await table(null, { applyOffered: true })
    expect(none.get('[data-testid="settings-apply-will"]').text()).toContain('Send to device writes everything set here that the device has.')
    expect(none.text()).not.toContain('nothing set here')
  })

  it('names a channel by its number on every one of its rows, and invents no verdict for its label', async () => {
    const channels = { type: 'object', properties: {
      power_metering: { type: 'object', title: 'Power', properties: { max_power: { type: 'integer', title: 'Power limit' } } },
      relay: { type: 'object', title: 'Relay', properties: { relays: { type: 'array', items: { type: 'object', properties: {
        id: { type: 'integer', title: 'Number' }, name: { type: 'string', title: 'Name' }, auto_off: { type: 'integer', title: 'Auto off' }, max_power: { type: 'integer', title: 'Power limit' },
      } } } } },
    } }
    vi.mocked(getConfigSchema).mockResolvedValue(channels as any)
    const wrapper = await table(comparison([{ path: 'relay.relays.0.max_power', state: 'differs', set: 100, device: 200, item: 1 }]))

    const rows = wrapper.findAll('tr[data-path]')
    // A channel without a name has a Name row too: the server lists none, and a box can set it.
    expect(rows.map((row) => row.attributes('data-path'))).toEqual(['relay.relays.1.name', 'relay.relays.1.auto_off', 'relay.relays.1.max_power'])
    expect(rows[1].get('th').text()).toContain('Relay 1 › Auto off')
    // The limit that stands per channel is not "Not set" model-wide.
    expect(wrapper.find('[data-group="power_metering"]').exists()).toBe(false)
  })

  it('gives no verdict on what only the reading holds where nothing was compared', async () => {
    const wrapper = await table(comparison([], { reason: 'The reading cannot be compared.' }), { extra: { uptime: 4 } })

    await open(wrapper, 'also-reported')
    expect(cell(wrapper, 'uptime', 'state')).toBe('Not checked')
    expect(cell(wrapper, 'uptime', 'set')).toBe('—')
  })

  it('judges nothing the reading holds before the first comparison with a reading', async () => {
    const wrapper = await table(comparison([], { read_at: null }), { extra: { uptime: 4 } })

    await open(wrapper, 'also-reported')
    expect(cell(wrapper, 'uptime', 'state')).toBe('Not checked')
  })

  it('gives no box to a line that must not be written there', async () => {
    const text = { type: 'string', 'x-applicable': true }
    vi.mocked(getConfigSchema).mockResolvedValue({
      type: 'object',
      properties: {
        mqtt: {
          type: 'object',
          properties: {
            server: text,
            fixed: { type: 'string', 'x-applicable': false },
            token: text,
            rules: { type: 'array', items: text },
          },
        },
        actions: { type: 'array', items: { type: 'object', properties: { url: text } } },
        roller: { type: 'object', properties: { state: text } },
      },
    } as never)
    const at = (path: string, more: Record<string, unknown> = {}) => ({ path, state: 'same' as const, set: 'x', device: 'x', ...more })
    // Each is saved on this device, so only its own reason keeps a line without a box.
    const held = { mqtt: { server: 'x', fixed: 'x', token: 'x', rules: ['x'] }, actions: [{ url: 'x' }], roller: { state: 'x' } }
    const wrapper = await table(comparison([
      at('mqtt.server'), at('mqtt.fixed'), at('mqtt.rules'), at('mqtt.token', { secret: true }), at('actions.0.url'),
      at('roller.state', { why: 'not_on_device' }),
    ]), { edit: { overrides: {}, held, inherited: {}, sources: {}, errors: {}, disabled: false } })
    for (const key of ['mqtt', 'actions', 'roller']) await open(wrapper, key)

    const boxes = wrapper.findAll('tr[data-path]').filter((row) => row.find('input, textarea').exists())
    // A list of plain values and the actions have their list box.
    expect(boxes.map((row) => row.attributes('data-path'))).toEqual(['mqtt.server', 'mqtt.rules', 'actions'])
  })

  it('calls no action address a password where nothing was compared', async () => {
    const action = { path: 'actions.0.secret_urls', state: 'not_checked', secret: true, item: 0, name: 'out_on_url' } as ComparisonLine
    const wrapper = await table(comparison([action], { reason: 'The reading cannot be compared.' }), { applyOffered: true })

    expect(wrapper.text()).not.toContain('Passwords set here are written too')
    // The header's words start with a capital.
    expect(group(wrapper, 'actions').text()).not.toMatch(/password/i)
    await open(wrapper, 'actions')
    expect(cell(wrapper, 'actions.0.secret_urls', 'device')).not.toBe('The device never shows it')
  })

  it('keeps what a person chose for a group when the next reading changes what differs', async () => {
    const wrapper = await table(comparison([same]))
    const shown = () => wrapper.find('[data-path="mqtt.server"]').exists()
    await open(wrapper, 'mqtt')
    expect(shown()).toBe(true)

    await wrapper.setProps({ comparison: comparison([{ ...same, state: 'differs', device: 'other' }]) })
    await wrapper.setProps({ comparison: comparison([same]) })
    expect(shown()).toBe(true)

    await open(wrapper, 'mqtt')
    await wrapper.setProps({ comparison: comparison([{ ...same, state: 'differs', device: 'other' }]) })
    expect(shown()).toBe(false)
  })

  it('asks for a new read', async () => {
    const wrapper = await table(comparison([same]))

    await wrapper.get('[data-testid="settings-read"]').trigger('click')

    expect(wrapper.emitted('read')).toHaveLength(1)
  })
})

// ginsys/shelly-manager#1067: a box for each relay, input and light setting. A channel's row is known by
// the channel's id, never by its place in a list.
const channelFields = { id: { type: 'integer' }, name: { type: 'string', title: 'Name', 'x-applicable': true },
  auto_off: { type: 'integer', title: 'Auto off', 'x-applicable': true }, max_power: { type: 'integer', title: 'Max power', 'x-applicable': true } }
const channelList = (key: string) => ({ type: 'object', properties: { [key]: { type: 'array', items: { type: 'object', properties: channelFields } } } })
const channelSchema = (model = 'SHSW-25') => ({ type: 'object', 'x-device-type': model, properties: {
  system: { type: 'object', properties: { device: { type: 'object', properties: { mode: { type: 'string', 'x-applicable': true } } } } },
  power_metering: { type: 'object', title: 'Power', properties: { max_power: { type: 'integer', title: 'Power limit', 'x-applicable': true } } },
  relay: channelList('relays'), input: channelList('inputs'), light: channelList('lights'),
} })
const edit = (more: Record<string, unknown> = {}) => ({ overrides: {}, held: {}, inherited: {}, sources: {}, errors: {}, unfinished: [], disabled: false, ...more })
const rowPaths = (wrapper: Table, key: string) => wrapper.findAll(`[data-group="${key}"] tr[data-path]`).map((row) => row.attributes('data-path'))
const input = (wrapper: Table, path: string) => wrapper.find<HTMLInputElement>(`[data-path="${path}"] [data-cell="set"] input`)
const notSet = (path: string, item: number, more: Partial<ComparisonLine> = {}): ComparisonLine => ({ path, state: 'not_set', device: 'x', item, ...more })

describe('the lines of relay, input and light channels', () => {
  beforeEach(() => {
    vi.mocked(getConfigSchema).mockReset().mockResolvedValue(channelSchema() as any)
  })

  it('knows a row of each channel list by the id of its channel, lowest first, and writes there', async () => {
    const lines = [notSet('relay.relays.0.name', 3), notSet('relay.relays.1.name', 0), notSet('input.inputs.0.name', 1), notSet('light.lights.0.name', 2)]
    const wrapper = await table(comparison(lines), { edit: edit() })
    for (const key of ['relay', 'input', 'light']) await open(wrapper, key)

    expect(rowPaths(wrapper, 'relay').filter((path) => path?.endsWith('.name'))).toEqual(['relay.relays.0.name', 'relay.relays.3.name'])
    expect(rowPaths(wrapper, 'input')).toContain('input.inputs.1.name')
    expect(rowPaths(wrapper, 'light')).toContain('light.lights.2.name')
    await input(wrapper, 'relay.relays.3.name').setValue('Porch')
    expect(wrapper.emitted('set')).toEqual([[['relay', 'relays', '#3', 'name'], 'Porch']])
    expect(wrapper.text()).not.toContain('Show form')
  })

  it('keeps the places and gives no box in a list where two places have one id', async () => {
    const wrapper = await table(comparison([notSet('relay.relays.0.name', 0), notSet('relay.relays.1.name', 0)]), { edit: edit() })
    await open(wrapper, 'relay')

    expect(rowPaths(wrapper, 'relay').filter((path) => path?.endsWith('.name'))).toEqual(['relay.relays.0.name', 'relay.relays.1.name'])
    expect(wrapper.find('[data-group="relay"] input').exists()).toBe(false)
  })

  it('adds no row from a saved channel id to a list that is known by place', async () => {
    const held = { relay: { relays: [{ id: 5, name: 'Lamp' }] } }
    const wrapper = await table(comparison([notSet('relay.relays.0.name', 0), notSet('relay.relays.1.name', 0)]),
      { edit: edit({ held, overrides: held }) })
    await open(wrapper, 'relay')

    expect(rowPaths(wrapper, 'relay').filter((path) => path?.endsWith('.name'))).toEqual(['relay.relays.0.name', 'relay.relays.1.name'])
  })

  it.each([
    ['all 0', [{ id: 0, name: 'A' }, { id: 0, name: 'B' }]],
    ['left out', [{ name: 'A' }, { name: 'B' }]],
  ])('takes the place as the id where the ids are %s, as the server does', async (_name, relays) => {
    const held = { relay: { relays } }
    const wrapper = await table(comparison([], { reason: 'The reading cannot be compared.' }), { edit: edit({ held, overrides: held }) })
    await open(wrapper, 'relay')

    expect(input(wrapper, 'relay.relays.0.name').element.value).toBe('A')
    expect(input(wrapper, 'relay.relays.1.name').element.value).toBe('B')
  })

  it('reads no saved value by its place in a list that is known by place', async () => {
    const held = { relay: { relays: [{ id: 0, name: 'Lamp' }] } }
    const wrapper = await table(comparison([notSet('relay.relays.0.auto_off', 2), notSet('relay.relays.1.auto_off', 2)]),
      { edit: edit({ held, overrides: held }) })
    await open(wrapper, 'relay')

    expect(cell(wrapper, 'relay.relays.0.name', 'state')).toBe('Not set here')
    expect(cell(wrapper, 'relay.relays.1.name', 'state')).toBe('Not set here')
  })

  it('shows the limit for all channels where the reading reports their common limit model-wide', async () => {
    const held = { power_metering: { max_power: 1000 } }
    const wrapper = await table(comparison([
      { path: 'system.device.mode', state: 'not_set', device: 'relay' },
      { path: 'power_metering.max_power', state: 'not_set', device: 1000 },
      notSet('relay.relays.0.max_power', 0, { state: 'same', set: 1000, device: 1000 }),
    ]), { edit: edit({ held, overrides: held }) })
    expect(wrapper.get('[data-group="power_metering"]').text()).not.toContain('nothing set here')
    await open(wrapper, 'relay')
    await open(wrapper, 'power_metering')

    expect(input(wrapper, 'relay.relays.0.max_power').attributes('placeholder')).toBe('1000')
    expect(cell(wrapper, 'relay.relays.0.max_power', 'set')).toContain('all channels')
    expect(cell(wrapper, 'power_metering.max_power', 'state')).toBe('Not checked')
  })

  it('does not call a value "Not set here" that is saved and has no line', async () => {
    const held = { relay: { relays: [{ id: 1, name: 'Lamp' }] } }
    const wrapper = await table(comparison([notSet('relay.relays.0.auto_off', 1)]), { edit: edit({ held, overrides: held }) })
    await open(wrapper, 'relay')

    expect(cell(wrapper, 'relay.relays.1.name', 'state')).toBe('Not checked')
    expect(cell(wrapper, 'relay.relays.1.max_power', 'state')).toBe('Not set here')
  })

  it('keeps the row of an unsaved value, and of an unfinished one, when the comparison lists no channel', async () => {
    const overrides = { relay: { relays: [{ id: 1, name: 'Lamp' }] } }
    const wrapper = await table(comparison([], { reason: 'The reading cannot be compared.' }),
      { edit: edit({ overrides, unfinished: ['relay.relays.2.auto_off'] }) })
    await open(wrapper, 'relay')

    expect(input(wrapper, 'relay.relays.1.name').element.value).toBe('Lamp')
    expect(input(wrapper, 'relay.relays.2.auto_off').exists()).toBe(true)
  })

  it('gives no box for a channel the device does not have, and shows what is saved for it', async () => {
    const overrides = { relay: { relays: [{ id: 3, name: 'Gone' }] } }
    const lines = [notSet('relay.relays.0', 3, { state: 'differs', why: 'not_on_device' }), notSet('relay.relays.1.name', 0)]
    const wrapper = await table(comparison(lines), { edit: edit({ held: overrides, overrides }) })

    expect(rowPaths(wrapper, 'relay').filter((path) => path?.startsWith('relay.relays.3'))).toEqual(['relay.relays.3.name', 'relay.relays.3'])
    expect(wrapper.find('[data-path^="relay.relays.3"] input').exists()).toBe(false)
    expect(cell(wrapper, 'relay.relays.3.name', 'set')).toContain('Gone')
  })

  const limitLines = (mode = 'relay'): ComparisonLine[] => [
    { path: 'system.device.mode', state: 'not_set', device: mode },
    { path: 'relay.relays.0.max_power', state: 'same', set: 1000, device: 1000, item: 0, source: 'House' },
  ]
  const limit = { power_metering: { max_power: 1000 } }

  it('shows the limit for all channels once: in the empty box of each channel, with those words', async () => {
    const wrapper = await table(comparison(limitLines()), { edit: edit({ inherited: limit }) })
    await open(wrapper, 'relay')

    expect(input(wrapper, 'relay.relays.0.max_power').element.value).toBe('')
    expect(input(wrapper, 'relay.relays.0.max_power').attributes('placeholder')).toBe('1000')
    expect(cell(wrapper, 'relay.relays.0.max_power', 'set')).toContain('all channels')
    expect(wrapper.find('[data-group="power_metering"]').exists()).toBe(false)
  })

  it.each([['roller mode', 'SHSW-25', 'roller'], ['another model', 'SHSW-PM', 'relay']])(
    'names no limit for all channels in %s', async (_what, model, mode) => {
      vi.mocked(getConfigSchema).mockResolvedValue(channelSchema(model) as any)
      const lines = [...limitLines(mode), notSet('relay.relays.1.name', 1)]
      const wrapper = await table(comparison(lines), { edit: edit({ inherited: limit }) })
      await open(wrapper, 'relay')

      expect(input(wrapper, 'relay.relays.1.max_power').attributes('placeholder')).toBe('Not set')
      expect(wrapper.text()).not.toContain('all channels')
    })
})
