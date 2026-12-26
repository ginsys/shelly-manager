import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import { routes } from '@/router/routes'
import DevicePage from '../DevicePage.vue'
import { forgetReads } from './deviceTabs'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'

vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: () => false,
  updateDeviceAuth: vi.fn(),
}))
vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getDeviceCapabilities: vi.fn(), getConfigSchema: vi.fn() }
})
vi.mock('@/api/deviceConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/deviceConfig')>()
  return {
    ...actual,
    detectConfigDrift: vi.fn(),
    getStoredDeviceConfig: vi.fn(),
    getTypedReading: vi.fn(),
    readDeviceSettings: vi.fn(),
    getConfigHistory: vi.fn(),
  }
})
vi.mock('@/api/desiredRollback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/desiredRollback')>()
  return { ...actual, getDesiredHistory: vi.fn(), rollbackDesired: vi.fn() }
})

import { getDevice, getDeviceStatus, getDeviceEnergy } from '@/api/devices'
import { getDeviceCapabilities, getConfigSchema } from '@/api/typedConfig'
import {
  detectConfigDrift,
  getStoredDeviceConfig,
  getTypedReading,
  readDeviceSettings,
  getConfigHistory,
} from '@/api/deviceConfig'
import { getDesiredHistory } from '@/api/desiredRollback'

// ginsys/shelly-manager#1066: one page per device, with tabs.
enableAutoUnmount(afterEach)

const stubs = { ConfigEditor: true, ConfigView: true }

// The page under the app's own routes, keyed as the layout keys it.
const Layout = defineComponent({
  setup() {
    const route = useRoute()
    return () => h(RouterView, { key: route.meta.devicePage ? `/devices/${route.params.id}` : route.path })
  },
})
const Elsewhere = defineComponent({ render: () => h('p', 'elsewhere') })

async function open(address: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: Elsewhere },
      ...routes.filter((r) => r.path.startsWith('/devices/')),
    ],
  })
  vi.spyOn(useDeviceConfigNewStore(), 'refresh').mockResolvedValue(undefined as never)
  router.push(address)
  await router.isReady()
  const wrapper = mount(Layout, { global: { plugins: [router], stubs } })
  await flushPromises()
  const go = async (to: string) => {
    await router.push(to)
    await flushPromises()
  }
  return { wrapper, router, go }
}

const settingsTab = '[data-testid="tab-settings"]'
const reading = () => {
  let settle: () => void = () => {}
  const promise = new Promise<undefined>((resolve) => (settle = () => resolve(undefined)))
  return { promise, settle: () => settle() }
}

beforeEach(() => {
  vi.resetAllMocks()
  forgetReads()
  // The global setup swaps links for a stand-in object; the tabs are real links here.
  vi.mocked(document.createElement).mockImplementation(((tag: string) =>
    Document.prototype.createElement.call(document, tag)) as never)
  vi.mocked(getDevice).mockImplementation(async (id) => ({
    id: Number(id), ip: '192.0.2.41', mac: 'AA', type: 'SHPLG-S', name: `Plug ${id}`, firmware: '',
    status: 'online', last_seen: new Date().toISOString(), settings: '{}',
  }) as never)
  vi.mocked(getDeviceStatus).mockResolvedValue({ online: true, switches: [{ id: 0, output: true }] } as never)
  vi.mocked(getDeviceEnergy).mockResolvedValue({ power: 12.4 } as never)
  vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  vi.mocked(getConfigSchema).mockResolvedValue({ type: 'object', properties: {} } as never)
  vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: true, driftFields: ['led.power_indication'] })
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
  vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  vi.mocked(getConfigHistory).mockResolvedValue([])
  vi.mocked(getDesiredHistory).mockResolvedValue([])
})

