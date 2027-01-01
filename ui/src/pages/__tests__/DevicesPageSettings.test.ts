import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import DevicesPage from '../DevicesPage.vue'
import { useDevicesStore } from '@/stores/devices'
import { listDevices, createDevice, updateDevice, deleteDevice, controlDevice } from '@/api/devices'
import api from '@/api/client'
import type { Device } from '@/api/types'

vi.mock('@/api/client', () => {
  const client = { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), delete: vi.fn() }
  return { default: client, api: client }
})

vi.mock('@/api/devices', () => ({
  listDevices: vi.fn(),
  createDevice: vi.fn(),
  updateDevice: vi.fn(),
  deleteDevice: vi.fn(),
  controlDevice: vi.fn(),
  isAbortError: () => false
}))

const SAVED = '{"mqtt":{"enable":true}}'

// Device n is named "Dev 0n", so the name order is the id order.
function device(id: number, over: Partial<Device> = {}): Device {
  return {
    id,
    name: `Dev ${String(id).padStart(2, '0')}`,
    ip: `10.0.0.${id}`,
    mac: `AABBCCDDEE${String(id).padStart(2, '0')}`,
    type: 'SHSW-1',
    firmware: '1.0.0',
    status: 'online',
    last_seen: '2026-11-18T20:00:00Z',
    desired_config: SAVED,
    config_applied: true,
    ...over
  }
}

// `count` devices; the ids in `unsent` have saved settings that were not sent.
const fleet = (count: number, unsent: number[] = []) =>
  Array.from({ length: count }, (_, i) => device(i + 1, { config_applied: !unsent.includes(i + 1) }))

const answer = (items: Device[]) => ({ items, meta: undefined }) as any

// A reading made `minutes` ago with `differs` settings that differ.
const check = (differs: number, minutes = 10) => ({
  read_at: new Date(Date.now() - minutes * 60_000).toISOString(),
  differs
})

const Nothing = defineComponent({ setup: () => () => null })
// The page asks the search component to read again on a refresh.
const NoSearch = defineComponent({ setup: (_, { expose }) => (expose({ read: () => {} }), () => null) })
// The global test setup replaces `createElement('a')`, so the link is a span that keeps its target.
const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  }
})

function memoryStorage(entries: Record<string, string> = {}) {
  const data = new Map(Object.entries(entries))
  return {
    getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
    setItem: (k: string, v: string) => void data.set(k, String(v)),
    removeItem: (k: string) => void data.delete(k),
    clear: () => data.clear()
  }
}

let mounted: VueWrapper | null = null
let host: HTMLElement | null = null

// `append`, not `appendChild`: the global test setup mocks the latter.
async function mountPage(items: Device[], stubs: Record<string, unknown> = { DeviceSearch: NoSearch }) {
  vi.mocked(listDevices).mockResolvedValue(answer(items))
  host = document.createElement('div')
  document.body.append(host)
  mounted = mount(DevicesPage, {
    attachTo: host,
    global: { stubs: { BulkOperationsDialog: Nothing, RouterLink: RouterLinkStub, ...stubs } }
  })
  await flushPromises()
  return mounted
}

const rows = (w: VueWrapper) => w.findAll('[data-testid="device-row"]')
const names = (w: VueWrapper) => w.findAll('[data-testid="device-link"]').map((l) => l.text())
const cells = (w: VueWrapper) => w.findAll('[data-testid="device-settings"]')
const driftedToggle = (w: VueWrapper) => w.get('[data-testid="drifted-toggle"]')
const line = (w: VueWrapper) => w.find('[data-testid="unsent-banner"]')
const toggle = (w: VueWrapper) => w.get('[data-testid="unsent-toggle"]')
const pageText = (w: VueWrapper) => w.get('[data-testid="pagination"]').text().replace(/\s+/g, ' ')
const header = (w: VueWrapper, column: string) => w.get(`th[data-column="${column}"]`)

async function refresh(w: VueWrapper, items: Device[]) {
  vi.mocked(listDevices).mockResolvedValue(answer(items))
  await w.get('[data-testid="refresh-btn"]').trigger('click')
  await flushPromises()
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  vi.stubGlobal('localStorage', memoryStorage())
})

afterEach(() => {
  mounted?.unmount()
  mounted = null
  host?.remove()
  host = null
  vi.unstubAllGlobals()
})

