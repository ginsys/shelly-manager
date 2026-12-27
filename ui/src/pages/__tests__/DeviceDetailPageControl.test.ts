import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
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
vi.mock('../../api/deviceConfig', () => ({ readDeviceSettings: vi.fn() }))
// The server has no comparison for these tests: they look at other parts of the page.
vi.mock('../../api/configNew', () => ({ getDesiredConfigNew: () => Promise.resolve({}) }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice } from '../../api/devices'
import { getDeviceCapabilities } from '../../api/typedConfig'

const device = {
  id: 7,
  ip: '192.0.2.10',
  mac: 'AABBCCDDEEFF',
  type: 'SHSW-1',
  name: 'Porch Light',
  firmware: '',
  status: 'online',
  last_seen: new Date().toISOString(),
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

describe('DeviceDetailPage control buttons', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true } as never)
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('no meter'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  // ginsys/shelly-manager#1051: the server knows on, off, toggle and reboot.
  it('sends an action the server knows from each button', async () => {
    vi.mocked(controlDevice).mockResolvedValue(undefined as never)
    const wrapper = await openPage()

    for (const [title, action] of [['Turn On', 'on'], ['Turn Off', 'off'], ['Restart', 'reboot']]) {
      await wrapper.get(`button[title="${title}"]`).trigger('click')
      expect(vi.mocked(controlDevice)).toHaveBeenLastCalledWith('7', { action })
    }
    await flushPromises()
  })

  it('shows the server text after an unanswered command and offers no second press', async () => {
    const text =
      'device "Porch Light" (192.0.2.10) did not answer; the command may have been carried out; check the device status before you send it again'
    vi.mocked(controlDevice).mockRejectedValue({
      isAxiosError: true,
      message: 'Request failed with status code 504',
      response: { status: 504, data: { success: false, error: { code: 'DEVICE_UNREACHABLE', message: text } } },
    })
    const wrapper = await openPage()

    await wrapper.get('button[title="Turn On"]').trigger('click')
    await flushPromises()

    expect(vi.mocked(controlDevice)).toHaveBeenCalledTimes(1)
    const panel = wrapper.get('[data-testid="device-action-error"]')
    expect(panel.text()).toContain(text)
    expect(panel.findAll('button').map((b) => b.text())).not.toContainEqual(expect.stringMatching(/retry/i))
    expect(panel.text()).not.toMatch(/try again/i)
  })
})
