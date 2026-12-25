import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceDetailPage from '../DeviceDetailPage.vue'

vi.mock('../../api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: () => false,
  updateDeviceAuth: vi.fn(),
}))
vi.mock('../../api/deviceConfig', () => ({ detectConfigDrift: vi.fn(), readDeviceSettings: vi.fn() }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy } from '../../api/devices'
import { detectConfigDrift, readDeviceSettings } from '../../api/deviceConfig'
import { getDeviceCapabilities } from '../../api/typedConfig'

const device = {
  id: 7,
  ip: '10.0.0.7',
  mac: 'AA',
  type: 'SHSW-1',
  name: 'Plug',
  firmware: '',
  status: 'online',
  last_seen: '',
  settings: '{}',
}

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

const failed = (status: number, details?: string) => ({
  response: { status, data: { success: false, error: { code: 'X', message: 'x', details } } },
})

const could = 'The settings could not be read'

describe('DeviceDetailPage "Read settings from device"', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(detectConfigDrift).mockResolvedValue({ hasDrift: false })
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  it('reads once while a read runs, says so, and then re-reads the device and its drift', async () => {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    const wrapper = await openPage()
    const button = wrapper.get('[data-testid="read-settings"]')

    await button.trigger('click')
    await button.trigger('click')
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledTimes(1)
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledWith(7)
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Reading the settings from the device…')

    finish()
    await flushPromises()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Settings were read from the device.')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(2)
    expect(vi.mocked(detectConfigDrift)).toHaveBeenCalledTimes(2)
  })

  it.each([
    ['a login is needed', failed(502, 'login_needed'),
      `${could}: a login is needed. Enter it in the Device Login card below.`],
    ['the configured login is refused', failed(502, 'login_refused'),
      `${could}: the login was refused. Enter this device's own login in the Device Login card below.`],
    ['the saved login is refused', failed(502, 'stored_login_refused'),
      `${could}: the saved login was refused. Change it in the Device Login card below.`],
    ['no answer', failed(504, 'no_answer'), `${could}: no answer.`],
    ['any other failure', failed(500, 'read_failed'), `${could}.`],
    ['a failure without a reason', new Error('network'), `${could}.`],
    ['another device or no MAC', failed(409, 'read_failed'),
      `${could}: this record has no MAC address, or another device answers at its address. ` +
      'If this device is still on the network, "Search for devices" on the Devices page corrects the record.'],
    ['the request deadline passed', failed(408),
      'Reading the settings took too long. It can still finish. Press the button again to check.'],
  ])('says why: %s', async (_name, failure, sentence) => {
    vi.mocked(readDeviceSettings).mockRejectedValue(failure)
    const wrapper = await openPage()

    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe(sentence)
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(1)
    expect(vi.mocked(detectConfigDrift)).toHaveBeenCalledTimes(1)
  })
})