describe('Devices page: the Saved settings column', () => {
  it('asks for the whole list', async () => {
    await mountPage(fleet(2))

    expect(listDevices).toHaveBeenCalledWith({ all: true })
  })

  it('says how each device stands, each with what the words mean', async () => {
    const w = await mountPage([
      device(1),
      device(2, { config_applied: false }),
      device(3, { config_applied: false, desired_config: '' }),
      device(4, { settings_check: check(0) }),
      device(5, { settings_check: check(2) })
    ])

    expect(header(w, 'settings').text()).toBe('Saved settings')
    expect(cells(w).map((c) => c.text())).toEqual([
      'Sent to device, not checked since',
      'Not sent yet',
      'None',
      'In sync, checked 10 minutes ago',
      'Drifted, 2 settings, checked 10 minutes ago'
    ])
    const titles = cells(w).map((c) => c.find('[title]').attributes('title'))
    expect(titles.slice(0, 3)).toEqual([
      'The last send was confirmed. The device has not been read since.',
      'No send of the saved settings is confirmed.',
      'Shelly Manager has no saved settings for this device: there is nothing to send.'
    ])
    expect(titles[3]).toContain('the reading agreed with the saved settings.')
    expect(titles[4]).toContain('The Settings tab shows where.')
  })

  it('links a drifted device to its Settings tab, and no other', async () => {
    const w = await mountPage([device(1, { settings_check: check(0) }), device(2, { settings_check: check(1) })])

    expect(cells(w)[0].find('[data-to]').exists()).toBe(false)
    expect(cells(w)[1].get('[data-to]').attributes('data-to')).toBe('/devices/2/settings')
  })

  // GET /discover reads the state of the last search; only a POST starts one.
  it('contacts no device when it opens: it reads the list, the passwords to enter, the last search and the reservations', async () => {
    vi.mocked(api.get).mockResolvedValue({ data: { success: true, data: { status: 'never', networks: [], configured_networks: [], problems: [] } } })

    await mountPage([device(1, { settings_check: check(1) }), device(2)], {})

    expect(listDevices).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.get).mock.calls.map((call) => call[0])).toEqual(['/passwords-to-enter', '/discover', '/dhcp/reservations'])
    for (const call of [createDevice, updateDevice, deleteDevice, controlDevice]) expect(call).not.toHaveBeenCalled()
    for (const method of [api.post, api.put, api.patch, api.delete]) expect(method).not.toHaveBeenCalled()
  })

  it('names the column under Columns as its header does', async () => {
    const w = await mountPage(fleet(1))

    await w.get('[data-testid="toggle-btn"]').trigger('click')

    expect(w.get('[data-testid="column-settings"]').text()).toBe('Saved settings')
  })

  it.each(['', '  ', 'null', '{}'])('counts no device whose saved settings are %j', async (desired) => {
    const w = await mountPage([device(1, { config_applied: false, desired_config: desired })])

    expect(cells(w)[0].text()).toBe('None')
    expect(line(w).exists()).toBe(false)
  })

  it('counts saved settings it cannot read, which the server shows as a mask', async () => {
    const w = await mountPage([device(1, { config_applied: false, desired_config: '********' })])

    expect(cells(w)[0].text()).toBe('Not sent yet')
  })

  it('shows the column in a browser that stored its column choices before', async () => {
    vi.stubGlobal('localStorage', memoryStorage({
      'devices.visibleColumns': JSON.stringify({ select: true, name: true, ip: false })
    }))

    const w = await mountPage(fleet(1))

    expect(header(w, 'settings').exists()).toBe(true)
    expect(w.find('th[data-column="ip"]').exists()).toBe(false)
  })
})

describe('Devices page: the link to the settings that differ', () => {
  const link = (w: VueWrapper) => w.find('[data-to="/devices/differences"]')

  it.each([
    ['a drifted device', { settings_check: check(2) }],
    ['a device that waits for a send', { config_applied: false }]
  ])('is there with %s', async (_, over) => {
    const w = await mountPage([device(1, over), device(2, { settings_check: check(0) })])

    expect(link(w).text()).toBe('Show which settings differ')
  })

  it('is not there when no device is drifted or waits for a send', async () => {
    const failed = { at: new Date().toISOString(), reason: 'no_answer' as const }
    const w = await mountPage([device(1, { settings_check: check(0), check_failed: failed })])

    expect(w.find('[data-testid="unsent-banner"]').exists()).toBe(true)
    expect(link(w).exists()).toBe(false)
  })
})

