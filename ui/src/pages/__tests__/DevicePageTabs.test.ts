import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import { routes } from '@/router/routes'
import { forgetReads } from './deviceTabs'
import DeviceHistoryTab from '@/pages/DeviceHistoryTab.vue'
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
vi.mock('@/api/configNew', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/configNew')>()),
  getDeviceOverridesNew: vi.fn(),
}))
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

import { getDevice, getDeviceStatus, getDeviceEnergy, updateDevice } from '@/api/devices'
import { getDeviceCapabilities, getConfigSchema } from '@/api/typedConfig'
import { getDeviceOverridesNew } from '@/api/configNew'
import {
  detectConfigDrift,
  getStoredDeviceConfig,
  getTypedReading,
  readDeviceSettings,
  getConfigHistory,
} from '@/api/deviceConfig'
import { getDesiredHistory, rollbackDesired, RollbackRefused } from '@/api/desiredRollback'
import { notice, dismissNotice } from '@/composables/useNotice'
import { TemplateSaveError } from '@/api/templates'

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
  // The device list of the not-found route is not what these tests look at.
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: Elsewhere },
      ...routes.filter((r) => r.path.startsWith('/devices/')),
      { ...routes.find((r) => r.name === 'not-found')!, component: Elsewhere } as never,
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
const editor = { name: 'ConfigEditor' }
// Makes a change, without which there is nothing to save, and saves it.
async function save(wrapper: Awaited<ReturnType<typeof open>>['wrapper']) {
  wrapper.findComponent(editor).vm.$emit('update:modelValue', { led: { power_indication: true } })
  await flushPromises()
  await wrapper.get('[data-testid="save-overrides"]').trigger('click')
  await flushPromises()
}
const version = {
  id: 5, created_at: '2026-11-20T09:00:00Z', action: 'overrides', changed_by: 'admin', restored_from: null,
  // Not what is wanted now, so it can be gone back to.
  new_desired: '{"led":{"power_indication":false}}',
}
const pending = <T>() => {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => {
    resolve = ok
    reject = fail
  })
  return { promise, resolve, reject }
}
// The store holds what a loaded page holds: a configuration that waits to be applied.
async function loaded() {
  useDeviceConfigNewStore().status = { pending_changes: true, template_count: 1, has_overrides: false } as never
  await flushPromises()
}
const reading = () => {
  let settle: () => void = () => {}
  const promise = new Promise<undefined>((resolve) => (settle = () => resolve(undefined)))
  return { promise, settle: () => settle() }
}

beforeEach(() => {
  vi.resetAllMocks()
  forgetReads()
  dismissNotice()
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
  vi.mocked(getDeviceOverridesNew).mockResolvedValue({ overrides: {} } as never)
})

