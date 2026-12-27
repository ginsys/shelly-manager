import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import { routes } from '@/router/routes'
import { forgetReads } from './deviceTabs'
import { readSettingsOf, wroteLate } from '@/components/devices/settingsReads'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import DeviceSettingsTab from '@/pages/DeviceSettingsTab.vue'

vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: () => false,
  updateDeviceAuth: vi.fn(),
}))
vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getDeviceCapabilities: vi.fn(),
  getConfigSchema: vi.fn(),
}))
vi.mock('@/api/configNew', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/configNew')>()),
  getDeviceTemplatesNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
}))
vi.mock('@/api/deviceConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/deviceConfig')>()),
  getStoredDeviceConfig: vi.fn(),
  getTypedReading: vi.fn(),
  readDeviceSettings: vi.fn(),
}))

import { getDevice, getDeviceStatus, getDeviceEnergy } from '@/api/devices'
import { getDeviceCapabilities, getConfigSchema } from '@/api/typedConfig'
import { getDeviceTemplatesNew, getDeviceOverridesNew, getDesiredConfigNew, getConfigStatusNew } from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'

// ginsys/shelly-manager#1067: the device page says one number, from the reading the table shows.
enableAutoUnmount(afterEach)

const READ_AT = '2026-12-25T09:12:00Z'
const when = new Date(READ_AT).toLocaleString()

const line = (path: string, state = 'differs', set: unknown = false, device: unknown = true) =>
  ({ path, state, set, device })
const comparison = (differs: number, lines: unknown[] = [], read_at: string | undefined = READ_AT) =>
  ({ read_at, differs, lines })
const oneDiffers = comparison(1, [line('led.power_indication')])
const twoDiffer = comparison(2, [line('led.power_indication'), line('led.network_indication')])

let kept: unknown
let status: string

const Layout = defineComponent({
  setup() {
    const route = useRoute()
    return () => h(RouterView, { key: route.meta.devicePage ? `/devices/${route.params.id}` : route.path })
  },
})

async function open(address = '/devices/7') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { render: () => null } },
      ...routes.filter((r) => r.path.startsWith('/devices/')),
    ],
  })
  router.push(address)
  await router.isReady()
  const wrapper = mount(Layout, { global: { plugins: [router] } })
  await flushPromises()
  const go = async (to: string) => {
    await router.push(to)
    await flushPromises()
  }
  const head = () => wrapper.get('[data-testid="head-difference"]').text()
  const card = () => wrapper.get('[data-testid="settings-card"]')
  const chip = () => card().get('.chip').text()
  const badge = () => wrapper.find('nav .count')
  const table = () => wrapper.get('[data-testid="settings-summary"]').text().replace(/\s+/g, ' ')
  const lines = () => card().findAll('[data-testid="difference"]').map((l) => l.text().replace(/\s+/g, ' '))
  const press = async (label: string) => {
    await wrapper.findAll('button').find((b) => b.text() === label)!.trigger('click')
    await flushPromises()
  }
  return { wrapper, go, head, card, chip, badge, table, lines, press }
}

const held = () => {
  let done!: () => void
  let fail!: (reason: unknown) => void
  const promise = new Promise<undefined>((ok, no) => {
    done = () => ok(undefined)
    fail = no
  })
  return { promise, done, fail }
}
const failed = (code: number, details: string) =>
  ({ response: { status: code, data: { success: false, error: { code: 'X', message: 'x', details } } } })

