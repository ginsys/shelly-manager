import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, RouterLinkStub } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DevicePage from '../DevicePage.vue'

vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: vi.fn(() => false),
  updateDeviceAuth: vi.fn(),
}))
vi.mock('@/api/deviceConfig', () => ({
  detectConfigDrift: vi.fn(),
  readDeviceSettings: vi.fn(),
  getStoredDeviceConfig: vi.fn(),
  getTypedReading: vi.fn(),
}))
vi.mock('@/api/typedConfig', () => ({ getDeviceCapabilities: vi.fn(), getConfigSchema: vi.fn() }))
vi.mock('@/api/configNew', () => ({ getDesiredConfigNew: vi.fn() }))

import { getDesiredConfigNew } from '../../api/configNew'
import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice, updateDeviceAuth } from '../../api/devices'
import { detectConfigDrift, getStoredDeviceConfig, getTypedReading } from '../../api/deviceConfig'
import { getDeviceCapabilities, getConfigSchema } from '../../api/typedConfig'

const device = {
  id: 7,
  ip: '192.0.2.41',
  mac: 'AA:BB:CC:00:11:22',
  type: 'Shelly Plug S',
  name: 'Porch plug',
  firmware: '1.14.0',
  status: 'online',
  last_seen: '2026-11-20T10:00:00Z',
  created_at: '2026-11-19T10:00:00Z',
  updated_at: 'before',
  settings: '{"gen":1,"auth_user":"admin","auth_pass":"********"}',
}

async function open() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DevicePage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: RouterLinkStub } } })
  await flushPromises()
  const card = (name: string) => wrapper.get(`[data-testid="${name}"]`)
  return { wrapper, card }
}

enableAutoUnmount(afterEach)

