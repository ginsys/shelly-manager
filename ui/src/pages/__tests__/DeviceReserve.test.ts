import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import DevicePage from '../DevicePage.vue'
import api from '@/api/client'
import { getDevice } from '@/api/devices'
import { applyStarted, markUnapplied, unappliedOf } from '@/composables/useUnapplied'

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
  applyStarted(1)(true) // forgets what the test before left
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

  it('shows the hardware address the reservation is for, read only', async () => {
    const page = await open()
    const row = page.findAll('[data-testid="reserve-dialog"] tbody tr')[0]
    expect(row.text()).toBe('Hardware address020000000001')
    expect(row.find('input').exists()).toBe(false)
  })

  // Another device is saved while the apply of this one is still under way.
  it('leaves another device marked that was saved while an apply ran', async () => {
    let answer: (value: never) => void = () => {}
    vi.mocked(api.post).mockImplementation(() => new Promise<never>((resolve) => { answer = resolve }))
    const page = await open()
    await press(page, 'reserve-save')
    markUnapplied(2, 'saved')
    answer(ok({ applied: 'yes', why: '', service: 'running' }))
    await flushPromises()
    expect(unappliedOf(1)).toBeUndefined()
    expect(unappliedOf(2)).toBe('saved')
  })

  it('does not know it either after such a Put into effect with nothing saved from here', async () => {
    now = held({ in_effect: 'unknown' })
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'unknown', why: 'failed', service: 'running' }))
    const page = await open()
    await press(page, 'reserve-apply')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toMatch(/^Not known: .*not confirmed/)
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

  const stops = (applied: 'no' | 'unknown') => vi.mocked(api.post).mockImplementation(async () => {
    now = held({ reservation: values('192.0.2.20'), proposal: null, blocked: 'kea_stopped', in_effect: 'unknown' })
    return ok({ applied, why: 'failed', service: 'stopped' })
  })

  it('says first that DHCP is down when putting it into effect fails, and Try again does only that', async () => {
    stops('no')
    const page = await open()
    await press(page, 'reserve-save')
    expect(page.get('[data-testid="reserve-trouble"]').text()).toMatch(/^DHCP can be down for the whole network/)
    expect(trouble(page)).toContain('network. Start Kea')
    vi.mocked(api.post).mockImplementation(async () => {
      now = held({ reservation: values('192.0.2.20'), proposal: values('192.0.2.20') })
      return ok({ applied: 'yes', why: '', service: 'running' })
    })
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
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'no', why: 'failed', service: 'running' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(now.in_effect).toBe('yes')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toContain('Not yet')
    await press(page, 'reserve-close')
    await press(page, 'reserve')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toContain('Not yet')
  })

  it.each([
    ['answered unknown', () => vi.mocked(api.post).mockResolvedValue(
      ok({ applied: 'unknown', why: 'failed', service: 'running' }))],
    ['not answered', () => vi.mocked(api.post).mockRejectedValue(noAnswer())],
  ])('does not know whether it is in effect after an apply that was %s', async (_, serveApply) => {
    serveApply()
    const page = await open()
    await press(page, 'reserve-save')
    const notKnown = () => {
      expect(page.get('[data-testid="reserve-in-effect"]').text()).toMatch(/^Not known: .*not confirmed/)
    }
    notKnown()
    await press(page, 'reserve-read')
    notKnown()
    await press(page, 'reserve-close')
    await press(page, 'reserve')
    notKnown()
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'yes', why: '', service: 'running' }))
    await press(page, 'reserve-apply')
    expect(page.get('[data-testid="reserve-in-effect"]').text()).toBe('Yes')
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

  it('says first that DHCP can be down, and to wait, after such an apply stopped it', async () => {
    stops('unknown')
    const page = await open()
    await press(page, 'reserve-save')
    expect(trouble(page)).toMatch(/^DHCP can be down for the whole network/)
    expect(trouble(page)).toContain('network. The restart')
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

  const unreadable = () => vi.mocked(api.get).mockRejectedValue(refusal(502, 'ROUTER_READ_FAILED'))

  it('waits for what was sent before the page was left, and sends nothing a second time', async () => {
    let answer: (value: never) => void = () => {}
    vi.mocked(api.put).mockImplementation(() => new Promise<never>((resolve) => { answer = resolve }))
    const first = await open()
    await press(first, 'reserve-save')
    first.unmount()
    const page = await open()
    expect(reads()).toBe(1)
    expect(page.find('[data-testid="reserve-save"]').exists()).toBe(false)
    now = held({ reservation: values('192.0.2.20'), proposal: values('192.0.2.20') })
    answer(ok({ saved: 'yes', why: '', router_text: '', state: now }))
    await flushPromises()
    expect(saves()).toHaveLength(1)
    expect(applies()).toHaveLength(1)
    expect(page.get('[data-testid="reserve-saved"]').text()).toContain('192.0.2.20')
  })

  it('keeps the warning where the next read says nothing about the service', async () => {
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      now = held({ reservation: values('192.0.2.20'), blocked: 'kea_own_file', proposal: null, in_effect: 'unknown' })
      return ok({ applied: 'no', why: 'failed', service: 'stopped' })
    })
    await press(page, 'reserve-save')
    expect(trouble(page)).toContain('can be down')
  })

  it('keeps Try again after a Put into effect that failed, whatever the router then marks', async () => {
    now = held({ in_effect: 'unknown' })
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      now = held()
      return ok({ applied: 'no', why: 'failed', service: 'running' })
    })
    await press(page, 'reserve-apply')
    expect(page.get('[data-testid="reserve-apply"]').text()).toBe('Try again')
  })

  it('does not forget on Read again that it was put into effect', async () => {
    vi.mocked(api.put).mockImplementation(async () => {
      now = held({ reservation: values('192.0.2.20'), proposal: values('192.0.2.20'), in_effect: 'unknown' })
      return ok({ saved: 'yes', why: '', router_text: '', state: now })
    })
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      unreadable()
      return ok({ applied: 'yes', why: '', service: 'running' })
    })
    await press(page, 'reserve-save')
    serve()
    await press(page, 'reserve-read')
    expect(inEffect(page)).toBe('Yes')
    expect(page.find('[data-testid="reserve-apply"]').exists()).toBe(false)
  })

  it.each(['kea_off', 'kea_own_file'])('does not keep a "yes" where the next read says %s', async (blocked) => {
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      now = held({ reservation: values('192.0.2.20'), blocked, proposal: null, in_effect: 'unknown' })
      return ok({ applied: 'yes', why: '', service: 'running' })
    })
    await press(page, 'reserve-save')
    expect(inEffect(page)).not.toContain('Yes')
  })

  it('does not say of a later save without an answer that it was put into effect', async () => {
    const page = await open()
    await press(page, 'reserve-save')
    await page.get('[data-testid="reserve-address"]').setValue('192.0.2.21')
    vi.mocked(api.put).mockRejectedValue(noAnswer())
    unreadable()
    await press(page, 'reserve-save')
    expect(text(page)).toContain(AGAIN)
    expect(text(page)).not.toContain('was put into effect')
  })

  it('takes a newer read over an apply that found DHCP stopped', async () => {
    vi.mocked(api.post).mockResolvedValue(ok({ applied: 'no', why: 'failed', service: 'stopped' }))
    const page = await open()
    await press(page, 'reserve-save')
    expect(trouble(page)).not.toContain('can be down')
  })

  it('keeps the warning when the router cannot be read again', async () => {
    stops('unknown')
    const page = await open()
    await press(page, 'reserve-save')
    unreadable()
    await press(page, 'reserve-read')
    expect(trouble(page)).toContain('can be down')
    expect(text(page)).toContain('Could not read the router')
  })

  it('says that DHCP can be down where the apply says so and the router cannot be read afterwards', async () => {
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      unreadable()
      return ok({ applied: 'no', why: 'failed', service: 'stopped' })
    })
    await press(page, 'reserve-save')
    expect(trouble(page)).toContain('can be down')
  })

  it('says that it was put into effect also where the router cannot be read afterwards', async () => {
    const page = await open()
    vi.mocked(api.post).mockImplementation(async () => {
      unreadable()
      return ok({ applied: 'yes', why: '', service: 'running' })
    })
    await press(page, 'reserve-save')
    expect(text(page)).toContain('Could not read the router')
    expect(text(page)).toContain('was put into effect')
  })

  it.each([
    ['reads differently', held({ in_effect: 'unknown' })],
    ['has DHCP stopped', held({
      reservation: values('192.0.2.20'), blocked: 'kea_stopped', proposal: null, in_effect: 'unknown',
    })],
  ])('does not call it in effect where the read after an apply %s', async (_, after) => {
    vi.mocked(api.post).mockImplementation(async () => {
      now = after
      return ok({ applied: 'yes', why: '', service: 'running' })
    })
    const page = await open()
    await press(page, 'reserve-save')
    expect(inEffect(page)).not.toContain('Yes')
    expect(page.find('[data-testid="reserve-apply"]').exists()).toBe(true)
  })

  it('closes where the server says it has no router', async () => {
    now = state({ configured: false, proposal: null })
    const page = await open()
    expect(page.find('[data-testid="reserve-dialog"]').exists()).toBe(false)
  })

  it('says why the server refused a value', async () => {
    const page = await open()
    vi.mocked(api.put).mockRejectedValue(refusal(400, 'VALIDATION_FAILED', 'the address is not one of the range'))
    await press(page, 'reserve-save')
    expect(text(page)).toContain('Nothing was saved: the address is not one of the range.')
  })

  it('says why Kea takes no settings where nothing is put into effect', async () => {
    now = held({ in_effect: 'unknown' })
    const page = await open()
    vi.mocked(api.post).mockRejectedValue(refusal(409, 'RESERVATION_CHANGED', { blocked: 'kea_off' }))
    await press(page, 'reserve-apply')
    expect(trouble(page)).toContain('Nothing was sent. Kea is switched off on the router')
  })

  it('says that no address is free, and reads again', async () => {
    now = state({ proposal: values('') })
    const page = await open()
    expect(text(page)).toContain('No address of the range is free')
    await press(page, 'reserve-read')
    expect(reads()).toBe(2)
  })

  it('says that Put into effect restarts DHCP too', async () => {
    now = held({ in_effect: 'unknown' })
    const page = await open()
    expect(text(page)).toContain('Put into effect does the same without saving anything')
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
