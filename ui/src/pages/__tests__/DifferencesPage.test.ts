import { describe, it, expect, beforeEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { afterEach } from 'vitest'
import DifferencesPage from '../DifferencesPage.vue'
import DeviceSettingsTable from '@/components/config/DeviceSettingsTable.vue'
import { getDeviceDifferences, type DeviceDifferences, type DifferingDevice } from '@/api/devices'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import type { ComparisonLine } from '@/api/configNew'
import { getDriftCheck, type DriftCheck } from '@/api/drift'

vi.mock('@/api/devices', () => ({ getDeviceDifferences: vi.fn() }))
vi.mock('@/api/drift', () => ({ getDriftCheck: vi.fn() }))
vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getConfigSchema: vi.fn(),
}))

// ginsys/shelly-manager#1112: one page with every setting that differs. Every device here is made up,
// and nothing leaves the test.
enableAutoUnmount(afterEach)

const field = (type: string, title: string) => ({ type, title, 'x-applicable': true })
const schema = {
  type: 'object',
  properties: {
    mqtt: { type: 'object', title: 'MQTT', properties: { server: field('string', 'Server') } },
    relay: {
      type: 'object',
      title: 'Relay',
      properties: {
        relays: {
          type: 'array',
          items: {
            type: 'object',
            properties: { id: field('integer', 'Id'), name: field('string', 'Name'), auto_off: field('integer', 'Auto off') },
          },
        },
      },
    },
  },
} as unknown as ConfigSchema

const line = (path: string, set: unknown, device: unknown, more: Partial<ComparisonLine> = {}): ComparisonLine =>
  ({ path, state: 'differs', set, device, ...more })

const hoursAgo = (hours: number) => new Date(Date.now() - hours * 3600_000).toISOString()

function device(id: number, over: Partial<DifferingDevice> = {}): DifferingDevice {
  const lines = over.lines ?? [line('mqtt.server', 'broker-new:1883', 'broker-old:1883')]
  return { id, name: `Lamp ${id}`, kind: 'drifted', read_at: hoursAgo(3), differs: lines.length, lines, schema: 'SHSW-25/1', ...over }
}

const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  }
})

function answer(devices: DifferingDevice[], notCompared = 0): DeviceDifferences {
  return { devices, schemas: { 'SHSW-25/1': schema }, not_compared: notCompared }
}

async function mountPage() {
  const page = mount(DifferencesPage, { global: { stubs: { RouterLink: RouterLinkStub } } })
  await flushPromises()
  return page
}

async function show(devices: DifferingDevice[], notCompared = 0) {
  vi.mocked(getDeviceDifferences).mockResolvedValue(answer(devices, notCompared))
  return mountPage()
}

type Page = Awaited<ReturnType<typeof mountPage>>
const text = (page: Page, testid: string) => page.find(`[data-testid="${testid}"]`).text()
const cells = (page: Page, testid: string) =>
  page.findAll(`[data-testid="${testid}"] tbody tr`).map((row) => row.findAll('th, td').map((cell) => cell.text()))

const NOTHING = 'No device is drifted or waits for a send.'

const check: DriftCheck = {
  enabled: true, cron_spec: '0 3 * * *', allowed: true, last_run: null, next_run: null, time_zone: 'UTC, UTC+00:00',
}

beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(getDriftCheck).mockResolvedValue(check)
})

