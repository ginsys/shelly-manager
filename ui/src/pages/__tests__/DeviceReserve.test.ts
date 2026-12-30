import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import DevicePage from '../DevicePage.vue'
import api from '@/api/client'
import { getDevice } from '@/api/devices'
import { forgetUnapplied } from '@/composables/useUnapplied'

vi.mock('@/api/client', () => {
  const client = { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), delete: vi.fn() }
  return { default: client, api: client }
})
vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(() => new Promise(() => {})),
  getDeviceEnergy: vi.fn(() => new Promise(() => {})),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  updateDeviceAuth: vi.fn(),
  isAbortError: () => false,
}))

const values = (ip: string, hostname = 'lamp', description = 'Lamp, Hall') => ({ ip, hostname, description })
const state = (over: Record<string, unknown> = {}) => ({
  configured: true, blocked: '', reservation: null, proposal: values('192.0.2.20'), elsewhere: [],
  hostname_unusable: false, device_address: '192.0.2.20', range_start: '192.0.2.10', range_end: '192.0.2.50', ...over,
})
const held = (over: Record<string, unknown> = {}) => state({
  reservation: values('192.0.2.30', 'old-name', 'by hand'), proposal: values('192.0.2.30'),
  in_effect: 'yes', used: 'no', ...over,
})

// What the router holds, as the next read of the device's reservation gives it.
let now: ReturnType<typeof state>
const ok = (data: unknown) => ({ data: { success: true, data } }) as never
const refusal = (status: number, code: string, details?: unknown) =>
  ({ response: { status, data: { success: false, error: { code, message: code, details } } } })
const noAnswer = () => Object.assign(new Error('timeout'), { code: 'ECONNABORTED' })

const serve = () => vi.mocked(api.get).mockImplementation(async (url: string) => {
  if (url === '/dhcp/reservations') {
    const reservations = now.reservation
      ? [{ device_id: 1, ip: '192.0.2.30', hostname: 'old-name', address_differs: false, hostname_differs: false }]
      : []
    return ok({ configured: true, reservations })
  }
  if (url === '/devices/1/reservation') return ok(now)
  return new Promise(() => {}) as never
})
const reads = () => vi.mocked(api.get).mock.calls.filter(([url]) => url === '/devices/1/reservation').length
const saves = () => vi.mocked(api.put).mock.calls
const applies = () => vi.mocked(api.post).mock.calls.filter(([url]) => url === '/dhcp/router/apply')

const Nothing = defineComponent({ setup: () => () => null })
const RouterLinkStub = defineComponent({
  props: { to: { type: [String, Object], required: true } },
  setup: (_, { slots }) => () => h('span', slots.default?.()),
})

async function open() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DevicePage }],
  })
  router.push('/devices/1')
  await router.isReady()
  const pinia = createPinia()
  setActivePinia(pinia)
  const wrapper = mount(RouterView, {
    global: { plugins: [router, pinia], stubs: { RouterLink: RouterLinkStub, FirmwareRow: Nothing } },
  })
  await flushPromises()
  await wrapper.get('[data-testid="reserve"]').trigger('click')
  await flushPromises()
  return wrapper
}

type Page = Awaited<ReturnType<typeof open>>
const text = (page: Page) => page.get('[data-testid="reserve-dialog"]').text()
const address = (page: Page) => (page.get('[data-testid="reserve-address"]').element as HTMLInputElement).value
const press = async (page: Page, id: string) => {
  await page.get(`[data-testid="${id}"]`).trigger('click')
  await flushPromises()
}

const disabled = (page: Page, id: string) => page.get(`[data-testid="${id}"]`).attributes('disabled') !== undefined

const RESTARTS ='Saving restarts the DHCP service of the router for a moment.'
const ALSO = 'also puts into effect what somebody saved there and did not apply yet'
const ASKS = 'takes its new address only when it asks the router again'

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  forgetUnapplied()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
  vi.spyOn(console, 'error').mockImplementation(() => {})
  vi.mocked(getDevice).mockResolvedValue({
    id: 1, ip: '192.0.2.20', mac: '020000000001', type: 'SHSW-1', name: 'Lamp',
    firmware: '1.0.0', status: 'online', last_seen: '2026-11-18T20:00:00Z', settings: '{}',
  } as never)
  now = state()
  serve()
  vi.mocked(api.put).mockImplementation(async () => {
    now = held({ reservation: values('192.0.2.20'), proposal: values('192.0.2.20') })
    return ok({ saved: 'yes', why: '', router_text: '', state: now })
  })
  vi.mocked(api.post).mockResolvedValue(ok({ applied: 'yes', why: '', service: 'running' }))
})

