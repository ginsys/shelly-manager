import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { createTestingPinia } from '@pinia/testing'
import RecentChecks from '../RecentChecks.vue'
import { useDriftStore } from '@/stores/drift'
import type { DriftRun, DriftRunDetail } from '@/api/drift'

// The recent checks on Past checks. Every device here is made up, and nothing leaves the test.
enableAutoUnmount(afterEach)

// A span: the test setup replaces every <a> element with a fake that holds no children.
const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  }
})

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
})

function mountList(answer: () => Promise<DriftRun[]>) {
  const pinia = createTestingPinia({ createSpy: vi.fn })
  vi.mocked(useDriftStore(pinia).fetchRuns).mockImplementation(answer)
  return mount(RecentChecks, { global: { plugins: [pinia], stubs: { RouterLink: RouterLinkStub } } })
}

async function openRuns(list: DriftRun[]) {
  const wrapper = mountList(async () => list)
  await flushPromises()
  return wrapper
}

describe('RecentChecks', () => {
  const runs: DriftRun[] = [
    { id: 12, schedule_id: 1, status: 'skipped', started_at: '2026-07-02T03:00:00Z', duration: 4_000_000, created_at: 'x' },
    { id: 11, schedule_id: 1, status: 'failed', started_at: '2026-07-01T03:00:00Z', duration: 2_500_000_000, error: 'device unreachable', created_at: 'x' },
    { id: 10, schedule_id: 1, status: 'completed', started_at: '2026-06-30T03:00:00Z', duration: 90_000_000_000, created_at: 'x' }
  ]

  it('lists the checks as the server sends them, with durations from nanoseconds', async () => {
    const wrapper = await openRuns(runs)

    expect(useDriftStore().fetchRuns).toHaveBeenCalledWith()
    expect(wrapper.find('h2').text()).toBe('Recent checks')
    const rows = wrapper.findAll('.run-row').map(r => r.findAll('td').map(td => td.text()))
    expect(rows.map(r => r[1])).toEqual(['skipped', 'failed', 'completed'])
    expect(rows.map(r => r[2])).toEqual(['4 ms', '2.5 s', '1 min 30 s'])
    expect(rows[1][3]).toBe('device unreachable')
  })

  it('says "No check yet." where none ran', async () => {
    const wrapper = await openRuns([])
    expect(wrapper.text()).toContain('No check yet.')
    expect(wrapper.find('.runs-table').exists()).toBe(false)
  })

  it('shows a failed load with a retry that reads again', async () => {
    let calls = 0
    const wrapper = mountList(async () => {
      if (++calls === 1) throw new Error('runs are down')
      return runs
    })
    await flushPromises()
    expect(wrapper.find('[role="alert"]').text()).toContain('The recent checks could not be loaded: runs are down')
    expect(wrapper.text()).not.toContain('No check yet.')

    await wrapper.find('[data-testid="runs-retry"]').trigger('click')
    await flushPromises()
    expect(calls).toBe(2)
    expect(wrapper.findAll('.run-row')).toHaveLength(3)
  })
})

