import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { defineComponent, h } from 'vue'
import { afterEach } from 'vitest'
import DriftReportsPage from '../DriftReportsPage.vue'
import DriftTrendsPage from '../DriftTrendsPage.vue'
import { listDevices } from '@/api/devices'
import { useDriftStore } from '@/stores/drift'

// ginsys/shelly-manager#1207: the pages behind "Settings that differ". Every device here is made up.
vi.mock('@/api/devices', () => ({ listDevices: vi.fn() }))
vi.mock('@/components/drift/RecentChecks.vue', () => ({
  default: { render: () => h('div', { 'data-testid': 'recent-checks' }) },
}))
enableAutoUnmount(afterEach)

const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  },
})

const trend = (id: number, device_id: number) => ({
  id,
  device_id,
  path: 'mqtt.server',
  category: 'network',
  severity: 'high',
  occurrences: 2,
  first_seen: '2026-11-01T00:00:00Z',
  last_seen: '2026-11-02T00:00:00Z',
  resolved: false,
})

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  vi.mocked(listDevices).mockReset()
  vi.mocked(listDevices).mockResolvedValue({ items: [{ id: 2, name: 'Hall relay' }, { id: 5, name: '' }] as any })
})

async function open(page: any, trends: unknown[] = []) {
  const wrapper = mount(page, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { drift: { trends, loading: false, error: null } } })],
      stubs: { RouterLink: RouterLinkStub },
    },
  })
  await flushPromises()
  return wrapper
}

type Page = Awaited<ReturnType<typeof open>>

// The first cell of each row, and where it leads.
const devices = (page: Page) =>
  page.findAll('tbody tr td:first-child').map((cell) => [cell.text(), cell.find('[data-to]').exists() ? cell.find('[data-to]').attributes('data-to') : null])

describe('the way back from the drift pages', () => {
  it.each([
    ['Past checks', DriftReportsPage],
    ['Drift Trends', DriftTrendsPage],
  ])('%s leads back to Settings that differ', async (title, component) => {
    const page = await open(component)

    expect(page.find('h1').text()).toBe(title)
    const back = page.find('[data-testid="back-link"] [data-to]')
    expect(back.text()).toBe('← Settings that differ')
    expect(back.attributes('data-to')).toBe('/devices/differences')
  })
})

describe('the devices on Past checks', () => {
  const trends = [trend(1, 2), trend(2, 5), trend(3, 9)]

  it('shows the name of each device, and says of a deleted one that it is', async () => {
    const page = await open(DriftReportsPage, trends)

    expect(listDevices).toHaveBeenCalledWith({ all: true })
    expect(devices(page)).toEqual([
      ['Hall relay', '/devices/2'],
      ['Device 5', '/devices/5'],
      ['Device 9 (deleted)', null],
    ])
  })

  it.each([
    ['is not read yet', () => new Promise<never>(() => {})],
    ['could not be read', () => Promise.reject(new Error('Failed to load devices'))],
  ])('calls no device deleted while the device list %s', async (_, answer) => {
    vi.mocked(listDevices).mockImplementation(answer)
    const page = await open(DriftReportsPage, trends)

    expect(devices(page)).toEqual([
      ['Device 2', '/devices/2'],
      ['Device 5', '/devices/5'],
      ['Device 9', '/devices/9'],
    ])
  })

  it('has the recent checks', async () => {
    const page = await open(DriftReportsPage)

    expect(page.find('[data-testid="recent-checks"]').exists()).toBe(true)
  })

  it('names each device by its id, in the rows and in the Resolve dialog', async () => {
    vi.mocked(listDevices).mockResolvedValue({ items: [{ id: 2, name: 'Hall relay' }, { id: 5, name: 'Shed heater' }] as any })
    // No row id is the id of a device.
    const page = await open(DriftReportsPage, [trend(11, 5), trend(12, 2)])
    const inDialog = async (row: number) => {
      await page.findAll('.btn-small')[row].trigger('click')
      const named = page.find('.modal .summary-item .value').text()
      await page.find('.modal .btn-close').trigger('click')
      expect(page.find('.modal').exists()).toBe(false)
      return named
    }

    expect(devices(page).map(([name]) => name)).toEqual(['Shed heater', 'Hall relay'])
    expect(await inDialog(0)).toBe('Shed heater')
    expect(await inDialog(1)).toBe('Hall relay')
  })

  it('reads the device list again for new rows, and calls none deleted until it has', async () => {
    const page = await open(DriftReportsPage, [trend(1, 2)])
    let answer: (list: any) => void = () => {}
    vi.mocked(listDevices).mockImplementation(() => new Promise((resolve) => (answer = resolve)))

    // A device that was added after the page read the list.
    useDriftStore().trends = [trend(4, 12)]
    await flushPromises()
    expect(devices(page)).toEqual([['Device 12', '/devices/12']])

    answer({ items: [{ id: 12, name: 'Porch light' }] })
    await flushPromises()
    expect(devices(page)).toEqual([['Porch light', '/devices/12']])
  })

  it('keeps the newest device list when an older read answers last', async () => {
    const answers: ((list: any) => void)[] = []
    vi.mocked(listDevices).mockImplementation(() => new Promise((resolve) => answers.push(resolve)))
    const page = await open(DriftReportsPage, [trend(1, 2)])
    useDriftStore().trends = [trend(4, 12)]
    await flushPromises()

    answers[1]({ items: [{ id: 12, name: 'Porch light' }] })
    answers[0]({ items: [{ id: 2, name: 'Hall relay' }] })
    await flushPromises()
    expect(devices(page)).toEqual([['Porch light', '/devices/12']])
  })
})
