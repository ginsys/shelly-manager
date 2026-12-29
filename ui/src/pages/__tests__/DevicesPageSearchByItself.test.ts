import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import DevicesPage from '../DevicesPage.vue'
import { listDevices } from '@/api/devices'
import api from '@/api/client'
import type { DeviceSearch } from '@/api/discovery'

// ginsys/shelly-manager#1126: the server searches by itself.

vi.mock('@/api/devices', () => ({
  listDevices: vi.fn(),
  createDevice: vi.fn(),
  updateDevice: vi.fn(),
  deleteDevice: vi.fn(),
  controlDevice: vi.fn(),
  isAbortError: () => false
}))
vi.mock('@/api/client', () => ({ default: { get: vi.fn(), post: vi.fn(), put: vi.fn() } }))

const list = { items: [], meta: { pagination: { total_pages: 1, has_next: false } } } as any
const answer = (data: unknown) => ({ data: { success: true, data } }) as any

function search(over: Partial<DeviceSearch> = {}): DeviceSearch {
  return {
    status: 'never',
    networks: [],
    configured_networks: ['192.0.2.0/24'],
    found: 0,
    new: 0,
    read: 0,
    timed_out: false,
    problems: [],
    automatic: true,
    ...over
  }
}

const Nothing = defineComponent({ setup: () => () => null })
let mounted: VueWrapper | null = null

async function mountPage(state: DeviceSearch) {
  vi.mocked(api.get).mockResolvedValue(answer(state))
  mounted = mount(DevicesPage, {
    global: { stubs: { BulkOperationsDialog: Nothing, SortIcon: Nothing, RouterLink: Nothing } }
  })
  await flushPromises()
  return mounted
}

const text = (w: VueWrapper) => w.text().replace(/\s+/g, ' ')
const box = (w: VueWrapper) => w.get('[data-testid="search-automatic"]').element as HTMLInputElement
const at = (time: string) => new Date(time).toLocaleString()

const WHEN_ON =
  'Finds new devices and changed addresses every 15 minutes, reads the settings of each device found, ' +
  'and sends the login of the base template to a device that asks for one.'
const UNREADABLE = 'The base template could not be read, so no search starts by itself. See the server log.'

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  vi.mocked(listDevices).mockReset().mockResolvedValue(list)
  vi.mocked(api.get).mockReset()
  vi.mocked(api.put).mockReset().mockResolvedValue(answer({}))
})

afterEach(() => {
  mounted?.unmount()
  mounted = null
  vi.useRealTimers()
})

describe('Devices page: search by itself', () => {
  it('has a switch, which says what it does while it is off', async () => {
    const w = await mountPage(search())
    expect(box(w).checked).toBe(true)
    expect(text(w)).toContain('Search by itself every 15 minutes')
    expect(text(w)).not.toContain(WHEN_ON)

    vi.mocked(api.get).mockResolvedValue(answer(search({ automatic: false })))
    await w.get('[data-testid="search-automatic"]').setValue(false)
    await flushPromises()

    expect(api.put).toHaveBeenCalledWith('/discover/automatic', { enabled: false })
    expect(box(w).checked).toBe(false)
    expect(text(w)).toContain(WHEN_ON)
  })

  it('says that the switch could not be saved, and shows it as it is', async () => {
    const w = await mountPage(search())
    vi.mocked(api.put).mockRejectedValue(new Error('offline'))

    await w.get('[data-testid="search-automatic"]').setValue(false)
    await flushPromises()

    expect(text(w)).toContain('The switch could not be saved.')
    expect(box(w).checked).toBe(true)
  })

  it('has no switch where the server does not search by itself', async () => {
    const w = await mountPage(search({ automatic: undefined }))
    expect(w.find('[data-testid="search-automatic"]').exists()).toBe(false)
  })

  it.each([
    [true, true],
    [false, false]
  ])('says that an unreadable base template stops the search by itself (switch %s)', async (automatic, said) => {
    const w = await mountPage(search({ automatic, base_template_unreadable: true }))
    expect(text(w).includes(UNREADABLE)).toBe(said)
  })

  it('keeps the line of the last check after a search', async () => {
    const ended_at = '2026-12-28T11:00:00Z'
    const checked = '2026-12-28T09:00:00Z'
    const last_check = { ended_at: checked, found: 40, problems: 1 }
    const w = await mountPage(search({ kind: 'search', status: 'done', ended_at, found: 3, last_check }))

    expect(text(w)).toContain(`Last check finished ${at(checked)}: 39 of 40 devices checked. 1 could not be checked.`)
    expect(text(w)).toContain(`Last search finished ${at(ended_at)}: 3 devices found, 0 new.`)
  })

  it('says when the last search finished while the last run is a check', async () => {
    const searched = '2026-12-28T08:00:00Z'
    const w = await mountPage(
      search({ kind: 'check', status: 'done', ended_at: '2026-12-28T09:00:00Z', last_search_at: searched })
    )
    expect(w.get('[data-testid="search-last"]').text()).toBe(`Last search finished ${at(searched)}.`)
  })

  it('names what was new and what changed its address', async () => {
    const when = '2026-12-28T10:00:00Z'
    const last_change = {
      at: when,
      new: ['made-up lamp', 'made-up plug'],
      moved: [{ name: 'made-up fan', from: '192.0.2.7', to: '192.0.2.9' }]
    }
    const w = await mountPage(search({ kind: 'search', status: 'done', last_change }))
    const change = text(w)

    expect(change).toContain(`Last change, ${at(when)}:`)
    expect(change).toContain('New: made-up lamp, made-up plug.')
    expect(change).toContain('New address: made-up fan, 192.0.2.7 → 192.0.2.9.')
  })

  it('names an address that was found again and one that is not known', async () => {
    const last_change = {
      at: '2026-12-28T10:00:00Z',
      new: [],
      moved: [
        { name: 'made-up fan', from: '', to: '192.0.2.9' },
        { name: 'made-up lamp', from: '192.0.2.7', to: '' }
      ]
    }
    const change = text(await mountPage(search({ kind: 'search', status: 'done', last_change })))

    expect(change).toContain('Address found again: made-up fan, 192.0.2.9.')
    expect(change).toContain('Address not known: made-up lamp (was 192.0.2.7).')
  })

  it('reads the state again each minute, and loads the list after a search it did not see', async () => {
    const w = await mountPage(search())
    const asked = vi.mocked(api.get).mock.calls.length
    const loads = vi.mocked(listDevices).mock.calls.length
    vi.mocked(api.get).mockResolvedValue(
      answer(search({ kind: 'search', status: 'done', ended_at: '2026-12-28T10:00:00Z' }))
    )

    await vi.advanceTimersByTimeAsync(59000)
    expect(vi.mocked(api.get).mock.calls.length).toBe(asked)
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()

    expect(vi.mocked(api.get).mock.calls.length).toBe(asked + 1)
    expect(vi.mocked(listDevices).mock.calls.length).toBe(loads + 1)
    expect(w.find('[data-testid="search-result"]').exists()).toBe(true)
  })
})