describe('Device page tabs', () => {
  it('names the device, its state and its difference once, above the tabs', async () => {
    const { wrapper } = await open('/devices/7')

    expect(wrapper.findAll('[data-testid="device-head"]')).toHaveLength(1)
    const head = wrapper.get('[data-testid="device-head"]')
    const nav = wrapper.get('nav').element
    expect(head.element.compareDocumentPosition(nav) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(head.text()).toContain('Plug 7')
    expect(head.text()).toContain('SHPLG-S')
    expect(head.text()).toContain('1 setting differs')
    expect(head.text()).toContain('Switch is on · 12.4 W')
    expect(head.get('[data-testid="device-status"]').text().toLowerCase()).toContain('online')
    expect(wrapper.findAll('[data-testid="device-status"]')).toHaveLength(1)
    expect(wrapper.get('nav [aria-current="page"]').text()).toBe('Overview')
  })

  // On and Off switch relay 0, and the server lists a device's relays in no fixed order.
  it.each([
    ['last', [{ id: 1, output: true }, { id: 0, output: false }]],
    ['first', [{ id: 0, output: false }, { id: 1, output: true }]],
  ])('shows the state of the relay that On and Off switch where it stands %s', async (_where, switches) => {
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true, switches } as never)
    const { wrapper } = await open('/devices/7')

    expect(wrapper.get('[data-testid="device-head"]').text()).toContain('Switch is off · 12.4 W')
  })

  // The field is out of sight then, so its failure goes where it is seen.
  it('tells of a name save refused while another tab is shown', async () => {
    let refuse!: (reason: Error) => void
    vi.mocked(updateDevice).mockReturnValue(new Promise((_resolve, reject) => { refuse = reject }))
    const { go, wrapper } = await open('/devices/7')
    await wrapper.get('[data-testid="this-device"] input').setValue('Kitchen')
    await wrapper.get('[data-testid="this-device"] form').trigger('submit')

    await go('/devices/7/history')
    refuse(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(notice.value?.message).toContain('the device changed meanwhile')
  })

  it('contacts no device for the settings until the Settings tab is opened, and then once', async () => {
    const { router, wrapper } = await open('/devices/7')
    const click = async (to: string) => {
      await wrapper.get(`nav a[href="${to}"]`).trigger('click')
      await flushPromises()
    }
    expect(readDeviceSettings).not.toHaveBeenCalled()

    await click('/devices/7/history')
    expect(readDeviceSettings).not.toHaveBeenCalled()

    await click('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(readDeviceSettings).toHaveBeenCalledWith('7')
    // The count is its own word: a screen reader says the link as it is written.
    expect(wrapper.get('nav [aria-current="page"]').text()).toBe('Settings 1')

    await click('/devices/7')
    await click('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)

    // The tabs are steps of the browser's history.
    router.back()
    await flushPromises()
    expect(wrapper.get('nav [aria-current="page"]').text()).toBe('Overview')
  })

  it('keeps an unsaved edit while another tab is shown, and offers no rollback over it', async () => {
    vi.mocked(getDesiredHistory).mockResolvedValue([version] as never)
    const { go, wrapper } = await open('/devices/7/settings')
    await loaded()
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    const typed = { led: { power_indication: true } }
    wrapper.findComponent(editor).vm.$emit('update:modelValue', typed)
    await flushPromises()

    await go('/devices/7/history')
    expect(wrapper.get('[data-testid="rollback-5"]').attributes('disabled')).toBeDefined()
    await go('/devices/7/settings')

    expect(wrapper.find('[data-testid="save-overrides"]').exists()).toBe(true)
    expect(wrapper.findComponent(editor).props('modelValue')).toEqual(typed)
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

    const apply = () => wrapper.findAll('button').find((b) => b.text() === 'Send to device')!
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

    await wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
    await flushPromises()

    expect(detectConfigDrift).toHaveBeenCalledTimes(1)
  })

  it('checks the difference again after a read, but only once the Overview is shown', async () => {
    const { go } = await open('/devices/7')
    vi.mocked(detectConfigDrift).mockClear()

    await go('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(detectConfigDrift).not.toHaveBeenCalled()

    await go('/devices/7')
    expect(detectConfigDrift).toHaveBeenCalledTimes(1)
  })

  it('checks nothing again after a read that failed', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    const { go } = await open('/devices/7')
    vi.mocked(detectConfigDrift).mockClear()

    await go('/devices/7/settings')
    await go('/devices/7')

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(detectConfigDrift).not.toHaveBeenCalled()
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
    await wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="reading-stale"]').exists()).toBe(true)

    const refresh = async () => {
      await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
      await flushPromises()
    }
    // The reading from before the apply is no later one.
    await refresh()
    expect(wrapper.find('[data-testid="reading-stale"]').exists()).toBe(true)

    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row('2026-11-21T09:00:00Z') as never)
    await refresh()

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
    const edit = () => wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    await edit()
    wrapper.findComponent(editor).vm.$emit('update:modelValue', { led: { power_indication: true } })

    await go('/devices/8')
    expect(wrapper.find(settingsTab).exists()).toBe(false)
    expect(wrapper.get('[data-testid="device-head"]').text()).toContain('Plug 8')

    await go('/devices/8/settings')
    expect(wrapper.find('[data-testid="save-overrides"]').exists()).toBe(false)
    await edit()
    expect(wrapper.findComponent(editor).props('modelValue')).toEqual({})
  })

  it('knows a device by one id, so that one read holds it', async () => {
    const { router } = await open('/devices/007/settings')

    expect(router.currentRoute.value.path).toBe('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(readDeviceSettings).toHaveBeenCalledWith('7')
  })

  it('keeps one read for the device when the app moves to its padded address during it', async () => {
    vi.mocked(readDeviceSettings).mockReturnValue(reading().promise)
    const { go, router } = await open('/devices/7/settings')

    await go('/devices/007/settings')

    expect(router.currentRoute.value.path).toBe('/devices/7/settings')
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })

  // The browser would send the requests of an id like "1/../2" to another device.
  it.each([
    ['with encoded slashes', '/devices/1%2F..%2F2/settings'],
    ['with an encoded leading zero', '/devices/%3007/settings'],
    ['that only starts as a number', '/devices/07e1/settings'],
  ])('opens no device page for an id %s', async (_name, address) => {
    const { router } = await open(address)

    expect(router.currentRoute.value.name).toBe('not-found')
    expect(getDevice).not.toHaveBeenCalled()
    expect(readDeviceSettings).not.toHaveBeenCalled()
  })

  it.each([
    ['failed', () => Promise.reject(new Error('timeout')), 'timeout'],
    ['succeeded', () => Promise.resolve({ success: true, applied_count: 1, failed_count: 0 }), 'sent to the device'],
  ])('says that an apply %s when another tab is shown by then', async (_name, outcome, word) => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const running = pending<void>()
    const { go, wrapper } = await open('/devices/7/settings')
    vi.spyOn(useDeviceConfigNewStore(), 'apply').mockReturnValue(running.promise.then(outcome) as never)
    await loaded()
    await wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
    await go('/devices/7/history')

    running.resolve()
    await flushPromises()

    expect(notice.value?.message.toLowerCase()).toContain(word)
  })

  it.each([
    ['another tab is shown', '/devices/7/history'],
    ['the device was left', '/'],
  ])('says that a save was refused when %s by then', async (_name, to) => {
    const running = pending<never>()
    const { go, wrapper } = await open('/devices/7/settings')
    vi.spyOn(useDeviceConfigNewStore(), 'saveOverrides').mockReturnValue(running.promise)
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    await save(wrapper)
    await go(to)

    running.reject(new TemplateSaveError('The name is too long.', [{ path: 'sys.device.name', message: 'too long' }]))
    await flushPromises()

    expect(notice.value?.message).toContain('The name is too long.')
  })

  it('keeps the list of the refused fields in sight when a failed refresh covers the page', async () => {
    const running = pending<never>()
    const { wrapper } = await open('/devices/7/settings')
    vi.spyOn(useDeviceConfigNewStore(), 'saveOverrides').mockReturnValue(running.promise)
    await wrapper.get(settingsTab).findAll('button').find((b) => b.text() === 'Show form')!.trigger('click')
    await save(wrapper)
    useDeviceConfigNewStore().error = 'Failed to load new config state'
    await flushPromises()

    running.reject(new TemplateSaveError('The name is too long.', [{ path: 'sys.device.name', message: 'too long' }]))
    await flushPromises()

    expect(wrapper.get('[data-testid="override-save-errors"]').text()).toContain('Sys › Device › Name: too long')
  })

  // The History tab is gone while the Settings tab stays: the end of its rollback must still reach the page.
  it.each([
    ['is done', (p: ReturnType<typeof pending<unknown>>) => p.resolve({ message: 'Rolled back.' }), 'Rolled back.'],
    ['fails', (p: ReturnType<typeof pending<unknown>>) =>
      p.reject(new RollbackRefused(500, 'X', 'The database is locked.', [])), 'The database is locked.'],
  ])('reads the configuration again when a rollback %s after History was left', async (_name, end, said) => {
    vi.mocked(getDesiredHistory).mockResolvedValue([version] as never)
    const running = pending<unknown>()
    vi.mocked(rollbackDesired).mockReturnValue(running.promise as never)
    const { go, wrapper } = await open('/devices/7/settings')
    await loaded()
    await go('/devices/7/history')
    await wrapper.get('[data-testid="rollback-5"]').trigger('click')
    await wrapper.get('[data-testid="rollback-confirm"]').trigger('click')
    await go('/devices/7/settings')
    const refresh = vi.mocked(useDeviceConfigNewStore().refresh)
    refresh.mockClear()

    end(running)
    await flushPromises()

    expect(refresh).toHaveBeenCalledWith('7')
    expect(notice.value?.message).toContain(said)
  })

  // ginsys/shelly-manager#1067: the table on the Settings tab is current after a rollback.
  it('asks for the comparison again when the History tab reports a rollback', async () => {
    const { go, wrapper } = await open('/devices/7/settings')
    await go('/devices/7/history')
    const compared = vi.spyOn(useDeviceConfigNewStore(), 'fetchComparison').mockResolvedValue()

    wrapper.getComponent(DeviceHistoryTab).vm.$emit('changed')
    await flushPromises()

    expect(compared).toHaveBeenCalledWith('7')
  })
})
