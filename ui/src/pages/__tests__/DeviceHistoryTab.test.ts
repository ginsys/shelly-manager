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

vi.mock('@/api/desiredRollback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/desiredRollback')>()
  return { ...actual, getDesiredHistory: vi.fn(), rollbackDesired: vi.fn() }
})

import { getConfigHistory } from '@/api/deviceConfig'
import { getDesiredHistory } from '@/api/desiredRollback'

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
  source: 'manual',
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
  })

  it('lists each entry with its time, action and who changed it', async () => {
    vi.mocked(getConfigHistory).mockResolvedValue([entry(), entry({ id: 10, source: 'updated', user: 'api' })] as any)
    const wrapper = await mountTab()

    expect(getConfigHistory).toHaveBeenCalledWith('7')
    const rows = wrapper.findAll('[data-testid="history-entry"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain(new Date('2026-11-20T10:00:00Z').toLocaleString())
    expect(rows[0].text()).toContain('manual')
    expect(rows[0].text()).toContain('user')
    expect(rows[1].text()).toContain('updated')
    expect(rows[1].text()).toContain('api')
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

  it('says there is no history when the list is empty', async () => {
    const wrapper = await mountTab()

    expect(wrapper.get('[data-testid="history-empty"]').text()).toContain('No history')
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
