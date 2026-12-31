import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import ScheduledCheckCard from '../ScheduledCheckCard.vue'
import { getDriftCheck, setDriftCheck, type DriftCheck } from '@/api/drift'

// ginsys/shelly-manager#1206: the one scheduled check of all devices. Nothing leaves the test.
vi.mock('@/api/drift', () => ({ getDriftCheck: vi.fn(), setDriftCheck: vi.fn() }))
enableAutoUnmount(afterEach)

const read = vi.mocked(getDriftCheck)
const write = vi.mocked(setDriftCheck)

const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(props, { slots }) {
    return () => h('span', { 'data-to': props.to }, slots.default?.())
  },
})

const stored = (over: Partial<DriftCheck> = {}): DriftCheck => ({
  enabled: true, cron_spec: '30 2 * * *', allowed: true,
  last_run: '2026-12-29T02:30:00Z', next_run: '2026-12-31T02:30:00Z', time_zone: 'CET, UTC+01:00',
  ...over,
})

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  read.mockReset()
  write.mockReset()
})

async function open(check: DriftCheck = stored()) {
  read.mockResolvedValue(check)
  const card = mount(ScheduledCheckCard, { global: { stubs: { RouterLink: RouterLinkStub } } })
  await flushPromises()
  return card
}

type Card = Awaited<ReturnType<typeof open>>

const at = (card: Card, id: string) => card.find(`[data-testid="${id}"]`)
const input = (card: Card, id: string) => at(card, id).element as HTMLInputElement

