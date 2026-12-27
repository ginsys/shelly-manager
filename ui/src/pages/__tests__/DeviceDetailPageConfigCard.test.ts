import { describe, it, expect, beforeEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceDetailPage from '../DevicePage.vue'
import { forgetReads } from './deviceTabs'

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
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn(), getConfigSchema: vi.fn() }))
vi.mock('../../api/configNew', () => ({ getDesiredConfigNew: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy } from '../../api/devices'
import { getStoredDeviceConfig } from '../../api/deviceConfig'
import { getDeviceCapabilities, getConfigSchema } from '../../api/typedConfig'
import { getDesiredConfigNew } from '../../api/configNew'

// ginsys/shelly-manager#756: the Configuration card had two controls for one page, and an empty
// drift status that gave no reason.
const device = {
  id: 7,
  ip: '10.0.0.7',
  mac: 'AA',
  type: 'SHSW-1',
  name: 'Garage',
  firmware: '',
  status: 'online',
  last_seen: new Date().toISOString(),
  settings: '{}',
}

// A link that renders its target and its text, which `stubs: { RouterLink: true }` does not. It is a
// span: the global test setup replaces document.createElement('a') with a mock element.
const link = defineComponent({
  props: { to: { type: String, default: '' } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  },
})

async function openPage() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: link } } })
  await flushPromises()
  return wrapper
}

const answer = (comparison: unknown) => ({ config: {}, sources: {}, comparison }) as never
const read = (differs: number, lines: unknown[]) => ({ read_at: '2026-12-25T09:12:00Z', differs, lines })

describe('DeviceDetailPage Configuration card', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    forgetReads()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockResolvedValue({ online: true } as never)
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('no meter'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
    vi.mocked(getConfigSchema).mockResolvedValue({ properties: {} } as never)
    vi.mocked(getDesiredConfigNew).mockResolvedValue(answer(read(0, [])))
  })

  it('has one way to the settings and one to the history: their tabs', async () => {
    const wrapper = await openPage()

    const links = wrapper.findAll('[data-to]').map((a) => a.attributes('data-to'))
    expect(links).toEqual(['/', '/devices/7', '/devices/7/settings', '/devices/7/history', '/devices/7/settings'])
  })

  it('says why nothing is compared when the device has no desired configuration', async () => {
    const wrapper = await openPage()

    expect(wrapper.get('[data-testid="nothing-set"]').text()).toBe(
      'Nothing is set for this device yet: add a template or set a value on the Settings tab.',
    )
    expect(wrapper.text()).not.toContain('No difference found')
  })

  it('says why the server cannot compare, with its reason', async () => {
    vi.mocked(getDesiredConfigNew).mockResolvedValue(answer({ ...read(0, []), reason: 'the reading cannot be used' }))
    const wrapper = await openPage()

    expect(wrapper.get('[data-testid="head-difference"]').text()).toBe('Difference not known')
    expect(wrapper.get('[data-testid="difference-not-known"]').text()).toBe('the reading cannot be used')
  })

  it('does not let an older comparison that fails replace a newer one', async () => {
    let failOld!: (reason: Error) => void
    const lines = [{ path: 'wifi.ssid', state: 'same', set: 'Home', device: 'Home' }]
    vi.mocked(getDesiredConfigNew).mockImplementation(() => new Promise((_resolve, reject) => { failOld = reject }))
    const wrapper = await openPage()
    const older = failOld

    vi.mocked(getDesiredConfigNew).mockResolvedValue(answer(read(0, lines)))
    const refresh = wrapper.findAll('button').find((b) => b.text().trim() === 'Refresh')!
    await refresh.trigger('click')
    await flushPromises()
    older(new Error('late failure'))
    await flushPromises()

    expect(wrapper.get('[data-testid="head-difference"]').text()).toBe('No difference found')
  })

  it('shows a difference of the comparison', async () => {
    vi.mocked(getDesiredConfigNew).mockResolvedValue(answer(read(1, [
      { path: 'wifi.ssid', state: 'differs', set: 'Old', device: 'New' },
    ])))
    const wrapper = await openPage()

    const card = wrapper.get('[data-testid="settings-card"]').text()
    expect(card).toContain('1 setting differs')
    expect(card).toContain('Wifi › Ssid')
  })
})