describe('what a check found', () => {
  const counted: DriftRun = {
    id: 20, schedule_id: 1, status: 'completed', started_at: '2026-07-02T03:00:00Z', duration: 1_000_000, created_at: 'x',
    counts: { total: 15, in_sync: 8, drifted: 2, errors: 1, no_settings: 3, left_out: 1 }
  }
  const clean: DriftRun = {
    ...counted, id: 19, counts: { total: 2, in_sync: 2, drifted: 0, errors: 0, no_settings: 0, left_out: 0 }
  }
  const empty: DriftRun = {
    ...counted, id: 18, counts: { total: 0, in_sync: 0, drifted: 0, errors: 0, no_settings: 0, left_out: 0 }
  }
  const drifted = (id: number, name: string, gone?: boolean) => ({
    id, name, gone, kind: 'run' as const, read_at: '2026-07-02T03:00:00Z', differs: 1, schema: '/0',
    lines: [{ path: 'system.device.name', state: 'differs' as const, set: 'tv-office', device: 'desk-old' }]
  })
  const detail: DriftRunDetail = {
    ...counted,
    devices: [drifted(2, 'Desk plug'), drifted(5, 'Hall lamp', true)],
    unchecked: [
      { id: 3, name: 'Shed relay', reason: 'no_answer' },
      { id: 6, name: 'Attic light', reason: 'other_device' },
      { id: 7, name: 'Porch plug', reason: 'device_removed', gone: true }
    ],
    schemas: {}
  }

  it('says in the list what each run found, and leaves out what it found none of', async () => {
    const wrapper = await openRuns([counted, clean, empty])
    const rows = wrapper.findAll('.run-words').map(r => r.text())
    expect(rows).toEqual([
      'Completed: 8 in sync, 2 drifted, 1 could not be checked, 3 without saved settings, 1 left out (the check ended early)',
      'Completed: 2 in sync',
      'Completed: no devices'
    ])
    expect(wrapper.find('[data-testid="run-show-19"]').exists()).toBe(false)
  })

  it('opens a run with the devices that drifted and those that could not be checked', async () => {
    const wrapper = await openRuns([counted])
    vi.mocked(useDriftStore().fetchRun).mockResolvedValue(detail)
    const show = wrapper.find('[data-testid="run-show-20"]')
    expect(show.text()).toBe('Show devices')
    await show.trigger('click')
    await flushPromises()

    expect(useDriftStore().fetchRun).toHaveBeenCalledWith(20)
    const panel = wrapper.find('[data-testid="run-result-20"]')
    expect(panel.text()).toContain('What this check found. For how the devices are now, see Settings that differ.')
    expect(panel.text()).toContain('At this check the device had something else than the saved settings.')
    const desk = panel.find('[data-testid="differences-device-2"]')
    expect(desk.text()).toContain('tv-office')
    expect(desk.text()).toContain('desk-old')
    const unchecked = panel.findAll('[data-testid="run-unchecked"] li').map(li => li.text())
    expect(unchecked).toEqual([
      'Shed relay: No answer',
      'Attic light: Another device answers at its address, or it does not say which device it is.',
      'Porch plug (deleted since this check): This device was removed.'
    ])
    expect(show.text()).toBe('Hide devices')
  })

  it('says a device could not be read for a reason it does not know', async () => {
    const wrapper = await openRuns([counted])
    vi.mocked(useDriftStore().fetchRun).mockResolvedValue({
      ...detail, unchecked: [{ id: 3, name: 'Shed relay', reason: 'from_a_newer_server' as never }]
    })
    await wrapper.find('[data-testid="run-show-20"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="run-unchecked"] li').text()).toBe('Shed relay: Could not be read')
  })

  it('shows a secret on the side that has it', async () => {
    const wrapper = await openRuns([counted])
    const urls = (place: number, sides: { set?: string; device?: string }) =>
      ({ path: `actions.0.secret_urls.${place}`, state: 'differs' as const, secret: true, ...sides })
    const lines = [
      urls(0, { device: '********' }), urls(1, { set: '********' }), urls(2, { set: '********', device: '********' }),
      urls(3, { set: '********', device: '' }), urls(4, { set: '', device: '********' }), urls(5, { device: '' }),
    ]
    vi.mocked(useDriftStore().fetchRun).mockResolvedValue({
      ...detail, devices: [{ ...detail.devices[0], differs: 6, lines }],
    })
    await wrapper.find('[data-testid="run-show-20"]').trigger('click')
    await flushPromises()

    const rows = wrapper.findAll('[data-testid="differences-device-2"] tbody tr')
    expect(rows.map((row) => row.findAll('td').map((cell) => cell.text()))).toEqual([
      ['—', 'Set'], ['Set', '—'], ['Set', 'Set'], ['Set', '—'], ['—', 'Set'], ['—', '—'],
    ])
  })

  it('links no device that was deleted since the run, and keeps its rows', async () => {
    const wrapper = await openRuns([counted])
    vi.mocked(useDriftStore().fetchRun).mockResolvedValue(detail)
    await wrapper.find('[data-testid="run-show-20"]').trigger('click')
    await flushPromises()

    const gone = wrapper.find('[data-testid="differences-device-5"]')
    expect(gone.find('h3').text()).toBe('Hall lamp (deleted since this check)')
    expect(gone.find('h3').findComponent(RouterLinkStub).exists()).toBe(false)
    expect(gone.text()).toContain('desk-old')
    expect(wrapper.find('[data-testid="differences-device-2"] h3').findComponent(RouterLinkStub).exists()).toBe(true)
    const porch = wrapper.findAll('[data-testid="run-unchecked"] li')[2]
    expect(porch.findComponent(RouterLinkStub).exists()).toBe(false)
  })

  it('shows a failed read of a run with a retry that reads again', async () => {
    const wrapper = await openRuns([counted])
    vi.mocked(useDriftStore().fetchRun).mockRejectedValueOnce(new Error('run is down')).mockResolvedValueOnce(detail)
    await wrapper.find('[data-testid="run-show-20"]').trigger('click')
    await flushPromises()
    const panel = wrapper.find('[data-testid="run-result-20"]')
    expect(panel.find('[role="alert"]').text()).toContain('The check could not be loaded: run is down')

    await panel.find('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(panel.text()).toContain('Shed relay')
  })
})