describe('ScheduledCheckCard', () => {
  it('shows the stored switch, how often, the time with its zone, and both dates', async () => {
    const card = await open()

    expect(input(card, 'check-enabled').checked).toBe(true)
    expect(input(card, 'check-often').value).toBe('day')
    expect(input(card, 'check-time').value).toBe('02:30')
    expect(at(card, 'check-zone').text()).toBe('server time (CET, UTC+01:00)')
    expect(at(card, 'check-last').text()).toBe(`Last check: ${new Date('2026-12-29T02:30:00Z').toLocaleString()}`)
    expect(at(card, 'check-next').text()).toBe(`Next check: ${new Date('2026-12-31T02:30:00Z').toLocaleString()}`)
    expect(card.find('[data-to="/drift/reports"]').text()).toBe('Recent checks')
    expect(at(card, 'check-refused').exists()).toBe(false)
    expect(write).not.toHaveBeenCalled()
  })

  it('says that a check that is off reads no device, and that none ran yet', async () => {
    const card = await open(stored({ enabled: false, last_run: null, next_run: null }))

    expect(input(card, 'check-enabled').checked).toBe(false)
    expect(at(card, 'check-last').text()).toBe('No check yet.')
    expect(at(card, 'check-next').text()).toBe('Off. No device is read automatically.')
  })

  it('shows the check off and locked, and why, where the configuration refuses it', async () => {
    const card = await open(stored({ allowed: false }))

    expect(at(card, 'check-refused').text()).toContain('drift.scheduler_enabled to false')
    expect(at(card, 'check-refused').text()).toContain('SHELLY_DRIFT_SCHEDULER_ENABLED')
    expect(input(card, 'check-enabled').checked).toBe(false)
    for (const id of ['check-enabled', 'check-often', 'check-time']) {
      expect(input(card, id).disabled).toBe(true)
    }
    expect(at(card, 'check-next').text()).toBe('Off. No device is read automatically.')
  })

  it('saves the switch at once', async () => {
    const card = await open(stored({ enabled: false }))
    write.mockResolvedValue(stored())

    await at(card, 'check-enabled').setValue(true)
    await flushPromises()

    expect(write.mock.calls).toEqual([[{ enabled: true }]])
    expect(input(card, 'check-enabled').checked).toBe(true)
  })

  it.each([
    ['hour', '30 2 * * *', '0 * * * *'],
    ['six', '30 2 * * *', '0 */6 * * *'],
    ['week', '30 2 * * *', '30 2 * * 1'],
    ['day', '0 * * * *', '0 3 * * *'],
    ['day', '15 4 * * 5', '15 4 * * *'],
  ])('saves the choice %s over %s as %s', async (choice, was, sent) => {
    const card = await open(stored({ cron_spec: was }))
    write.mockResolvedValue(stored({ cron_spec: sent }))

    await at(card, 'check-often').setValue(choice)
    await flushPromises()

    expect(write.mock.calls).toEqual([[{ cron_spec: sent }]])
    expect(input(card, 'check-often').value).toBe(choice)
  })

  it.each([
    ['0 * * * *', 'hour'],
    ['0 */6 * * *', 'six'],
  ])('asks no time for %s', async (spec, choice) => {
    const card = await open(stored({ cron_spec: spec }))

    expect(input(card, 'check-often').value).toBe(choice)
    expect(at(card, 'check-time').exists()).toBe(false)
  })

  it('names the stored weekday, and keeps it when the time changes', async () => {
    const card = await open(stored({ cron_spec: '0 4 * * 5' }))
    write.mockResolvedValue(stored({ cron_spec: '45 5 * * 5' }))
    expect(card.find('option[value="week"]').text()).toBe('Every week, on Friday')

    await at(card, 'check-time').setValue('05:45')
    expect(write).not.toHaveBeenCalled()
    await at(card, 'check-time').trigger('blur')
    await flushPromises()

    expect(write.mock.calls).toEqual([[{ cron_spec: '45 5 * * 5' }]])
  })

  it('saves the time on Enter, and nothing when it is unchanged or emptied', async () => {
    const card = await open()
    await at(card, 'check-time').trigger('blur')
    await at(card, 'check-time').setValue('')
    await at(card, 'check-time').trigger('blur')
    expect(write).not.toHaveBeenCalled()
    expect(input(card, 'check-time').value).toBe('02:30')

    write.mockResolvedValue(stored({ cron_spec: '0 6 * * *' }))
    await at(card, 'check-time').setValue('06:00')
    await at(card, 'check-time').trigger('keydown.enter')
    await flushPromises()
    expect(write.mock.calls).toEqual([[{ cron_spec: '0 6 * * *' }]])
  })

  it.each(['15 2 1 * *', '0 3 * * MON', '*/5 * * * *', '0 24 * * *'])(
    'shows the stored time %s, which is none of the four, and sends nothing',
    async (spec) => {
      const card = await open(stored({ cron_spec: spec }))

      expect(input(card, 'check-often').value).toBe('other')
      expect(at(card, 'check-other').text()).toContain(spec)
      expect(at(card, 'check-time').exists()).toBe(false)
      expect(write).not.toHaveBeenCalled()
    },
  )

  it('puts the old value back and says why when a save fails', async () => {
    const card = await open()
    write.mockRejectedValue(new Error('the database is away'))

    await at(card, 'check-often').setValue('hour')
    await flushPromises()

    expect(input(card, 'check-often').value).toBe('day')
    expect(at(card, 'check-save-error').text()).toBe('Saving was not confirmed: the database is away')

    await at(card, 'check-enabled').setValue(false)
    await flushPromises()
    expect(input(card, 'check-enabled').checked).toBe(true)
  })

  it('shows what the server holds after a save whose answer was lost', async () => {
    const card = await open(stored({ enabled: false }))
    read.mockResolvedValue(stored())
    write.mockRejectedValue(new Error('no answer'))

    await at(card, 'check-enabled').setValue(true)
    await flushPromises()

    expect(input(card, 'check-enabled').checked).toBe(true)
    expect(at(card, 'check-save-error').text()).toBe('Saving was not confirmed: no answer')
  })

  it('shows no state where it cannot read it back after a failed save', async () => {
    const card = await open()
    read.mockRejectedValue(new Error('down'))
    write.mockRejectedValue(new Error('no answer'))

    await at(card, 'check-enabled').setValue(false)
    await flushPromises()

    expect(at(card, 'check-load-error').text()).toContain('could not be read: down')
    expect(at(card, 'check-enabled').exists()).toBe(false)

    // Nothing read before the failure is shown again while Retry reads.
    read.mockImplementation(() => new Promise(() => {}))
    await at(card, 'check-retry').trigger('click')
    expect(at(card, 'check-enabled').exists()).toBe(false)
  })

  it('locks the controls while a save runs', async () => {
    const card = await open()
    write.mockImplementation(() => new Promise(() => {}))

    await at(card, 'check-often').setValue('hour')

    expect(input(card, 'check-enabled').disabled).toBe(true)
    expect(input(card, 'check-often').disabled).toBe(true)
    expect(at(card, 'check-saving').text()).toBe('Saving...')
  })

  it('says that it could not read the check, and reads again on Retry', async () => {
    read.mockRejectedValueOnce(new Error('down')).mockResolvedValue(stored())
    const card = mount(ScheduledCheckCard, { global: { stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    expect(at(card, 'check-load-error').text()).toContain('could not be read: down')
    expect(at(card, 'check-enabled').exists()).toBe(false)

    await at(card, 'check-retry').trigger('click')
    await flushPromises()
    expect(at(card, 'check-enabled').exists()).toBe(true)
  })
})