// ginsys/shelly-manager#1066: the Overview says what the device is, what it does now, how its settings stand
// and how the manager reaches it.
describe('the Overview of a device', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    // The global setup swaps links for a stand-in object; the links are real here.
    vi.mocked(document.createElement).mockImplementation(((tag: string) =>
      Document.prototype.createElement.call(document, tag)) as never)
    vi.mocked(getDevice).mockResolvedValue({ ...device })
    vi.mocked(getDeviceStatus).mockResolvedValue({
      online: true, uptime: 273600, temperature: 31, wifi: { ssid: 'homenet', rssi: -55 }, switches: [{ id: 0, output: true }],
    } as never)
    vi.mocked(getDeviceEnergy).mockResolvedValue({ power: 12.4, total: 3.21 })
    vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: false })
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
    vi.mocked(getTypedReading).mockResolvedValue({ configuration: {} } as never)
    vi.mocked(getDeviceCapabilities).mockResolvedValue({ capabilities: ['relay', 'power_metering'] } as never)
    vi.mocked(getConfigSchema).mockResolvedValue({ properties: {} } as never)
    vi.mocked(getDesiredConfigNew).mockResolvedValue({ config: {}, sources: {} } as never)
  })

  const lines = (card: { findAll: (s: string) => { text: () => string }[] }) =>
    card.findAll('[data-testid="difference"]').map((line) => line.text().replace(/\s+/g, ' '))
  const differ = (...differences: { path: string; expected: unknown; actual: unknown }[]) =>
    vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: true, driftFields: differences.map((d) => d.path), differences })

  it('shows no value of a secret or of a whole section', async () => {
    differ(
      { path: 'mqtt', expected: { server: 'broker', pass: 'made-up-one' }, actual: null },
      { path: 'wifi.ap.key', expected: 'made-up-two', actual: 'made-up-three' },
      { path: 'actions.0.secret_urls', expected: '[redacted]', actual: '[redacted]' },
    )
    const { card } = await open()

    expect(lines(card('settings-card'))).toEqual([
      'Mqtt: differs, not shown here.',
      'Wifi › Ap › Key: changed, not shown.',
      'Actions › Item 0 › Secret urls: changed, not shown.',
    ])
    expect(card('settings-card').text()).not.toContain('made-up')
  })

  it('shows a list of plain values', async () => {
    differ({ path: 'system.lat_lon', expected: [1, 2], actual: [3, 4] })
    const { card } = await open()

    expect(lines(card('settings-card'))).toEqual(['System › Lat lon: wanted now 1, 2, the device has 3, 4.'])
  })

  it('shows no earlier difference while it checks again', async () => {
    differ({ path: 'led.power_indication', expected: false, actual: true })
    const { card } = await open()
    expect(lines(card('settings-card'))).toHaveLength(1)
    vi.mocked(detectConfigDrift).mockReturnValue(new Promise(() => {}))

    await card('now-card').get('button').trigger('click')
    await flushPromises()

    expect(card('settings-card').text()).toContain('Checking for differences...')
    expect(lines(card('settings-card'))).toEqual([])
  })

  it('does not show the login from before a save where the record cannot be read again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const { card } = await open()
    vi.mocked(getDevice).mockRejectedValue(new Error('no'))

    const login = card('reaches-card').get('[data-testid="device-login-card"]')
    await login.get('[data-testid="device-login-username"]').setValue('')
    await login.get('[data-testid="device-login-save"]').trigger('click')
    await flushPromises()

    expect(updateDeviceAuth).toHaveBeenCalledOnce()
    expect(card('reaches-card').text()).toContain('Not known')
    expect(card('reaches-card').text()).not.toContain('password stored')
  })

  it('shows the login again once the record is read after a save', async () => {
    const { card } = await open()
    vi.mocked(getDevice).mockResolvedValue({ ...device, settings: '{}' })

    const login = card('reaches-card').get('[data-testid="device-login-card"]')
    await login.get('[data-testid="device-login-username"]').setValue('')
    await login.get('[data-testid="device-login-save"]').trigger('click')
    await flushPromises()

    expect(card('reaches-card').text()).toContain('No login stored')
  })

  it('reads the record once more after the first live reads, which can change the stored login', async () => {
    let answer!: (value: unknown) => void
    vi.mocked(getDeviceStatus).mockReturnValue(new Promise((resolve) => (answer = resolve)) as never)
    vi.mocked(getDevice).mockResolvedValueOnce({ ...device, settings: '{}' })
    const { card } = await open()
    expect(card('reaches-card').text()).toContain('No login stored')

    answer({ online: true })
    await flushPromises()

    expect(card('reaches-card').text()).toContain('admin · password stored')
  })

  const metered = () => vi.mocked(getDeviceEnergy).mockResolvedValue({ power: 12.4 })
  const unmetered = () => vi.mocked(getDeviceEnergy).mockRejectedValue(
    { response: { status: 404, data: { error: { code: 'NOT_FOUND' } } } })
  it.each([
    ['reads the power again after the switch was turned', metered, 'Turn Off', 2],
    ['asks a device without a meter for no power', unmetered, 'Turn Off', 1],
    ['leaves the power to the next refresh after a restart', metered, 'Restart', 1],
  ])('%s', async (_what, arrange, button, reads) => {
    arrange()
    vi.mocked(controlDevice).mockResolvedValue(undefined as never)
    const { wrapper } = await open()

    vi.useFakeTimers()
    await wrapper.get(`button[title="${button}"]`).trigger('click')
    await vi.advanceTimersByTimeAsync(1000)
    vi.useRealTimers()

    expect(getDeviceEnergy).toHaveBeenCalledTimes(reads)
  })

  it('compares again after the settings are read from the device', async () => {
    differ({ path: 'led.power_indication', expected: false, actual: true })
    const { card } = await open()
    vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: false })

    await card('settings-card').get('[data-testid="read-settings"]').trigger('click')
    await flushPromises()

    expect(lines(card('settings-card'))).toEqual([])
    expect(card('settings-card').text()).toContain('No difference found')
  })

  it.each([
    ['the failure', 'drift-failed', () => vi.mocked(detectConfigDrift).mockRejectedValue(new Error('no'))],
    ['the empty desired configuration', 'drift-no-desired',
      () => vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: false, noDesiredConfig: true })],
  ])('drops %s of the last check while it checks again', async (_what, id, arrange) => {
    arrange()
    const { card } = await open()
    expect(card('settings-card').find(`[data-testid="${id}"]`).exists()).toBe(true)
    vi.mocked(detectConfigDrift).mockReturnValue(new Promise(() => {}))

    await card('now-card').get('button').trigger('click')
    await flushPromises()

    expect(card('settings-card').find(`[data-testid="${id}"]`).exists()).toBe(false)
  })

  const tile = (card: (name: string) => ReturnType<Awaited<ReturnType<typeof open>>['card']>, label: string) =>
    card('now-card').findAll('[data-testid="tile"]').map((t) => t.text().replace(/\s+/g, ' '))
      .filter((text) => text.startsWith(label))

  // A second-generation device has no temperature of its own; the status then says 0.
  it.each([
    ['the device\'s own', 31, [{ id: 0, output: true, temperature: 40 }], ['Temperature 31°C']],
    ['the first switch\'s', 0,
      [{ id: 2, output: true, temperature: 42.5 }, { id: 0, output: true, temperature: 0 }, { id: 1, output: true, temperature: 37 }],
      ['Temperature 37°C']],
    ['none', 0, [{ id: 0, output: true }], []],
  ])('gives as temperature %s', async (_which, temperature, switches, expected) => {
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true, temperature, switches } as never)
    const { card } = await open()

    expect(tile(card, 'Temperature')).toEqual(expected)
  })

  it.each([
    ['says that it is not connected', { connected: false }, ['Wi-Fi Not connected']],
    ['gives the network without a signal it does not report', { connected: true, ssid: 'homenet' }, ['Wi-Fi homenet']],
    ['has no tile for a connection with no network name', { connected: true }, []],
  ])('%s', async (_what, wifi, expected) => {
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true, wifi } as never)
    const { card } = await open()

    expect(tile(card, 'Wi-Fi')).toEqual(expected)
  })

  // A second-generation device may have relay 1 alone: the path holds its position among the wanted ones.
  it('names a relay by its id in the desired configuration', async () => {
    differ({ path: 'relay.relays.0.default_state', expected: 'on', actual: 'off' })
    vi.mocked(getDesiredConfigNew).mockResolvedValue({ config: { relay: { relays: [{ id: 1, name: 'Lamp' }] } } } as never)
    const { card } = await open()

    expect(lines(card('settings-card'))[0]).toContain('Item 1: Lamp')
  })

  it('names no setting where the desired configuration could not be read', async () => {
    differ({ path: 'relay.relays.0.default_state', expected: 'on', actual: 'off' })
    vi.mocked(getDesiredConfigNew).mockRejectedValue(new Error('no'))
    const { card } = await open()

    expect(card('settings-card').text()).toContain('1 setting differs')
    expect(lines(card('settings-card'))).toEqual([])
  })

  it('gives no time for a status the device did not give', async () => {
    const { card } = await open()
    expect(card('now-card').text()).toContain('asked from the device')
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('no answer'))

    await card('now-card').get('button').trigger('click')
    await flushPromises()

    expect(card('now-card').text()).not.toContain('asked from the device')
  })

  it.each([
    ['the record could not be read', () => vi.mocked(getDevice).mockRejectedValue(new Error('no'))],
    ['the stored settings are masked whole', () => vi.mocked(getDevice).mockResolvedValue({ ...device, settings: '********' })],
  ])('does not say there is no login where %s', async (_why, arrange) => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    arrange()
    const { card } = await open()

    expect(card('reaches-card').text()).toContain('Not known')
    expect(card('reaches-card').text()).not.toContain('No login stored')
  })

  it('names the device by its facts', async () => {
    const { card } = await open()

    const text = card('this-device').text()
    expect(text).toContain('Shelly Plug S')
    expect(text).toContain('first generation')
    expect(text).toContain('192.0.2.41')
    expect(text).toContain('AA:BB:CC:00:11:22')
  })

  it('shows what the device does now', async () => {
    const { card } = await open()

    const tiles = card('now-card').findAll('[data-testid="tile"]').map((tile) => tile.text().replace(/\s+/g, ' '))
    expect(tiles).toEqual([
      'Switch On',
      'Power 12.4 W',
      'Used in total 3.21 kWh',
      'Temperature 31°C',
      'Wi-Fi homenet (-55 dBm)',
      'Running since 3 days 4 h',
    ])
  })

  it('names each switch where the device has more than one', async () => {
    vi.mocked(getDeviceStatus).mockResolvedValue({
      online: true, switches: [{ id: 1, output: true }, { id: 0, output: false }],
    } as never)
    const { card } = await open()

    const tiles = card('now-card').findAll('[data-testid="tile"]').map((tile) => tile.text().replace(/\s+/g, ' '))
    expect(tiles.slice(0, 2)).toEqual(['Switch 1 Off', 'Switch 2 On'])
  })

  const stored = (sync_status: string) => ({ sync_status, last_synced: '2026-11-20T09:00:00Z', config: {} })

  it('shows the name the device itself holds where it differs from the name here', async () => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(stored('synced') as never)
    vi.mocked(getTypedReading).mockResolvedValue({ configuration: { system: { device: { name: 'porch-old' } } } } as never)
    const { card } = await open()

    expect(card('this-device').text()).toContain('The name stored on the device is porch-old.')
    expect(card('settings-card').text()).toContain(
      `Last read from the device ${new Date('2026-11-20T09:00:00Z').toLocaleString()}.`
    )
  })

  it.each([
    ['is the same', 'synced', 'Porch plug'],
    // A stored edit is no reading of the device.
    ['is from stored settings that are no reading', 'pending', 'porch-old'],
  ])('says nothing of a name on the device that %s', async (_why, sync, name) => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(stored(sync) as never)
    vi.mocked(getTypedReading).mockResolvedValue({ configuration: { system: { device: { name } } } } as never)
    const { card } = await open()

    expect(card('this-device').text()).not.toContain('stored on the device')
  })

  it('says each difference in one sentence, with the values, and links to Settings', async () => {
    vi.mocked(detectConfigDrift).mockResolvedValue({
      hasDrift: true,
      driftFields: ['led.power_indication', 'wifi.password'],
      differences: [
        { path: 'led.power_indication', expected: false, actual: true },
        { path: 'wifi.password', expected: '********', actual: '********' },
      ],
    })
    const { card } = await open()

    const settings = card('settings-card')
    expect(settings.text()).toContain('2 settings differ')
    expect(lines(settings)).toEqual([
      'Led › Power indication: wanted now No, the device has Yes.',
      'Wifi › Password: changed, not shown.',
    ])
    expect(settings.text()).not.toContain('**')
    // The card's own link: the Settings tab of the page leads there too.
    expect(settings.findAllComponents(RouterLinkStub).map((link) => link.props('to'))).toEqual(['/devices/7/settings'])
  })

  it('counts the differences it does not spell out', async () => {
    const differences = ['a', 'b', 'c', 'd', 'e'].map((path) => ({ path, expected: 1, actual: 2 }))
    vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: true, driftFields: differences.map((d) => d.path), differences })
    const { card } = await open()

    expect(card('settings-card').findAll('[data-testid="difference"]')).toHaveLength(3)
    expect(card('settings-card').text()).toContain('2 more. The Settings tab lists every setting.')
  })

  it('shows how the device is reached, with the login card behind change', async () => {
    const { card } = await open()

    const reaches = card('reaches-card')
    expect(reaches.text()).toContain('192.0.2.41')
    expect(reaches.text()).toContain('admin · password stored')
    const login = reaches.get('[data-testid="device-login-card"]')
    expect(login.attributes('style')).toContain('display: none')

    const change = reaches.findAll('button').find((b) => b.text() === 'change')!
    expect(change.attributes('aria-expanded')).toBe('false')
    await change.trigger('click')

    expect(change.attributes('aria-expanded')).toBe('true')
    expect(login.attributes('style') ?? '').not.toContain('display: none')
  })

  it('says where no login is stored', async () => {
    vi.mocked(getDevice).mockResolvedValue({ ...device, settings: '{}' })
    const { card } = await open()

    expect(card('reaches-card').text()).toContain('No login stored')
  })

  it('keeps the read-only facts under About, with what the device can do in one line', async () => {
    const { card } = await open()

    const about = card('about-card').text()
    expect(about).toContain('1.14.0')
    expect(about).toContain(new Date('2026-11-19T10:00:00Z').toLocaleString())
    expect(card('capabilities-card').text()).toBe('Relay Control, Power Metering')
    expect(about).not.toContain('Updated')
    // The record dates a device that nothing has seen by the add, so this is no promise of an answer.
    expect(about).toContain('Last seen')
  })
})