describe('Device page tabs', () => {
  it('names the device, its state and its difference once, above the tabs', async () => {
    const { wrapper } = await open('/devices/7')

    const head = wrapper.get('[data-testid="device-head"]').text()
    expect(head).toContain('Plug 7')
    expect(head).toContain('SHPLG-S')
    expect(head).toContain('1 setting differs')
    expect(head).toContain('Switch is on · 12.4 W')
    expect(wrapper.get('nav [aria-current="page"]').text()).toBe('Overview')
  })

  it('contacts no device for the settings until the Settings tab is opened, and then once', async () => {
    const { go, wrapper } = await open('/devices/7')
    expect(readDeviceSettings).not.toHaveBeenCalled()

    await go('/devices/7/settings')
    await go('/devices/7/history')
    await go('/devices/7/settings')

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    // The count is its own word: a screen reader says the link as it is written.
    expect(wrapper.get('nav [aria-current="page"]').text()).toBe('Settings 1')
  })

  it('keeps an unsaved edit while another tab is shown', async () => {
    const { go, wrapper } = await open('/devices/7/settings')
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')

    await go('/devices/7')
    await go('/devices/7/settings')

    expect(wrapper.find('[data-testid="save-overrides"]').exists()).toBe(true)
  })

  it.each([
    ['a change of tab', ['/devices/7', '/devices/7/settings']],
    ['leaving the page and coming back', ['/', '/devices/7/settings']],
  ])('offers no apply while the device is read, also after %s', async (_name, path) => {
    const running = reading()
    vi.mocked(readDeviceSettings).mockReturnValue(running.promise)
    const { go, wrapper } = await open('/devices/7/settings')
    for (const to of path) await go(to)
    useDeviceConfigNewStore().status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()

    const apply = () => wrapper.findAll('button').find((b) => b.text() === 'Apply Config')!
    expect(apply().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="apply-off-why"]').text()).toContain('until the read of the device is done')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)

    running.settle()
    await flushPromises()
    expect(apply().attributes('disabled')).toBeUndefined()
  })

  it('asks for the difference again after an apply that failed, for it may have written', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { wrapper } = await open('/devices/7/settings')
    const store = useDeviceConfigNewStore()
    vi.spyOn(store, 'apply').mockRejectedValue(new Error('timeout'))
    store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()
    vi.mocked(detectConfigDrift).mockClear()

    await wrapper.findAll('button').find((b) => b.text() === 'Apply Config')!.trigger('click')
    await flushPromises()

    expect(detectConfigDrift).toHaveBeenCalledTimes(1)
  })

  it('says why the read on opening failed, and keeps the last reading', async () => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValue({
      id: 3, device_id: 7, config: { name: 'Plug' }, sync_status: 'synced',
      last_synced: '2026-11-20T09:00:00Z', updated_at: '2026-11-20T09:00:00Z',
    } as never)
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    const { wrapper } = await open('/devices/7/settings')

    expect(wrapper.get('[data-testid="reading-error"]').text()).toBe('Device not responding')
    expect(wrapper.find('[data-testid="reading-time"]').exists()).toBe(true)
  })

  // ginsys/shelly-manager#1072
  it('drops the note about an apply when a later reading comes from elsewhere', async () => {
    const row = (date: string) => ({
      id: 3, device_id: 7, config: { name: 'Plug' }, sync_status: 'synced', last_synced: date, updated_at: date,
    })
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row('2026-11-20T09:00:00Z') as never)
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { wrapper } = await open('/devices/7/settings')
    const store = useDeviceConfigNewStore()
    vi.spyOn(store, 'apply').mockResolvedValue({ success: true, applied_count: 1, failed_count: 0 } as never)
    store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    await wrapper.findAll('button').find((b) => b.text() === 'Apply Config')!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="reading-stale"]').exists()).toBe(true)

    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row('2026-11-21T09:00:00Z') as never)
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="reading-stale"]').exists()).toBe(false)
  })

  // ginsys/shelly-manager#1072
  it('says that the names of the settings could not be loaded', async () => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValue({
      id: 3, device_id: 7, config: { name: 'Plug' }, sync_status: 'synced',
      last_synced: '2026-11-20T09:00:00Z', updated_at: '2026-11-20T09:00:00Z',
    } as never)
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('no schema'))
    const { wrapper } = await open('/devices/7/settings')

    expect(wrapper.get('[data-testid="reading-names-missing"]').text()).toContain('could not be loaded')
  })

  it('starts another device clean', async () => {
    const { go, wrapper } = await open('/devices/7/settings')
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')

    await go('/devices/8')

    expect(wrapper.find(settingsTab).exists()).toBe(false)
    expect(wrapper.get('[data-testid="device-head"]').text()).toContain('Plug 8')
  })
})