describe('Devices page: the devices that still need their settings sent', () => {
  it('says nothing when no device waits', async () => {
    const w = await mountPage(fleet(3))

    expect(line(w).exists()).toBe(false)
  })

  it('counts and shows the devices of every page', async () => {
    const w = await mountPage(fleet(30, [3, 28]))

    expect(line(w).text()).toContain('2 not sent yet')
    expect(toggle(w).text()).toBe('Show only these')

    await toggle(w).trigger('click')

    expect(names(w)).toEqual(['Dev 03', 'Dev 28'])
  })

  it('speaks of one device in the singular', async () => {
    const w = await mountPage(fleet(30, [28]))

    expect(line(w).text()).toContain('1 not sent yet')
    expect(toggle(w).text()).toBe('Show only this one')
    expect(w.find('[data-testid="drifted-toggle"]').exists()).toBe(false)
  })

  it('counts and shows the drifted devices, and leaves out a row that was not checked', async () => {
    const reason = 'Nothing set here can be compared with a reading.'
    const w = await mountPage([
      device(1, { settings_check: check(1) }),
      device(2, { settings_check: { ...check(0), reason } }),
      device(3, { settings_check: check(0) }),
      device(4, { config_applied: false, settings_check: check(3) })
    ])

    expect(line(w).text()).toContain('1 drifted')
    expect(line(w).text()).toContain('1 not sent yet')
    expect(driftedToggle(w).text()).toBe('Show only this one')
    // The two buttons show the same words, so each names its group for a screen reader.
    expect(driftedToggle(w).attributes('aria-label')).toBe('Show only this one: drifted')
    expect(toggle(w).attributes('aria-label')).toBe('Show only this one: not sent yet')

    await driftedToggle(w).trigger('click')
    expect(names(w)).toEqual(['Dev 01'])
    expect(driftedToggle(w).text()).toBe('Show all devices')
    expect(driftedToggle(w).attributes('aria-label')).toBeUndefined()
    expect(toggle(w).text()).toBe('Show only this one')

    // From one filter straight to the other.
    await toggle(w).trigger('click')
    expect(names(w)).toEqual(['Dev 04'])
    expect(driftedToggle(w).text()).toBe('Show only this one')
  })

  it('ends the drifted view when no device is drifted any more', async () => {
    const w = await mountPage([device(1, { settings_check: check(1) }), device(2)])
    await driftedToggle(w).trigger('click')

    // A device that waits for a send does not hold the drifted view open.
    await refresh(w, [device(1), device(2, { config_applied: false })])

    expect(rows(w)).toHaveLength(2)
    expect(w.find('[data-testid="drifted-toggle"]').exists()).toBe(false)
  })

  it('says that the filter is on, keeps the focus on its button, and goes back', async () => {
    const w = await mountPage(fleet(3, [2]))
    const button = toggle(w).element as HTMLButtonElement
    button.focus()
    expect(w.get('[data-testid="unsent-state"]').text()).toBe('')

    await toggle(w).trigger('click')

    expect(toggle(w).element).toBe(button)
    expect(document.activeElement).toBe(button)
    expect(toggle(w).text()).toBe('Show all devices')
    expect(w.get('[data-testid="unsent-state"]').attributes('role')).toBe('status')
    expect(w.get('[data-testid="unsent-state"]').text()).toBe('Only these are shown.')

    await toggle(w).trigger('click')

    expect(rows(w)).toHaveLength(3)
    expect(toggle(w).text()).toBe('Show only this one')
  })

  it('shows every device it counts, so a press clears the search', async () => {
    const w = await mountPage(fleet(30, [3, 28]))
    const search = w.get('[data-testid="device-search"]')
    await search.setValue('Dev 03')

    await toggle(w).trigger('click')

    expect((search.element as HTMLInputElement).value).toBe('')
    expect(names(w)).toEqual(['Dev 03', 'Dev 28'])

    // A search inside the view narrows it. "Show all devices" clears it again.
    await search.setValue('Dev 28')
    expect(names(w)).toEqual(['Dev 28'])
    await toggle(w).trigger('click')
    expect((search.element as HTMLInputElement).value).toBe('')
    expect(rows(w)).toHaveLength(25)
  })

  it('links "Not sent yet" to the Settings tab in the filtered view only', async () => {
    const w = await mountPage(fleet(3, [2]))
    expect(cells(w)[1].find('[data-to]').exists()).toBe(false)

    await toggle(w).trigger('click')

    expect(cells(w)[0].get('[data-to]').attributes('data-to')).toBe('/devices/2/settings')
    expect(cells(w)[0].text()).toBe('Not sent yet')
  })

  it('pages the filtered devices like the whole list', async () => {
    const w = await mountPage(fleet(30, fleet(27).map((d) => d.id)))
    await w.get('[data-testid="next-page"]').trigger('click')
    expect(pageText(w)).toContain('Page 2 / 2')

    await toggle(w).trigger('click')

    expect(pageText(w)).toContain('Page 1 / 2')
    expect(rows(w)).toHaveLength(25)
    await w.get('[data-testid="next-page"]').trigger('click')
    expect(names(w)).toEqual(['Dev 26', 'Dev 27'])
  })

  it('drops a device that was sent, and ends by itself when none is left', async () => {
    const w = await mountPage(fleet(4, [2, 3]))
    await toggle(w).trigger('click')

    await refresh(w, fleet(4, [3]))
    expect(names(w)).toEqual(['Dev 03'])

    // A search that is typed stays when the view ends by itself.
    const search = w.get('[data-testid="device-search"]')
    await search.setValue('Dev 0')
    await refresh(w, fleet(4))
    expect(line(w).exists()).toBe(false)
    expect((search.element as HTMLInputElement).value).toBe('Dev 0')
    expect(rows(w)).toHaveLength(4)

    // Off for good: a device that waits again does not switch the filter on.
    await refresh(w, fleet(4, [1]))
    expect(rows(w)).toHaveLength(4)
  })

  it('shows no number when the list could not be read', async () => {
    const w = await mountPage(fleet(3, [2]))
    expect(line(w).exists()).toBe(true)
    vi.mocked(listDevices).mockRejectedValue(new Error('boom'))

    await w.get('[data-testid="refresh-btn"]').trigger('click')
    await flushPromises()

    expect(w.text()).toContain('Failed to Load Devices')
    expect(line(w).exists()).toBe(false)
  })
})