describe('the number of a device page', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    forgetReads()
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    // The global setup swaps links for a stand-in object; the tabs are real links here.
    vi.mocked(document.createElement).mockImplementation(((tag: string) =>
      Document.prototype.createElement.call(document, tag)) as never)
    kept = oneDiffers
    status = 'online'
    vi.mocked(getDevice).mockImplementation(async (id) => ({
      id: Number(id), ip: '192.0.2.41', mac: 'AA', type: 'SHPLG-S', name: `Plug ${id}`, firmware: '',
      status, last_seen: new Date().toISOString(), settings: '{}',
    }) as never)
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true } as never)
    vi.mocked(getDeviceEnergy).mockResolvedValue({ power: 12.4 } as never)
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
    vi.mocked(getConfigSchema).mockResolvedValue({ type: 'object', properties: {} } as never)
    vi.mocked(getDeviceTemplatesNew).mockResolvedValue({ templates: [], template_ids: [] } as never)
    vi.mocked(getDeviceOverridesNew).mockResolvedValue({ overrides: {} } as never)
    vi.mocked(getDesiredConfigNew).mockImplementation(async () => ({ config: {}, sources: {}, comparison: kept }) as never)
    vi.mocked(getConfigStatusNew).mockResolvedValue({ template_count: 0, has_overrides: true } as never)
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
    vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
    vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  })

  it('reads the device once on opening, and gives no number until that read ended', async () => {
    const read = held()
    vi.mocked(readDeviceSettings).mockReturnValue(read.promise)
    const page = await open()

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(page.head()).toBe('Checking for differences...')
    expect(page.chip()).toBe('Checking for differences...')
    expect(page.badge().exists()).toBe(false)
    expect(page.lines()).toEqual([])

    kept = twoDiffer
    read.done()
    await flushPromises()

    expect(page.head()).toBe('2 settings differ')
    expect(page.chip()).toBe('2 settings differ')
    expect(page.badge().text()).toBe('2')
    await page.go('/devices/7/settings')
    expect(page.table()).toContain('2 settings differ.')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })

  it('reads the device at once, without waiting for its record', async () => {
    vi.mocked(getDevice).mockReturnValue(new Promise(() => {}))
    await open()

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })

  it('reads a device whose record says offline like any other', async () => {
    status = 'offline'
    const page = await open()

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(page.head()).toBe('1 setting differs')
    await page.press('Refresh')
    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
    await page.go('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
    expect(page.head()).toBe('1 setting differs')
  })

  it('reads on Refresh without waiting for the record', async () => {
    const page = await open()
    vi.mocked(getDevice).mockReturnValue(new Promise(() => {}))

    await page.press('Refresh')

    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
  })

  it('lists nothing the device also reports from the reading before while it reads', async () => {
    let reading = 'old-value'
    let row: () => Promise<unknown> = async () => ({ sync_status: 'synced', last_synced: READ_AT, config: {} })
    vi.mocked(getStoredDeviceConfig).mockImplementation(() => row() as never)
    vi.mocked(getTypedReading).mockImplementation(async () =>
      ({ configuration: { raw: { made_up: reading } }, since_before: null }) as never)
    const page = await open('/devices/7/settings')
    const group = () => page.wrapper.find('[data-group="also-reported"]')
    const table = () => page.wrapper.get('[data-testid="settings-table"]').text()
    await group().get('button.toggle').trigger('click')
    expect(table()).toContain('old-value')

    const read = held()
    vi.mocked(readDeviceSettings).mockReturnValue(read.promise)
    await page.press('Read again')
    expect(table()).not.toContain('old-value')

    // The read has ended and its comparison is here, the stored reading is not yet loaded.
    row = () => new Promise(() => {})
    reading = 'new-value'
    read.done()
    await flushPromises()
    expect(table()).not.toContain('old-value')
  })

  it('reloads what History shows after a save that ends late', async () => {
    const page = await open('/devices/7/history')
    vi.mocked(getDesiredConfigNew).mockResolvedValue(
      { config: { made_up: 'saved late' }, sources: {}, comparison: twoDiffer } as never)

    wroteLate('7')
    await flushPromises()

    expect(useDeviceConfigNewStore().desiredConfig).toEqual({ made_up: 'saved late' })
    expect(page.head()).toBe('2 settings differ')
  })

  it('says each difference as set here and on the device', async () => {
    kept = comparison(3, [
      line('led.power_indication'),
      { path: 'mqtt.password', state: 'differs', secret: true },
      { path: 'light', state: 'differs', why: 'not_on_device' },
    ])
    const page = await open()

    expect(page.lines()).toEqual([
      'Led › Power indication: set here No, the device has Yes.',
      'Mqtt › Password: changed, not shown.',
      'Light › Light: not on the device.',
    ])
  })

  it.each([
    ['no answer', failed(504, 'no_answer'), 'the device did not answer', 'could not be read'],
    ['the deadline passed', failed(408, ''), 'the device did not answer', 'took too long'],
    ['a refused login', failed(502, 'login_refused'), 'could not be read now', 'could not be read'],
  ])('dates the number after a read that failed: %s', async (_why, failure, said, reason) => {
    vi.mocked(readDeviceSettings).mockRejectedValue(failure)
    const page = await open()

    expect(page.head()).toBe(`1 setting differs · read ${when}, ${said}`)
    expect(page.chip()).toBe(`1 setting differs · read ${when}, ${said}`)
    expect(page.badge().exists()).toBe(false)
    // The Overview keeps the full reason.
    expect(page.card().get('[data-testid="read-settings-result"]').text()).toContain(reason)
    await page.go('/devices/7/settings')
    expect(page.table()).toContain(`1 setting differs. Read ${when}, ${said}.`)
  })

  it.each([
    ['nothing is set', comparison(0, [line('led.power_indication', 'not_set')]), 'Nothing set here yet'],
    ['the device was never read', comparison(0, [line('led.power_indication', 'not_read')], ''), 'Difference not known'],
    ['the server cannot compare', { ...oneDiffers, reason: 'made-up reason' }, 'Difference not known'],
    ['the server sends no comparison', null, 'Difference not known'],
    ['all is the same', comparison(0, [line('led.power_indication', 'same')]), 'No difference found'],
  ])('says where %s', async (_why, answer, said) => {
    kept = answer
    const page = await open()

    expect(page.head()).toBe(said)
    expect(page.chip()).toBe(said)
    expect(page.badge().exists()).toBe(false)
  })

  it('reads again on Refresh, and after a change on the Settings tab says the new number', async () => {
    const page = await open()
    kept = twoDiffer
    await page.wrapper.get('[data-testid="tab-overview"]').findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()
    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
    expect(page.head()).toBe('2 settings differ')

    await page.go('/devices/7/settings')
    kept = comparison(0, [line('led.power_indication', 'same')])
    page.wrapper.getComponent(DeviceSettingsTab).vm.$emit('changed')
    await flushPromises()

    expect(page.head()).toBe('No difference found')
    expect(page.table()).toContain('No difference found.')
  })

  it('gives the table no number either while a read runs', async () => {
    const page = await open('/devices/7/settings')
    vi.mocked(readDeviceSettings).mockReturnValue(held().promise)
    await page.press('Read again')

    expect(page.table()).toContain('Checking for differences...')
    expect(page.table()).not.toMatch(/\d+ settings? differs?/)
    expect(page.head()).toBe('Checking for differences...')
    expect(page.wrapper.get('[data-testid="settings-table"]').text()).not.toMatch(/\d+ differs?/)
  })

  // The read has ended, but what the page holds is still the comparison of the reading before.
  it('gives no number until the comparison of the new reading is here', async () => {
    const page = await open('/devices/7/settings')
    vi.mocked(getDesiredConfigNew).mockReturnValue(new Promise(() => {}))
    await page.press('Read again')

    expect(page.head()).toBe('Checking for differences...')
    expect(page.badge().exists()).toBe(false)
  })

  it('reads the device on the Refresh of the Settings tab too', async () => {
    const page = await open('/devices/7/settings')
    await page.wrapper.get('[data-testid="tab-settings"]').findAll('button').find((b) => b.text() === 'Read again')!
      .trigger('click')
    await flushPromises()

    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
  })

  it('counts a read still running at page entry as the read of this opening', async () => {
    const read = held()
    vi.mocked(readDeviceSettings).mockReturnValue(read.promise)
    const page = await open()
    await page.go('/devices/8')
    let record!: () => void
    vi.mocked(getDevice).mockImplementation((id) => new Promise((ok) => {
      record = () => ok({ id: Number(id), type: 'SHPLG-S', status: 'online', settings: '{}' } as never)
    }))
    await page.go('/devices/7')

    read.done()
    await flushPromises()
    record()
    await flushPromises()

    expect(vi.mocked(readDeviceSettings).mock.calls.filter(([id]) => id === '7')).toHaveLength(1)
  })

  it('reads the device where only the second request for its record answers, on opening', async () => {
    vi.mocked(getDevice).mockRejectedValueOnce(new Error('made-up failure'))
    vi.spyOn(console, 'error').mockImplementation(() => {})
    await open()

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })

  it('names no difference of the reading before in what a send would write', async () => {
    vi.mocked(getConfigStatusNew).mockResolvedValue({ pending_changes: true, has_overrides: true } as never)
    const page = await open('/devices/7/settings')
    const will = () => page.wrapper.get('[data-testid="settings-apply-will"]').text()
    expect(will()).toContain('By the reading of')

    vi.mocked(readDeviceSettings).mockReturnValue(held().promise)
    await page.press('Read again')

    expect(will()).not.toContain('By the reading of')
    expect(will()).toContain('Checking for differences...')
  })

  it('says on the Overview why the comparison could not be fetched', async () => {
    vi.mocked(getDesiredConfigNew).mockRejectedValue(
      { isAxiosError: true, response: { status: 500, data: { error: { message: 'made-up: no comparison' } } } })
    const page = await open()

    expect(page.head()).toBe('Difference not known')
    expect(page.card().get('[data-testid="difference-not-known"]').text()).toBe('made-up: no comparison')
  })

  it('says above the table too that nothing is set', async () => {
    kept = comparison(0, [line('led.power_indication', 'not_set')])
    const page = await open('/devices/7/settings')

    expect(page.table()).toContain('Nothing set here yet.')
    expect(page.table()).not.toContain('No difference found')
    expect(page.table()).not.toContain('Nothing is set here.')
  })

  it('shows no device value and no state of the reading before in an open line', async () => {
    const page = await open('/devices/7/settings')
    const row = () => page.wrapper.get('[data-testid="settings-table"] tr[data-path="led.power_indication"]')
    expect(row().get('[data-cell="state"]').text()).toBe('Differs')

    vi.mocked(readDeviceSettings).mockReturnValue(held().promise)
    await page.press('Read again')

    expect(row().get('[data-cell="state"]').text()).toBe('—')
    expect(row().get('[data-cell="device"]').text()).toBe('—')
    expect(page.wrapper.find('[data-testid="settings-table"] .differs, [data-testid="settings-table"] .warn').exists())
      .toBe(false)
  })

  it('asks the comparison again for a save that ends after its page was left and opened again', async () => {
    const page = await open()
    kept = twoDiffer

    wroteLate('7')
    await flushPromises()

    expect(page.head()).toBe('2 settings differ')
  })

  it('reads on the Refresh of the Settings tab while the comparison of the last read is not here', async () => {
    const page = await open('/devices/7/settings')
    vi.mocked(getDesiredConfigNew).mockReturnValue(new Promise(() => {}))
    // A read asked for elsewhere, so that only the comparison stays awaited and the page is not loading.
    void readSettingsOf('7')
    await flushPromises()

    await page.wrapper.get('[data-testid="tab-settings"]').findAll('button').find((b) => b.text() === 'Read again')!
      .trigger('click')
    await flushPromises()

    expect(readDeviceSettings).toHaveBeenCalledTimes(3)
  })

  it('says on the Overview that the server sends no comparison', async () => {
    kept = null
    const page = await open()

    expect(page.card().get('[data-testid="difference-not-known"]').text()).toBe('No comparison from the server.')
  })

  it('starts another device without the number of the one before', async () => {
    const page = await open()
    vi.mocked(readDeviceSettings).mockReturnValue(held().promise)
    await page.go('/devices/8')

    expect(page.head()).toBe('Checking for differences...')
    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
  })
})
