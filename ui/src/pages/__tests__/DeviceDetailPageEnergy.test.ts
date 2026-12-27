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
vi.mock('../../api/deviceConfig', () => ({ readDeviceSettings: vi.fn() }))
// The server has no comparison for these tests: they look at other parts of the page.
vi.mock('../../api/configNew', () => ({ getDesiredConfigNew: () => Promise.resolve({}) }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy } from '../../api/devices'
import { getDeviceCapabilities } from '../../api/typedConfig'

// A device that gives no power reading is asked once while its page is open
// (ginsys/shelly-manager#1031), and the card shows what the server sends
// (ginsys/shelly-manager#1041).
const deviceWith = (id: number) => ({
  id,
  ip: `192.0.2.${id}`,
  mac: 'AA',
  type: 'SHSW-1',
  name: 'Garage',
  firmware: '',
  status: 'online',
  last_seen: new Date().toISOString(),
  settings: '{}',
})

const refused = (status: number, code?: string) => ({
  isAxiosError: true,
  response: { status, data: code ? { success: false, error: { code } } : '404 page not found' },
})
const noReading = () => refused(404, 'NOT_FOUND')

let router: ReturnType<typeof createRouter>

async function openPage() {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } } })
  await flushPromises()
  return wrapper
}

const nextPeriod = async () => {
  await vi.advanceTimersByTimeAsync(30_000)
  await flushPromises()
}

const asked = () => vi.mocked(getDeviceEnergy).mock.calls.map((call) => call[0])

describe('DeviceDetailPage energy card', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    vi.mocked(getDevice).mockImplementation(async (id) => deviceWith(Number(id)))
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true } as never)
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('asks a device with no reading once, and again on Refresh', async () => {
    vi.mocked(getDeviceEnergy).mockRejectedValue(noReading())
    const wrapper = await openPage()

    await nextPeriod()
    await nextPeriod()
    expect(asked()).toEqual(['7'])
    expect(wrapper.text()).not.toContain('Energy Metrics')

    await wrapper.findAll('button').find((b) => b.text().trim() === 'Refresh')!.trigger('click')
    await flushPromises()
    expect(asked()).toEqual(['7', '7'])
  })

  it('keeps asking after a 404 that is not the answer of the manager', async () => {
    vi.mocked(getDeviceEnergy).mockRejectedValue(refused(404))
    await openPage()

    await nextPeriod()
    expect(asked()).toEqual(['7', '7'])
  })

  it('asks another device that the page then shows', async () => {
    vi.mocked(getDeviceEnergy).mockRejectedValue(noReading())
    await openPage()

    await router.push('/devices/8')
    await nextPeriod()
    expect(asked()).toEqual(['7', '8'])
  })

  it('keeps asking after any other failure', async () => {
    vi.mocked(getDeviceEnergy).mockRejectedValue(refused(500))
    await openPage()

    await nextPeriod()
    expect(asked()).toEqual(['7', '7'])
  })

  it('shows the returned total and no value the device does not report', async () => {
    vi.mocked(getDeviceEnergy).mockResolvedValue({ power: 25.5, total: 12.345, total_returned: 0.5 } as never)
    const wrapper = await openPage()

    const text = wrapper.text()
    expect(text).toContain('Total Returned')
    expect(text).toContain('0.50 kWh')
    expect(text).not.toContain('Voltage')
    expect(text).not.toContain('Current')
  })
})
