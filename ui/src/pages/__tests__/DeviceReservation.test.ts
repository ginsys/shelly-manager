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

// ginsys/shelly-manager#1205: the list marks what the router holds at the address and the host name.
describe('the reservation in the device list', () => {
  const RESERVES = 'The router reserves this address'
  const HOLDS = 'The router holds this host name'

  const list = (...items: object[]) => vi.mocked(listDevices).mockResolvedValue({ items } as never)
  const named = (id: number, over = {}) => ({ ...device(id), hostname: `plug-${id}`, ...over })
  const routerHolds = (...rows: unknown[]) => { reservations = { configured: true, reservations: rows } }
  const devices = () => open(DevicesPage, '/devices')

  type Page = Awaited<ReturnType<typeof open>>
  // What one cell shows: its value, the words of its mark, and its second line.
  const shownIn = (page: Page, column: 'ip' | 'hostname') => {
    const td = page.get(`[data-testid="device-${column}"]`)
    const mark = td.find('[role="img"]')
    const line = td.find('.reserved')
    return [td.get('.value').text(), mark.exists() ? mark.attributes('aria-label') : '', line.exists() ? line.text() : '']
  }
  const saysNothingOfTheRouter = (page: Page) => {
    expect(page.find('tbody [role="img"]').exists()).toBe(false)
    expect(page.find('tbody .reserved').exists()).toBe(false)
    expect(page.find('[data-testid="router-legend"]').exists()).toBe(false)
  }

  beforeEach(() => {
    localStorage.clear()
    list(named(1))
  })

  it.each([
    ['the address the device has', {}, [reserved(1)], ['192.0.2.1', RESERVES, '']],
    ['another address', {}, [reserved(1, { ip: '192.0.2.40' })], ['192.0.2.1', '', 'Reserved: 192.0.2.40']],
    ['no reservation', {}, [], ['192.0.2.1', '', '']],
    ['an address that is not known', { ip: '' }, [reserved(1)], ['Not known', '', 'Reserved: 192.0.2.1']],
    ['nothing known', { ip: '' }, [], ['Not known', '', '']],
    ['an address with a port', { ip: '192.0.2.1:8080' }, [reserved(1)], ['192.0.2.1:8080', RESERVES, '']],
    ['a host name as address', { ip: 'plug-1.lan' }, [reserved(1)], ['plug-1.lan', '', 'Reserved: 192.0.2.1']],
  ])('IP: %s', async (_, over, rows, shown) => {
    list(named(1, over))
    routerHolds(...rows)
    expect(shownIn(await devices(), 'ip')).toEqual(shown)
  })

  it.each([
    ['the host name the device has', {}, [reserved(1)], ['plug-1', HOLDS, '']],
    ['the same in another case', {}, [reserved(1, { hostname: 'Plug-1' })], ['plug-1', HOLDS, '']],
    ['another host name', {}, [reserved(1, { hostname: 'old-name' })], ['plug-1', '', 'On the router: old-name']],
    ['no reservation', {}, [], ['plug-1', '', '']],
    ['a reservation without a host name', {}, [reserved(1, { hostname: '' })], ['plug-1', '', '']],
    ['a device without a host name', { hostname: '' }, [reserved(1)], ['-', '', 'On the router: plug-1']],
    ['no host name on either side', { hostname: '' }, [reserved(1, { hostname: '' })], ['-', '', '']],
  ])('Host name: %s', async (_, over, rows, shown) => {
    list(named(1, over))
    routerHolds(...rows)
    expect(shownIn(await devices(), 'hostname')).toEqual(shown)
  })

  it('has the host name between the name and the address, and no column Reservation', async () => {
    routerHolds(reserved(1))
    const page = await devices()
    expect(page.findAll('th[data-column]').slice(0, 3).map((th) => th.attributes('data-column')))
      .toEqual(['name', 'hostname', 'ip'])
    expect(page.text()).not.toContain('Reservation')
    expect(asked()).toBe(1)
  })

  it('says above the list what a mark means', async () => {
    routerHolds()
    const page = await devices()
    expect(page.get('[data-testid="router-legend"]').text())
      .toBe('✓ The router reserves this address, or holds this host name.')
    expect(page.find('[data-testid="router-trouble"]').exists()).toBe(false)
  })

  it('gives each mark its words on hover too', async () => {
    routerHolds(reserved(1))
    const page = await devices()
    expect(page.findAll('tbody [role="img"]').map((mark) => mark.attributes('title'))).toEqual([HOLDS, RESERVES])
  })

  it('shows both columns without marks where no router is set up', async () => {
    reservations = { configured: false, reservations: [] }
    const page = await devices()
    expect(shownIn(page, 'hostname')).toEqual(['plug-1', '', ''])
    expect(shownIn(page, 'ip')).toEqual(['192.0.2.1', '', ''])
    saysNothingOfTheRouter(page)
    expect(page.find('[data-testid="router-trouble"]').exists()).toBe(false)
  })

  it.each([
    ['ROUTER_NO_ANSWER', 'The router does not answer'],
    ['ROUTER_READ_FAILED', 'Could not read the router. See Test under Admin.'],
    ['INTERNAL_ERROR', 'Could not read the reservations.'],
  ])('says it once above the list after %s, and marks no cell', async (code, text) => {
    reservations = code
    const page = await devices()
    expect(page.get('[data-testid="router-trouble"]').text()).toBe(text)
    expect(page.text().split(text)).toHaveLength(2)
    saysNothingOfTheRouter(page)
  })

  it('marks the cells when the router answers after the list', async () => {
    let land: (value: unknown) => void = () => {}
    vi.mocked(api.get).mockImplementation(() => new Promise((resolve) => { land = resolve }) as never)
    const page = await devices()
    expect(shownIn(page, 'ip')).toEqual(['192.0.2.1', '', ''])
    saysNothingOfTheRouter(page)

    land({ data: { success: true, data: { configured: true, reservations: [reserved(1)] } } })
    await flushPromises()
    expect(shownIn(page, 'ip')).toEqual(['192.0.2.1', RESERVES, ''])
    expect(page.find('[data-testid="router-legend"]').exists()).toBe(true)
  })

  it.each([
    ['one that names the column Reservation', { mac: false, reservation: false }],
    ['one that does not name the host name', { mac: false }],
  ])('loads a saved column choice, %s, and shows the host name', async (_, saved) => {
    localStorage.setItem('devices.visibleColumns', JSON.stringify(saved))
    routerHolds(reserved(1))
    const page = await devices()
    expect(page.find('th[data-column="mac"]').exists()).toBe(false)
    expect(page.find('th[data-column="hostname"]').exists()).toBe(true)
    expect(shownIn(page, 'hostname')).toEqual(['plug-1', HOLDS, ''])
  })

  it('sorts by the host name and hides the column', async () => {
    list(named(1, { hostname: 'b-plug' }), named(2, { hostname: 'a-plug' }))
    routerHolds()
    const page = await devices()
    const names = () => page.findAll('[data-testid="device-hostname"] .value').map((v) => v.text())
    expect(names()).toEqual(['b-plug', 'a-plug'])
    await page.get('th[data-column="hostname"]').trigger('click')
    expect(names()).toEqual(['a-plug', 'b-plug'])

    await page.get('[data-testid="toggle-btn"]').trigger('click')
    await page.get('[data-testid="column-hostname"] input').trigger('change')
    expect(page.find('th[data-column="hostname"]').exists()).toBe(false)
    expect(page.find('[data-testid="device-hostname"]').exists()).toBe(false)
  })
})