// A check made `minutes` ago that could not read the device.
const failed = (reason: string = 'no_answer', minutes = 5) => ({
  at: new Date(Date.now() - minutes * 60_000).toISOString(),
  reason: reason as never
})

const failedToggle = (w: VueWrapper) => w.get('[data-testid="failed-toggle"]')

describe('Devices page: the devices that the last check could not read', () => {
  it('says why in place of good news, each with what it means', async () => {
    const w = await mountPage([
      device(1, { settings_check: check(0), check_failed: failed() }),
      device(2, { check_failed: failed('login_needed') }),
      device(3, { settings_check: check(0, 2 * 1440), check_failed: failed('login_refused') }),
      device(4, { settings_check: { ...check(0), reason: 'Nothing to compare.' }, check_failed: failed('stored_login_refused') }),
      device(5, { check_failed: failed('read_failed') })
    ])

    expect(cells(w).map((c) => c.text())).toEqual([
      'No answer, checked 5 minutes ago',
      'Login needed, checked 5 minutes ago',
      'Login refused, checked 5 minutes ago',
      'Saved login refused, checked 5 minutes ago',
      'Could not be read, checked 5 minutes ago'
    ])
    const titles = cells(w).map((c) => c.find('[title]').attributes('title'))
    expect(titles[0]).toContain(': the device did not answer the check.')
    expect(titles[1]).toContain('Search for devices again with its password.')
    expect(titles[2]).toContain('the device refused the login Shelly Manager tried.')
    expect(titles[3]).toContain("Change it on the device's page.")
    expect(titles[4]).toContain("Open the device and read its settings.")
    expect(line(w).text()).toContain('5 could not be checked')
  })

  // A difference stays shown: the failure is added behind it, and the device keeps its count.
  it('keeps a drifted and a not sent device in both counts and both filters', async () => {
    const w = await mountPage([
      device(1, { settings_check: check(2, 3 * 1440), check_failed: failed() }),
      device(2, { config_applied: false, check_failed: failed() }),
      device(3, { desired_config: '', check_failed: failed() }),
      device(4)
    ])

    expect(cells(w).map((c) => c.text()).slice(0, 3)).toEqual([
      'Drifted, 2 settings, checked 3 days ago; no answer 5 minutes ago',
      'Not sent yet; no answer 5 minutes ago',
      'None; no answer 5 minutes ago'
    ])
    expect(cells(w)[0].find('[title]').attributes('title')).toContain('did not answer the check.')
    expect(line(w).text()).toContain('1 not sent yet')
    expect(line(w).text()).toContain('1 drifted')
    expect(line(w).text()).toContain('3 could not be checked')

    await driftedToggle(w).trigger('click')
    expect(names(w)).toEqual(['Dev 01'])
    await toggle(w).trigger('click')
    expect(names(w)).toEqual(['Dev 02'])
    await failedToggle(w).trigger('click')
    expect(names(w)).toEqual(['Dev 01', 'Dev 02', 'Dev 03'])

    await refresh(w, [device(1), device(2)])
    expect(rows(w)).toHaveLength(2)
    expect(w.find('[data-testid="failed-toggle"]').exists()).toBe(false)
  })

  it('sorts a failed check right after the drifted devices', async () => {
    const w = await mountPage([
      device(1),
      device(2, { settings_check: check(0), check_failed: failed() }),
      device(3, { settings_check: check(1) }),
      device(4, { config_applied: false })
    ])

    await header(w, 'settings').get('button').trigger('click')

    expect(names(w)).toEqual(['Dev 04', 'Dev 03', 'Dev 02', 'Dev 01'])
  })
})

