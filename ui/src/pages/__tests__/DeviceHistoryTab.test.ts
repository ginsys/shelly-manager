import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import DeviceHistoryTab from '../DeviceHistoryTab.vue'
import { settingsReads } from '@/components/devices/settingsReads'
import { forgetReads } from './deviceTabs'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'

vi.mock('@/api/deviceConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/deviceConfig')>()
  return { ...actual, getConfigHistory: vi.fn() }
})

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

vi.mock('@/api/desiredRollback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/desiredRollback')>()
  return { ...actual, getDesiredHistory: vi.fn(), rollbackDesired: vi.fn() }
})

import { getConfigHistory } from '@/api/deviceConfig'
import { getDesiredHistory } from '@/api/desiredRollback'
import { getConfigSchema } from '@/api/typedConfig'

// ginsys/shelly-manager#747 slice 1: the history of the stored configuration, shown as fields.
const stubs = {
  'router-link': true,
  ConfigEditor: true,
  ConfigView: {
    props: ['config'],
    template: '<div class="stub-view" data-testid="stub-view">{{ Object.keys(config || {}).join(",") }}</div>',
  },
}

const entry = (over: Record<string, unknown> = {}) => ({
  id: 11,
  deviceId: 7,
  timestamp: '2026-11-20T10:00:00Z',
  source: 'import',
  user: 'user',
  config: { relays: { a: 1 } },
  oldConfig: null,
  changes: null,
  ...over,
})

async function mountTab() {
  const store = useDeviceConfigNewStore()
  vi.spyOn(store, 'refresh').mockImplementation(async () => undefined)
  const wrapper = mount(DeviceHistoryTab, { props: { deviceId: '7', editing: false }, global: { stubs } })
  await flushPromises()
  return wrapper
}

enableAutoUnmount(afterEach)