describe('the page of the settings that differ', () => {
  it('lists the drifted devices and then those not sent, with each setting that differs', async () => {
    const page = await show([
      device(2, { kind: 'not_sent', lines: [line('relay.relays.0.auto_off', 60, 0, { item: 0 })] }),
      device(1),
    ])

    expect(page.find('h1').text()).toBe('Settings that differ')
    expect(page.findAll('h2').map((head) => head.text())).toEqual(['Drifted', 'Not sent yet'])
    expect(text(page, 'differences-drifted')).toContain('The device has something else than what was sent to it.')
    expect(text(page, 'differences-not_sent')).toContain(
      'Saved here, not confirmed on the device. Where the last reading can be compared, its differences are shown.')
    expect(page.findAll('[data-testid="differences-drifted"] thead th').map((head) => head.text()))
      .toEqual(['Setting', 'Set here', 'On the device'])
    expect(cells(page, 'differences-device-1')).toEqual([['MQTT › Server', 'broker-new:1883', 'broker-old:1883']])
    expect(cells(page, 'differences-device-2')).toEqual([['Relay › Relay 0 › Auto off', '60', '0']])
    expect(page.find('[data-testid="differences-device-1"] [data-to]').attributes('data-to')).toBe('/devices/1/settings')
    expect(text(page, 'differences-device-1')).toContain('Lamp 1')
    expect(text(page, 'differences-device-1')).toContain('Read 3 hours ago')
    expect(text(page, 'differences-device-1')).not.toContain('before the last send')
    expect(text(page, 'differences-intro')).toBe(
      'From the last reading of each device. No device is contacted until you send. To read them all again, ' +
      'press Check all devices on the Devices page.')
    expect(text(page, 'differences-legend')).toBe(
      'Passwords, actions, switched-off values and the settings that a send leaves out are not compared.')
    expect(page.text()).not.toContain(NOTHING)
    expect(getConfigSchema).not.toHaveBeenCalled()
  })

  // ginsys/shelly-manager#1207: Drift in the top bar opens this page, and the other drift pages are behind it.
  it.each([
    ['devices that differ', [device(1)]],
    ['nothing that differs', []],
  ])('has the buttons Past checks and Trends with %s', async (_, devices) => {
    const page = await show(devices)

    expect(page.findAll('[data-testid="drift-pages"] [data-to]').map((l) => [l.text(), l.attributes('data-to')])).toEqual([
      ['Past checks', '/drift/reports'],
      ['Trends', '/drift/trends'],
    ])
  })

  // ginsys/shelly-manager#1206: one line says when the devices are checked automatically, and when last.
  const lastRun = '2026-12-29T02:30:00Z'
  const last = ` Last check: ${new Date(lastRun).toLocaleString()}.`
  it.each([
    ['on', {}, 'This server checks all devices every day at 03:00 (server time).' + last],
    ['off', { enabled: false }, 'No device is checked automatically.' + last],
    ['refused by the configuration', { allowed: false }, 'This server does not check devices automatically.' + last],
    ['never run', { last_run: null }, 'This server checks all devices every day at 03:00 (server time).'],
    ['hourly', { cron_spec: '0 * * * *', last_run: null }, 'This server checks all devices every hour.'],
    ['six-hourly', { cron_spec: '0 */6 * * *', last_run: null }, 'This server checks all devices every 6 hours.'],
    ['weekly', { cron_spec: '5 4 * * 0', last_run: null },
      'This server checks all devices every week on Sunday at 04:05 (server time).'],
    ['another time', { cron_spec: '15 2 1 * *', last_run: null },
      'This server checks all devices at the stored time 15 2 1 * * (server time).'],
  ])('says when the devices are checked: %s', async (_, over, words) => {
    vi.mocked(getDriftCheck).mockResolvedValue({ ...check, last_run: lastRun, ...over })
    const page = await show([])

    expect(text(page, 'differences-check')).toBe(`${words} Change`)
    expect(page.find('[data-testid="differences-check"] [data-to]').attributes('data-to')).toBe('/admin')
  })

  it('says that it could not read when the devices are checked', async () => {
    vi.mocked(getDriftCheck).mockRejectedValue(new Error('down'))
    const page = await show([])

    expect(text(page, 'differences-check')).toBe('When devices are checked automatically could not be read.')
  })

  it('leaves out the heading that has no device', async () => {
    const page = await show([device(1, { kind: 'not_sent' })])

    expect(page.findAll('h2').map((head) => head.text())).toEqual(['Not sent yet'])
  })

  it('says of a reading from before the last send that it is one', async () => {
    const page = await show([device(1, { kind: 'not_sent', before_send: true })])

    expect(text(page, 'differences-device-1')).toContain('Read 3 hours ago, before the last send.')
  })

  it('says why a device that waits for a send shows no setting', async () => {
    const why = 'The reading cannot be compared. The server log says why.'
    const page = await show([
      device(1, { kind: 'not_sent', read_at: null, lines: [] }),
      device(2, { kind: 'not_sent', reason: why, lines: [] }),
      device(3, { kind: 'not_sent', lines: [] }),
      device(4, { kind: 'not_sent', read_at: null, reason: 'The settings stored here hold something else.', lines: [] }),
    ])

    expect(text(page, 'differences-device-1')).toContain('No reading of this device is stored, so nothing is compared.')
    expect(text(page, 'differences-device-2')).toContain(why)
    expect(text(page, 'differences-device-2')).not.toContain('No difference found')
    expect(text(page, 'differences-device-3')).toContain('No difference found in this reading.')
    expect(text(page, 'differences-device-4')).toContain('The settings stored here hold something else.')
    expect(text(page, 'differences-device-4')).not.toContain('No reading of this device')
    expect(page.find('table').exists()).toBe(false)
  })

  it('says in one sentence that no device differs', async () => {
    const page = await show([])

    expect(text(page, 'differences-none')).toBe(NOTHING)
    expect(page.find('h2').exists()).toBe(false)
  })

  it('counts the sent devices it could not compare, and claims nothing of them', async () => {
    const page = await show([], 2)

    expect(page.find('[data-testid="differences-none"]').exists()).toBe(false)
    expect(page.text()).not.toContain('No difference')
    expect(text(page, 'differences-not-compared')).toBe('2 sent devices could not be compared. The Devices page lists them.')
  })

  it('counts one such device beside the devices it lists', async () => {
    const page = await show([device(1)], 1)

    expect(text(page, 'differences-not-compared')).toBe('1 sent device could not be compared. The Devices page lists it.')
    expect(page.find('[data-testid="differences-none"]').exists()).toBe(false)
  })

  it('says that the load failed, and loads again on Retry', async () => {
    vi.mocked(getDeviceDifferences).mockRejectedValueOnce(new Error('server down'))
      .mockResolvedValue(answer([device(1)]))
    const page = await mountPage()

    expect(page.text()).toContain('Could not load the differences')
    expect(page.text()).toContain('server down')
    expect(page.find('[data-testid="differences-none"]').exists()).toBe(false)

    await page.find('[data-testid="retry-btn"]').trigger('click')
    await flushPromises()

    expect(page.text()).not.toContain('Could not load the differences')
    expect(page.find('[data-testid="differences-device-1"]').exists()).toBe(true)
  })

  it('gives a secret no value', async () => {
    const page = await show([device(1, { lines: [line('mqtt.pass', undefined, undefined, { secret: true })] })])

    expect(cells(page, 'differences-device-1')).toEqual([['MQTT › Pass', 'Set', 'The device never shows it']])
  })

  // The same setting reads the same here and on the Settings tab: a relay with a name and one without.
  it('names the settings and writes the values as the Settings tab does', async () => {
    const lines = [
      line('relay.relays.0.name', 'porch', 'hall', { item: 0, name: 'lamp' }),
      line('relay.relays.1.auto_off', 60, undefined, { item: 1 }),
      line('relay.relays.2', undefined, undefined, { item: 2, why: 'not_on_device' }),
    ]
    const page = await show([device(1, { lines })])
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
    const tab = mount(DeviceSettingsTable, {
      props: { deviceId: 1, comparison: { read_at: hoursAgo(3), differs: 3, lines } },
    })
    await flushPromises()
    const onTab = tab.findAll('tr.differs[data-path]').map((row) => [
      // The tab names a row below the heading of its group, with the button for the technical name.
      `Relay › ${row.find('th').text().replace(/\s*i$/, '')}`,
      row.find('[data-cell="set"]').text(),
      row.find('[data-cell="device"]').text(),
    ])

    expect(onTab).toHaveLength(3)
    expect(cells(page, 'differences-device-1')).toEqual(onTab)
    expect(onTab.map(([name]) => name)).toContain('Relay › Relay 0: lamp › Name')
    expect(onTab.map(([name]) => name)).toContain('Relay › Relay 1 › Auto off')
  })
})
