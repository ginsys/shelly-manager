import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import DeviceDetailPage from '../DevicePage.vue'

vi.mock('../../api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: () => false,
  updateDeviceAuth: vi.fn(),
}))
vi.mock('../../api/deviceConfig', () => ({ readDeviceSettings: vi.fn(), getStoredDeviceConfig: vi.fn() }))
vi.mock('../../api/configNew', () => ({ getDesiredConfigNew: vi.fn(), getConfigStatusNew: vi.fn() }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))
vi.mock('../../api/deviceWait', () => ({ getDeviceWait: vi.fn(), startDeviceWait: vi.fn(), stopDeviceWait: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy } from '../../api/devices'
import { readDeviceSettings } from '../../api/deviceConfig'
import { getConfigStatusNew, getDesiredConfigNew } from '../../api/configNew'
import { getDeviceCapabilities } from '../../api/typedConfig'
import { getDeviceWait } from '../../api/deviceWait'
import { deviceBusy, readSettingsOf } from '../../components/devices/settingsReads'

// The device page of a device that sleeps on a battery (ginsys/shelly-manager#1221).
const device = {
  id: 7, ip: '192.0.2.14', mac: '020000000014', type: 'SHHT-1', name: 'Cellar', firmware: '',
  status: 'online', last_seen: new Date().toISOString(), settings: '{}',
  desired_config: '{"led":{"power_indication":true}}',
}
const silent = { response: { status: 504, data: { success: false, error: { message: 'no', details: 'no_answer' } } } }
const waiting = { send: false, since: Date.now(), until: Date.now() + 3600_000, running: false }

async function openPage() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } } })
  await flushPromises()
  return wrapper
}

describe('DeviceDetailPage with a device that sleeps', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    vi.useFakeTimers()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(silent)
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('no meter'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
    vi.mocked(getDesiredConfigNew).mockResolvedValue({} as never)
    vi.mocked(getConfigStatusNew).mockResolvedValue({ pending_changes: true } as never)
    vi.mocked(getDeviceWait).mockResolvedValue(null)
  })
  afterEach(() => vi.useRealTimers())

  it('offers to wait once the read got no answer, to send only what was not sent', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(silent)
    const wrapper = await openPage()

    expect(wrapper.get('[data-testid="wait-read"]').text()).toBe('Read it when it wakes')
    expect(wrapper.find('[data-testid="wait-send"]').exists()).toBe(true)
  })

  it.each([undefined, '', '{}', 'null'])('offers no send where no settings are saved (%s)', async (desired_config) => {
    vi.mocked(getDevice).mockResolvedValue({ ...device, desired_config })
    vi.mocked(readDeviceSettings).mockRejectedValue(silent)
    const wrapper = await openPage()

    expect(wrapper.find('[data-testid="wait-read"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wait-send"]').exists()).toBe(false)
  })

  it('offers nothing for a device that was read', async () => {
    vi.mocked(readDeviceSettings).mockResolvedValue({} as never)
    const wrapper = await openPage()

    expect(wrapper.find('[data-testid="device-wait"]').exists()).toBe(false)
  })

  it('offers no send to the person who comes back after the settings were sent', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(silent)
    vi.mocked(getConfigStatusNew).mockResolvedValue({ pending_changes: false } as never)
    vi.mocked(getDeviceWait).mockResolvedValue({
      ...waiting, send: true, ended_at: Date.now(), woke_at: Date.now(), reason: 'done',
      answer: { status: 200, body: { success: true, data: { success: true, applied_count: 1, failed_count: 0 } } },
    })
    const wrapper = await openPage()

    expect(wrapper.get('[data-testid="device-wait"]').text()).toContain('The device woke at')
    expect(wrapper.find('[data-testid="wait-read"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wait-send"]').exists()).toBe(false)
  })

  it('loads the page again when the wait ends with the device read', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(silent)
    vi.mocked(getDeviceWait).mockResolvedValue(waiting)
    const wrapper = await openPage()
    const before = {
      record: vi.mocked(getDevice).mock.calls.length,
      compared: vi.mocked(getDesiredConfigNew).mock.calls.length,
      live: vi.mocked(getDeviceStatus).mock.calls.length,
    }
    expect(wrapper.text()).toContain('The settings could not be read')

    vi.mocked(getDeviceWait).mockResolvedValue({ ...waiting, ended_at: Date.now(), woke_at: Date.now(), reason: 'done' })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain('and was read.')
    expect(wrapper.text()).not.toContain('The settings could not be read')
    expect(vi.mocked(getDevice).mock.calls.length).toBeGreaterThan(before.record)
    expect(vi.mocked(getDesiredConfigNew).mock.calls.length).toBeGreaterThan(before.compared)
    expect(vi.mocked(getDeviceStatus).mock.calls.length).toBeGreaterThan(before.live)
  })

  // ginsys/shelly-manager#1236 point 22.
  it('stays busy when the wait ends while a read of the page still runs', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValueOnce(silent)
    vi.mocked(getDeviceWait).mockResolvedValue(waiting)
    const wrapper = await openPage()
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<never>(() => {}))
    void readSettingsOf(7)
    await flushPromises()
    expect(deviceBusy(7)).toBe(true)

    vi.mocked(getDeviceWait).mockResolvedValue({ ...waiting, ended_at: Date.now(), woke_at: Date.now(), reason: 'done' })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain('and was read.')
    expect(deviceBusy(7)).toBe(true)
  })
})