describe('DeviceHistoryTab', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    forgetReads()
    vi.mocked(getConfigHistory).mockResolvedValue([])
    vi.mocked(getDesiredHistory).mockResolvedValue([])
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('none'))
  })

  // ginsys/shelly-manager#1066: what the device had is the reads; everything else stored stays reachable below.
  const changed = (...settings: [string, unknown, unknown][]) => ({
    oldConfig: { a: 1 },
    read: { compared: true, settings: settings.map(([path, expected, actual]) => ({ path, expected, actual })) },
  })
  const own = (...paths: string[]) => ({ oldConfig: { a: 1 }, read: { compared: true, own: paths } })
  const firstRead = { read: { first: true, compared: false } }
  const reads = (wrapper: Awaited<ReturnType<typeof mountTab>>) =>
    wrapper.findAll('[data-testid="history-entry"]').map((row) => row.text())

  it('lists the reads with their time and what each found, under the names of the form', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue({
      properties: {
        led: { type: 'object', title: 'Status lights', properties: { power_indication: { type: 'boolean', title: 'Power light' } } },
      },
    } as any)
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry(changed(['led.power_indication', true, false])),
      entry({ id: 10, ...firstRead }),
    ] as any)
    const wrapper = await mountTab()

    expect(getConfigHistory).toHaveBeenCalledWith('7')
    expect(wrapper.get('[data-testid="history-card"] h2').text()).toBe('What the device had')
    const rows = reads(wrapper)
    expect(rows).toHaveLength(2)
    expect(rows[0]).toContain(new Date('2026-11-20T10:00:00Z').toLocaleString())
    expect(rows[0]).toMatch(/Status lights › Power light:\s*Yes\s*→\s*No/)
    expect(rows[1]).toContain('First read')
  })

  it('says of a changed secret that it is not shown, and never shows the mask', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry(changed(['wifi.password', '********', '********']))] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain('changed, not shown')
    expect(reads(wrapper)[0]).not.toContain('**')
  })

  // A change the typed form cannot name is still a change.
  it('names a change in the device\'s own names where there is no other name for it', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry(own('coiot.peer', 'tz')),
    ] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain("Changed, in the device's own names: coiot.peer, tz")
    expect(reads(wrapper)[0]).not.toMatch(/no change|nothing changed/i)
  })

  it('says of a read with nothing recorded to compare with just that', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry({ read: { compared: false } })] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain('Read, with no earlier reading to compare with')
    expect(reads(wrapper)[0]).not.toContain('First read')
  })

  it('lists the changes under the device\'s own names with Show, beside the names of the form', async () => {
    const read = changed(['led.power_indication', true, false])
    const own = ['led_power_disable', 'vendor_mode']
    vi.mocked(getConfigHistory).mockResolvedValue([entry({ ...read, read: { ...read.read, own } })] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toMatch(/Led › Power indication:/)
    expect(reads(wrapper)[0]).not.toContain('vendor_mode')

    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')

    expect(reads(wrapper)[0]).toContain("Changed, in the device's own names: led_power_disable, vendor_mode")
    const row = wrapper.get('[data-testid="history-entry"]').html()
    expect(row).toContain('data-testid="stub-view"')
    expect(row.indexOf('vendor_mode')).toBeLessThan(row.indexOf('data-testid="stub-view"'))
  })

  it('counts changes without a name in the form too, and shows them on demand', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry(own('a_one', 'b_two', 'c_three', 'd_four'))] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain('4 settings changed')
    expect(reads(wrapper)[0]).not.toContain('a_one')

    await wrapper.get('[data-testid="changes-show"]').trigger('click')

    expect(reads(wrapper)[0]).toContain('a_one, b_two, c_three, d_four')
  })

  it('says of a secret in a section that came that it is not shown', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry(changed(['wifi', undefined, { ssid: 'example-net', password: '********' }])),
    ] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain('example-net')
    expect(reads(wrapper)[0]).toContain('not shown')
    expect(reads(wrapper)[0]).not.toContain('**')
  })

  it('keeps a read that found no setting changed with the other records', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry({ oldConfig: { a: 1 }, read: { compared: true } }),
      entry({ id: 10, ...firstRead }),
    ] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)).toHaveLength(1)
    expect(reads(wrapper)[0]).toContain('First read')
    const other = wrapper.get('[data-testid="history-other"]')
    expect(other.get('summary').text()).toBe('Other stored records (1)')
    const rows = other.findAll('[data-testid="history-other-entry"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('import')
    expect(rows[0].find('[data-testid="history-toggle-11"]').exists()).toBe(true)
  })

  it('says where only the newest records are listed', async () => {
    const records = Array.from({ length: 50 }, (_, i) => entry({ id: i + 1, source: 'manual' }))
    vi.mocked(getConfigHistory).mockResolvedValue(records as any)
    const wrapper = await mountTab()

    expect(wrapper.get('[data-testid="history-window"]').text()).toBe('Only the newest 50 stored records are listed.')
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe('No read with a change is among them.')
  })

  it('says nothing of older records where all are listed', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry()] as any)
    const wrapper = await mountTab()

    expect(wrapper.find('[data-testid="history-window"]').exists()).toBe(false)
  })

  it('counts many changes, and shows them on demand', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry(changed(['mqtt.server', 'a', 'b'], ['mqtt.user', 'c', 'd'], ['mqtt.port', 1, 2], ['mqtt.enable', false, true])),
    ] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)[0]).toContain('4 settings changed')
    expect(wrapper.findAll('[data-testid="change-line"]')).toHaveLength(0)

    await wrapper.get('[data-testid="changes-show"]').trigger('click')

    expect(wrapper.findAll('[data-testid="change-line"]')).toHaveLength(4)
  })

  it('keeps every other stored record in one closed line below, with its time and Show', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([
      entry(),
      entry({ id: 10, source: 'template', user: 'template' }),
      entry({ id: 9, source: 'manual', config: { wifi: {} } }),
      entry({ id: 8, source: 'updated', user: 'api' }),
    ] as any)
    const wrapper = await mountTab()

    expect(reads(wrapper)).toHaveLength(1)
    const other = wrapper.get('[data-testid="history-other"]')
    expect(other.element.tagName).toBe('DETAILS')
    expect(other.attributes('open')).toBeUndefined()
    expect(other.get('summary').text()).toBe('Other stored records (3)')
    const rows = other.findAll('[data-testid="history-other-entry"]')
    expect(rows.map((r) => r.text())).toEqual([
      expect.stringContaining('template'),
      expect.stringContaining('manual'),
      expect.stringContaining('updated'),
    ])
    expect(rows[2].text()).toContain(new Date('2026-11-20T10:00:00Z').toLocaleString())

    await wrapper.get('[data-testid="history-toggle-9"]').trigger('click')

    expect(rows[1].get('[data-testid="stub-view"]').text()).toBe('wifi')
  })

  it('has no line for other records where there is none', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry()] as any)
    const wrapper = await mountTab()

    expect(wrapper.find('[data-testid="history-other"]').exists()).toBe(false)
  })

  it('says that no read is stored where only other records are', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry({ source: 'manual' })] as any)
    const wrapper = await mountTab()

    expect(wrapper.get('[data-testid="history-empty"]').text()).toContain('No read of the device is stored')
  })

  it('opens an entry to its configuration as fields, and closes it again', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry()] as any)
    const wrapper = await mountTab()
    const history = () => wrapper.get('[data-testid="history-card"]')

    expect(history().find('[data-testid="stub-view"]').exists()).toBe(false)

    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')
    expect(history().get('[data-testid="stub-view"]').text()).toBe('relays')
    expect(history().find('pre').exists()).toBe(false)

    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')
    expect(history().find('[data-testid="stub-view"]').exists()).toBe(false)
  })

  it('opens one entry without opening the others', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry(), entry({ id: 10, config: { wifi: {} } })] as any)
    const wrapper = await mountTab()

    await wrapper.get('[data-testid="history-toggle-10"]').trigger('click')

    const views = wrapper.findAll('[data-testid="history-card"] [data-testid="stub-view"]')
    expect(views).toHaveLength(1)
    expect(views[0].text()).toBe('wifi')
  })

  it('says an entry holds no configuration when it recorded none', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry({ config: null })] as any)
    const wrapper = await mountTab()

    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')

    expect(wrapper.get('[data-testid="history-card"]').text()).toContain('No configuration was recorded')
  })

  it('shows a configuration that came as text as text', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry({ config: 'not json: mqtt on' })] as any)
    const wrapper = await mountTab()

    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')

    const card = wrapper.get('[data-testid="history-card"]')
    expect(card.get('pre').text()).toBe('not json: mqtt on')
    expect(card.find('[data-testid="stub-view"]').exists()).toBe(false)
  })

  it('shows a failed read in the card', async () => {
    vi.mocked(getConfigHistory).mockRejectedValue(new Error('Forbidden'))
    const wrapper = await mountTab()

    expect(wrapper.get('[data-testid="history-error"]').text()).toContain('Forbidden')
  })

  it('reads the history again when a read of the device ends', async () => {
    const wrapper = await mountTab()
    vi.mocked(getConfigHistory).mockResolvedValue([entry()] as any)

    settingsReads.value.set(7, { busy: true, text: '' })
    await flushPromises()
    expect(getConfigHistory).toHaveBeenCalledTimes(1)

    settingsReads.value.set(7, { text: '' })
    await flushPromises()
    expect(wrapper.findAll('[data-testid="history-entry"]')).toHaveLength(1)
  })

  // Two reads of the history can overlap: the older answer must not replace the newer one.
  it('keeps the answer of the newest read when an older one answers last', async () => {
    const pending: Array<(v: any) => void> = []
    vi.mocked(getConfigHistory).mockImplementation(() => new Promise((resolve) => pending.push(resolve)) as any)
    const wrapper = await mountTab()
    settingsReads.value.set(7, { text: '' })
    await flushPromises()
    expect(pending).toHaveLength(2)

    pending[1]([entry()])
    await flushPromises()
    pending[0]([])
    await flushPromises()

    expect(wrapper.findAll('[data-testid="history-entry"]')).toHaveLength(1)
  })

  it('offers no Restore: the call it would make merges into the stored row and cannot bring back a secret', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry()] as any)
    const wrapper = await mountTab()
    await wrapper.get('[data-testid="history-toggle-11"]').trigger('click')

    expect(wrapper.text()).not.toContain('Restore')
  })
})
