import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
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
vi.mock('../../api/deviceConfig', () => ({ detectConfigDrift: vi.fn() }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice, updateDevice } from '../../api/devices'
import { detectConfigDrift } from '../../api/deviceConfig'
import { getDeviceCapabilities } from '../../api/typedConfig'
import { notice, dismissNotice } from '../../composables/useNotice'

const device = {
  id: 7,
  ip: '10.0.0.7',
  mac: 'AA',
  type: 'SHSW-1',
  name: 'Plug',
  firmware: '',
  status: 'online',
  last_seen: '',
  settings: '',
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

// ginsys/shelly-manager#614: a failed control or save shows an error panel, never a browser dialog.
describe('DeviceDetailPage shows a failed action as an error panel', () => {
  let alertSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    vi.resetAllMocks()
    alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(detectConfigDrift).mockRejectedValue(new Error('none'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('under the toolbar when a control command fails', async () => {
    vi.mocked(controlDevice).mockRejectedValue(new Error('device is asleep'))
    const wrapper = await openPage()

    await wrapper.get('button[title="Turn On"]').trigger('click')
    await flushPromises()

    const panel = wrapper.get('[data-testid="device-action-error"]')
    expect(panel.text()).toContain('device is asleep')
    expect(panel.text()).toContain('Control device')
    expect(alertSpy).not.toHaveBeenCalled()
  })
})

// ginsys/shelly-manager#648: a failure that arrives after the page was left goes to the app notice.
describe('DeviceDetailPage failures after the page was left', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(detectConfigDrift).mockRejectedValue(new Error('none'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
    dismissNotice()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('shows a control command that fails after the page was left in the notice', async () => {
    let rejectControl: (reason: any) => void = () => {}
    vi.mocked(controlDevice).mockImplementation(
      () =>
        new Promise((_resolve, reject) => {
          rejectControl = reject
        }) as any,
    )
    const wrapper = await openPage()
    await wrapper.get('button[title="Turn On"]').trigger('click')
    await flushPromises() // the command is open
    wrapper.unmount()

    rejectControl(new Error('device is asleep'))
    await flushPromises()

    expect(notice.value?.message).toContain('device is asleep')
    expect(notice.value?.context?.action).toBe('Control device')
  })

  it('shows a save that fails after the page was left in the notice', async () => {
    let rejectSave: (reason: any) => void = () => {}
    vi.mocked(updateDevice).mockImplementation(
      () =>
        new Promise((_resolve, reject) => {
          rejectSave = reject
        }) as any,
    )
    const wrapper = await openPage()
    await wrapper.get('[data-testid="this-device"] input').setValue('Plug in the hall')
    await wrapper.get('[data-testid="this-device"] form').trigger('submit')
    await flushPromises() // the save is open
    wrapper.unmount()

    rejectSave(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(notice.value?.message).toContain('the device changed meanwhile')
    expect(notice.value?.context?.action).toBe('Save device')
  })
})