// ginsys/shelly-manager#1134: Reserve an address on the page of a device.
describe('reserving an address', () => {
  it('shows what would be saved and what saving does, and sends nothing before it is confirmed', async () => {
    const page = await open()
    expect(address(page)).toBe('192.0.2.20')
    for (const said of ['lamp', 'Lamp, Hall', RESTARTS, ALSO, ASKS]) expect(text(page)).toContain(said)
    expect(saves()).toHaveLength(0)
    expect(applies()).toHaveLength(0)
  })

  it('saves, puts into effect and shows the three apart', async () => {
    const page = await open()
    await press(page, 'reserve-save')
    expect(saves()[0].slice(0, 2)).toEqual(['/devices/1/reservation', { shown: null, wanted: values('192.0.2.20') }])
    expect(applies()).toHaveLength(1)
    expect(page.get('[data-testid="reserve-saved"]').text()).toContain('192.0.2.20')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toContain('Yes')
    expect(page.get('[data-testid="reserve-used"]').text()).toContain('Not yet')
  })

  // The router marks nothing until the device asks it again.
  it('offers nothing more to put into effect right after an apply that answered yes', async () => {
    vi.mocked(api.put).mockImplementation(async () => {
      now = held({ reservation: values('192.0.2.20'), proposal: values('192.0.2.20'), in_effect: 'unknown' })
      return ok({ saved: 'yes', why: '', router_text: '', state: now })
    })
    const page = await open()
    await press(page, 'reserve-save')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toBe('Yes')
    expect(page.find('[data-testid="reserve-apply"]').exists()).toBe(false)
  })

  it('shows old and new of a reservation that exists, marks what differs and waits', async () => {
    now = held()
    const page = await open()
    const rows = page.findAll('[data-testid="reserve-change"]').map((row) => row.text())
    expect(rows).toHaveLength(2)
    expect(rows.join(' ')).toContain('old-name')
    expect(rows.join(' ')).toContain('by hand')
    expect(saves()).toHaveLength(0)
    await press(page, 'reserve-save')
    expect(saves()[0][1]).toEqual({ shown: values('192.0.2.30', 'old-name', 'by hand'), wanted: values('192.0.2.30') })
  })

  it('offers the next free address when the proposed one was taken, and saves nothing by itself', async () => {
    const page = await open()
    vi.mocked(api.put).mockRejectedValue(refusal(409, 'RESERVATION_CHANGED', state({ proposal: values('192.0.2.21') })))
    await press(page, 'reserve-save')
    expect(address(page)).toBe('192.0.2.21')
    expect(text(page)).toContain('Nothing was saved')
    expect(saves()).toHaveLength(1)
    expect(applies()).toHaveLength(0)
  })

  it('says first that DHCP is down when putting it into effect fails, and Try again does only that', async () => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'no', why: 'failed', service: 'stopped' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(page.get('[data-testid="reserve-trouble"]').text()).toMatch(/^DHCP can be down for the whole network/)
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'yes', why: '', service: 'running' }))
    await press(page, 'reserve-apply')
    expect(applies()).toHaveLength(2)
    expect(saves()).toHaveLength(1)
    expect(page.find('[data-testid="reserve-trouble"]').exists()).toBe(false)
  })

  it.each([
    ['key_refused', 'refuses the key'],
    ['no_right', 'may not restart'],
    ['failed', 'failed'],
  ])('says why nothing was put into effect: %s', async (why, said) => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'no', why, service: 'running' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(page.get('[data-testid="reserve-trouble"]').text()).toContain(said)
  })

  it('says saved and not in effect until an apply answered yes, whatever the router marks', async () => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'unknown', why: 'failed', service: 'running' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(now.in_effect).toBe('yes')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toContain('Not yet')
    await press(page, 'reserve-close')
    await press(page, 'reserve')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toContain('Not yet')
  })

  it('reads the router, and sends nothing again, after no answer to a save', async () => {
    const page = await open()
    vi.mocked(api.put).mockRejectedValue(noAnswer())
    await press(page, 'reserve-save')
    expect(reads()).toBe(2)
    expect(saves()).toHaveLength(1)
    expect(applies()).toHaveLength(0)
    expect(text(page)).toContain('No answer')
  })

  it('reads the router before it offers Try again, after no answer to putting into effect', async () => {
    let read: number | undefined
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => { read = reads(); throw noAnswer() })
    await press(page, 'reserve-save')
    expect(reads()).toBeGreaterThan(read as number)
    expect(applies()).toHaveLength(1)
    expect(disabled(page, 'reserve-apply')).toBe(true)
    await press(page, 'reserve-read')
    expect(disabled(page, 'reserve-apply')).toBe(false)
  })

  const inEffect = (page: Page) => page.get('[data-testid="reserve-in-effect"]').text()
  const trouble = (page: Page) => page.get('[data-testid="reserve-trouble"]').text()
  const AGAIN = 'Read the router again before you save a second time'

  it.each([
    ['answered unknown', () => vi.mocked(api.put).mockResolvedValue(
      ok({ saved: 'unknown', why: 'failed', router_text: '', state: held() }))],
    ['not answered', () => vi.mocked(api.put).mockRejectedValue(noAnswer())],
  ])('does not claim a save that was %s, and says to read again first', async (_, serveSave) => {
    now = held()
    const page = await open()
    serveSave()
    await press(page, 'reserve-save')
    expect(text(page)).toContain(AGAIN)
    expect(inEffect(page)).toContain('a save was sent')
    expect(inEffect(page)).not.toContain('Yes')
    expect(disabled(page, 'reserve-save')).toBe(true)
    expect(disabled(page, 'reserve-apply')).toBe(true)
    const before = reads()
    await press(page, 'reserve-read')
    expect(reads()).toBe(before + 1)
    expect(saves()).toHaveLength(1)
    expect(text(page)).not.toContain(AGAIN)
    expect(page.find('[data-testid="reserve-read"]').exists()).toBe(false)
    expect(inEffect(page)).not.toContain('Yes')
  })

  it.each([
    ['running', 'can still be under way'],
    ['unknown', 'could not be read'],
  ])('says after an apply nobody can vouch for, with DHCP %s: %s', async (service, said) => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'unknown', why: 'failed', service }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(trouble(page)).toContain('can still be under way')
    expect(trouble(page)).toContain(said)
    expect(trouble(page)).not.toContain('can be down')
    expect(disabled(page, 'reserve-apply')).toBe(true)
  })

  it('says first that DHCP does not run now, and to wait, after such an apply stopped it', async () => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'unknown', why: 'failed', service: 'stopped' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(trouble(page)).toMatch(/^DHCP does not run on the router now/)
    expect(trouble(page)).toContain('wait')
    const before = reads()
    await press(page, 'reserve-read')
    expect(reads()).toBe(before + 1)
    expect(applies()).toHaveLength(1)
    expect(page.get('[data-testid="reserve-apply"]').text()).toBe('Try again')
  })

  it('waits for the router longer than the server does', async () => {
    const page = await open()
    await press(page, 'reserve-save')
    const read = vi.mocked(api.get).mock.calls.find(([url]) => url === '/devices/1/reservation')
    expect(read?.[1]?.timeout).toBeGreaterThan(10000)
    expect((saves()[0][2] as { timeout: number }).timeout).toBeGreaterThan(30000)
    expect((applies()[0][2] as { timeout: number }).timeout).toBeGreaterThan(80000)
  })

  it('shows what the router says when it turns the values down', async () => {
    vi.mocked(api.put).mockResolvedValue(ok({ saved: 'no', why: 'refused', router_text: 'Duplicate entry', state: state() }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(text(page)).toContain('Duplicate entry')
    expect(applies()).toHaveLength(0)
  })

  it.each([
    ['kea_stopped with a reservation', held({ blocked: 'kea_stopped', proposal: null }), true],
    ['kea_stopped without one', state({ blocked: 'kea_stopped', proposal: null }), false],
    ['kea_off', held({ blocked: 'kea_off', proposal: null, in_effect: 'unknown' }), false],
    ['kea_own_file', held({ blocked: 'kea_own_file', proposal: null, in_effect: 'unknown' }), false],
    ['a reservation the router does not say is in effect', held({ in_effect: 'unknown' }), true],
    ['nothing of ours saved', state(), false],
  ])('offers to put into effect after %s: %s', async (_name, from, offered) => {
    now = from
    const page = await open()
    expect(page.find('[data-testid="reserve-apply"]').exists()).toBe(offered)
    expect(page.find('[data-testid="reserve-save"]').exists()).toBe(from.blocked === '')
  })
})