describe('Devices page: search, sort and pages over the whole list', () => {
  it('finds a device of the second page, from the first page', async () => {
    const w = await mountPage(fleet(30))
    await w.get('[data-testid="next-page"]').trigger('click')

    await w.get('[data-testid="device-search"]').setValue('Dev 28')

    expect(names(w)).toEqual(['Dev 28'])
    expect(pageText(w)).toContain('Page 1 / 1')
  })

  it('sorts all devices before it cuts the page', async () => {
    const w = await mountPage(fleet(30))

    await header(w, 'name').get('button').trigger('click')
    await header(w, 'name').get('button').trigger('click')

    expect(names(w)[0]).toBe('Dev 30')
  })

  it('sends no request for another page or page size, and remembers the size', async () => {
    const w = await mountPage(fleet(30))
    vi.mocked(listDevices).mockClear()

    await w.get('[data-testid="next-page"]').trigger('click')
    expect(names(w)[0]).toBe('Dev 26')

    await w.get('[data-testid="page-size-select"]').setValue('10')
    await flushPromises()

    expect(names(w)[0]).toBe('Dev 01')
    expect(rows(w)).toHaveLength(10)
    expect(localStorage.getItem('devices.pageSize')).toBe('10')
    expect(listDevices).not.toHaveBeenCalled()
  })

  it('never stays past the last page after a load', async () => {
    const w = await mountPage(fleet(30))
    await w.get('[data-testid="next-page"]').trigger('click')

    await refresh(w, fleet(3))

    expect(pageText(w)).toContain('Page 1 / 1')
    expect(rows(w)).toHaveLength(3)
  })

  it('ticks the rows shown with the header checkbox, not the whole list', async () => {
    const w = await mountPage(fleet(30))

    await w.get('[data-testid="select-all-devices"]').setValue(true)

    expect(useDevicesStore().selectedCount).toBe(25)
  })
})

describe('Devices page: sortable headers', () => {
  it('shows the direction of the sorted column, also to a screen reader', async () => {
    const w = await mountPage(fleet(2))
    const name = () => header(w, 'name')
    expect(name().attributes('aria-sort')).toBeUndefined()
    expect(name().find('.sort').exists()).toBe(false)

    await name().get('button').trigger('click')
    expect(name().attributes('aria-sort')).toBe('ascending')
    expect(name().get('.sort').text()).toBe('▲')
    expect(header(w, 'ip').attributes('aria-sort')).toBeUndefined()

    await name().get('button').trigger('click')
    expect(name().attributes('aria-sort')).toBe('descending')
    expect(name().get('.sort').text()).toBe('▼')
  })

  it('has a button in each sortable header, so a keyboard reaches it', async () => {
    const w = await mountPage(fleet(2))

    const withButton = w.findAll('th[data-column]').filter((th) => th.find('button').exists())
    expect(withButton.map((th) => th.attributes('data-column'))).toEqual(
      ['name', 'hostname', 'ip', 'mac', 'type', 'status', 'settings', 'last_seen']
    )
    expect(withButton.every((th) => th.get('button').attributes('type') === 'button')).toBe(true)
  })

  it('sorts by saved settings: what waits first, "None" last', async () => {
    const w = await mountPage([
      device(1, { settings_check: check(0) }),
      device(2, { desired_config: '{}' }),
      device(3, { config_applied: false }),
      device(4),
      device(5, { settings_check: check(1) })
    ])

    await header(w, 'settings').get('button').trigger('click')
    expect(names(w)).toEqual(['Dev 03', 'Dev 05', 'Dev 04', 'Dev 01', 'Dev 02'])

    await header(w, 'settings').get('button').trigger('click')
    expect(names(w)).toEqual(['Dev 02', 'Dev 01', 'Dev 04', 'Dev 05', 'Dev 03'])
  })

  it('sorts by the status word it shows', async () => {
    const w = await mountPage([
      device(1, { last_seen: '2026-01-01T00:00:00Z' }),
      device(2, { status: 'offline' }),
      device(3, { last_seen: new Date().toISOString() })
    ])

    await header(w, 'status').get('button').trigger('click')

    // "not seen recently", "offline", "online"
    expect(names(w)).toEqual(['Dev 01', 'Dev 02', 'Dev 03'])
  })
})
