import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import DevicePage from '../DevicePage.vue'
import DevicesPage from '../DevicesPage.vue'
import api from '@/api/client'
import { getDevice, listDevices } from '@/api/devices'

vi.mock('@/api/client', () => {
  const client = { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), delete: vi.fn() }
  return { default: client, api: client }
})
vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(() => new Promise(() => {})),
  getDeviceEnergy: vi.fn(() => new Promise(() => {})),
  listDevices: vi.fn(),
  createDevice: vi.fn(),
  updateDevice: vi.fn(),
  deleteDevice: vi.fn(),
  controlDevice: vi.fn(),
  updateDeviceAuth: vi.fn(),
  isAbortError: () => false,
}))

const device = (id: number) => ({
  id, ip: `192.0.2.${id}`, mac: `02000000000${id}`, type: 'SHSW-1', name: `Dev ${id}`,
  firmware: '1.0.0', status: 'online', last_seen: '2026-11-18T20:00:00Z', settings: '{}',
})
const reserved = (id: number, over = {}) =>
  ({ device_id: id, ip: `192.0.2.${id}`, hostname: `plug-${id}`, address_differs: false, hostname_differs: false, ...over })

// What the server answers for the reservations: the data, or the code of its error.
let reservations: { configured: boolean; reservations: unknown[] } | string
const answer = () => vi.mocked(api.get).mockImplementation(async (url: string) => {
  if (url !== '/dhcp/reservations') return new Promise(() => {}) as never
  if (typeof reservations === 'string') {
    throw { response: { status: 502, data: { success: false, error: { code: reservations } } } }
  }
  return { data: { success: true, data: reservations } } as never
})
const asked = () => vi.mocked(api.get).mock.calls.filter(([url]) => url === '/dhcp/reservations').length

const Nothing = defineComponent({ setup: () => () => null })
const NoSearch = defineComponent({ setup: (_, { expose }) => (expose({ read: () => {} }), () => null) })
const RouterLinkStub = defineComponent({
  props: { to: { type: [String, Object], required: true } },
  setup: (_, { slots }) => () => h('span', slots.default?.()),
})

async function open(component: unknown, path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path, component: component as never }],
  })
  router.push(path.replace(':id', '1'))
  await router.isReady()
  const pinia = createPinia()
  setActivePinia(pinia)
  const wrapper = mount(RouterView, {
    global: { plugins: [router, pinia], stubs: { RouterLink: RouterLinkStub, DeviceSearch: NoSearch, FirmwareRow: Nothing } },
  })
  await flushPromises()
  return wrapper
}

// Each line stands in a block of its own.
const words = (cell: { findAll: (s: string) => { text: () => string }[] }) =>
  cell.findAll('div').map((line) => line.text()).join(' | ')

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
  vi.spyOn(console, 'error').mockImplementation(() => {})
  vi.mocked(getDevice).mockResolvedValue(device(1) as never)
  vi.mocked(listDevices).mockResolvedValue({ items: [device(1), device(2)] } as never)
  answer()
})

// ginsys/shelly-manager#1130: a device shows what the router reserves for it.
describe('the reservation on the page of a device', () => {
  const shown = async () => words((await open(DevicePage, '/devices/:id')).get('[data-testid="reservation"]'))

  it.each([
    ['as the device has it', { configured: true, reservations: [reserved(1)] }, '192.0.2.1'],
    ['another address', { configured: true, reservations: [reserved(1, { ip: '192.0.2.40', address_differs: true })] },
      '192.0.2.40 | another address than the device has'],
    ['another host name', { configured: true, reservations: [reserved(1, { hostname_differs: true })] },
      '192.0.2.1 | another host name: plug-1'],
    ['none for this device', { configured: true, reservations: [reserved(2)] }, 'No reservation'],
    ['a router that does not answer', 'ROUTER_NO_ANSWER', 'The router does not answer'],
    ['a router that cannot be read', 'ROUTER_READ_FAILED', 'Could not read the router. See Test under Admin.'],
  ])('%s', async (_, from, text) => {
    reservations = from
    expect(await shown()).toBe(text)
    expect(asked()).toBe(1)
  })

  // A router is optional: without one the page says nothing of it.
  it.each([
    ['no router set up', { configured: false, reservations: [] }],
    ['an error that is not the router\'s', 'INTERNAL_SERVER_ERROR'],
  ])('shows no reservation line and no way to reserve: %s', async (_, from) => {
    reservations = from
    const page = await open(DevicePage, '/devices/:id')
    expect(page.find('[data-testid="reservation"]').exists()).toBe(false)
    expect(page.find('[data-testid="reserve"]').exists()).toBe(false)
    expect(page.text()).not.toMatch(/router|Reservation/i)
  })

  it('shows nothing of a router while it is not known that there is one', async () => {
    vi.mocked(api.get).mockImplementation(() => new Promise(() => {}) as never)
    const page = await open(DevicePage, '/devices/:id')
    expect(page.find('[data-testid="reservation"]').exists()).toBe(false)
    expect(page.text()).not.toContain('Reading the router')
  })

  it('says nothing about a device whose record could not be read', async () => {
    vi.mocked(getDevice).mockRejectedValue(new Error('gone'))
    reservations = { configured: true, reservations: [reserved(1)] }
    expect((await open(DevicePage, '/devices/:id')).get('[data-testid="reservation"]').text()).toBe('-')
  })
})

describe('the reservation in the device list', () => {
  const cells = async () => {
    const wrapper = await open(DevicesPage, '/devices')
    return {
      wrapper,
      head: wrapper.find('[data-column="reservation"]').exists(),
      rows: wrapper.findAll('[data-testid="device-reservation"]').map(words),
    }
  }

  it('has a column that names each reservation, or that there is none', async () => {
    reservations = { configured: true, reservations: [reserved(2, { ip: '192.0.2.40', address_differs: true })] }
    const { head, rows } = await cells()
    expect(head).toBe(true)
    expect(rows).toEqual(['No reservation', '192.0.2.40 | another address than the device has'])
    expect(asked()).toBe(1)
  })

  it('has no column where no router is set up', async () => {
    reservations = { configured: false, reservations: [] }
    const { head, rows, wrapper } = await cells()
    expect(head).toBe(false)
    expect(rows).toEqual([])
    expect(wrapper.text()).not.toContain('Reservation')
  })

  it.each([
    ['ROUTER_NO_ANSWER', 'The router does not answer'],
    ['ROUTER_READ_FAILED', 'Could not read the router. See Test under Admin.'],
  ])('says it once above the list after %s, and never that there is no reservation', async (code, text) => {
    reservations = code
    const { wrapper } = await cells()
    expect(wrapper.get('[data-testid="router-trouble"]').text()).toBe(text)
    expect(wrapper.text().split(text)).toHaveLength(2)
    expect(wrapper.findAll('[data-testid="device-reservation"]').map((cell) => cell.text())).toEqual(['-', '-'])
  })

  // Nothing says then that a router is set up.
  it('has no column, and no word of a router, where the manager gives no answer about it', async () => {
    reservations = 'INTERNAL_ERROR'
    const { wrapper } = await cells()
    expect(wrapper.get('[data-testid="router-trouble"]').text()).toBe('Could not read the reservations.')
    expect(wrapper.find('[data-testid="device-reservation"]').exists()).toBe(false)
    expect(wrapper.find('[data-column="reservation"]').exists()).toBe(false)
  })

  it('has nothing above the list where the router was read', async () => {
    reservations = { configured: true, reservations: [] }
    const { wrapper } = await cells()
    expect(wrapper.find('[data-testid="router-trouble"]').exists()).toBe(false)
  })
})
