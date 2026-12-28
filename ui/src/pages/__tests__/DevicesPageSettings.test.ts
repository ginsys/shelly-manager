import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import DevicesPage from '../DevicesPage.vue'
import { useDevicesStore } from '@/stores/devices'
import { listDevices } from '@/api/devices'
import type { Device } from '@/api/types'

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

const Nothing = defineComponent({ setup: () => () => null })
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
async function mountPage(items: Device[]) {
  vi.mocked(listDevices).mockResolvedValue(answer(items))
  host = document.createElement('div')
  document.body.append(host)
  mounted = mount(DevicesPage, {
    attachTo: host,
    global: { stubs: { BulkOperationsDialog: Nothing, DeviceSearch: Nothing, RouterLink: RouterLinkStub } }
  })
  await flushPromises()
  return mounted
}

const rows = (w: VueWrapper) => w.findAll('[data-testid="device-row"]')
const names = (w: VueWrapper) => w.findAll('[data-testid="device-link"]').map((l) => l.text())
const cells = (w: VueWrapper) => w.findAll('[data-testid="device-settings"]')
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

  it('says sent, not sent or none, each with what the words mean', async () => {
    const w = await mountPage([
      device(1),
      device(2, { config_applied: false }),
      device(3, { config_applied: false, desired_config: '' })
    ])

    expect(header(w, 'settings').text()).toBe('Saved settings')
    expect(cells(w).map((c) => c.text())).toEqual(['Sent to device', 'Not sent yet', 'None'])
    expect(cells(w).map((c) => c.find('[title]').attributes('title'))).toEqual([
      'The last send of the saved settings was confirmed. This does not say what the device holds now.',
      'No send of the saved settings is confirmed.',
      'Shelly Manager has no saved settings for this device: there is nothing to send.'
    ])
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

describe('Devices page: the devices that still need their settings sent', () => {
  it('says nothing when no device waits', async () => {
    const w = await mountPage(fleet(3))

    expect(line(w).exists()).toBe(false)
  })

  it('counts and shows the devices of every page', async () => {
    const w = await mountPage(fleet(30, [3, 28]))

    expect(line(w).text()).toContain('2 devices still need their settings sent.')
    expect(toggle(w).text()).toBe('Show only these')

    await toggle(w).trigger('click')

    expect(names(w)).toEqual(['Dev 03', 'Dev 28'])
  })

  it('speaks of one device in the singular', async () => {
    const w = await mountPage(fleet(30, [28]))

    expect(line(w).text()).toContain('1 device still needs its settings sent.')
    expect(toggle(w).text()).toBe('Show only this one')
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
      ['name', 'ip', 'mac', 'type', 'status', 'settings', 'last_seen']
    )
    expect(withButton.every((th) => th.get('button').attributes('type') === 'button')).toBe(true)
  })

  it('sorts by saved settings: not sent, then sent, then none', async () => {
    const w = await mountPage([
      device(1),
      device(2, { desired_config: '{}' }),
      device(3, { config_applied: false })
    ])

    await header(w, 'settings').get('button').trigger('click')
    expect(names(w)).toEqual(['Dev 03', 'Dev 01', 'Dev 02'])

    await header(w, 'settings').get('button').trigger('click')
    expect(names(w)).toEqual(['Dev 02', 'Dev 01', 'Dev 03'])
  })
})
