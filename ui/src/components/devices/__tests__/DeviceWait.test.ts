import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import DeviceWaitCard from '../DeviceWait.vue'

vi.mock('../../../api/deviceWait', () => ({
  getDeviceWait: vi.fn(),
  startDeviceWait: vi.fn(),
  stopDeviceWait: vi.fn(),
}))

import { getDeviceWait, startDeviceWait, stopDeviceWait, type DeviceWait } from '../../../api/deviceWait'

// Reading or sending at the moment a device wakes (ginsys/shelly-manager#1221).
const at = (time: string) => new Date(`2026-03-04T${time}:00`).getTime()
const open = (over: Partial<DeviceWait> = {}): DeviceWait =>
  ({ send: false, since: at('14:02'), until: at('17:02'), running: false, ...over })
const ended = (over: Partial<DeviceWait>): DeviceWait => open({ ended_at: at('14:31'), woke_at: at('14:31'), ...over })
const time = (value: string) =>
  new Date(at(value)).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })

async function card(wait: DeviceWait | null, props: { offer?: boolean; sendable?: boolean } = {}) {
  vi.mocked(getDeviceWait).mockResolvedValue(wait)
  const wrapper = mount(DeviceWaitCard, { props: { deviceId: 7, offer: false, sendable: false, ...props } })
  await flushPromises()
  return wrapper
}
const buttons = (wrapper: Awaited<ReturnType<typeof card>>) => wrapper.findAll('button').map((b) => b.text())
const paragraphs = (wrapper: Awaited<ReturnType<typeof card>>) => wrapper.findAll('p').map((p) => p.text())

describe('DeviceWait', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.useFakeTimers()
    vi.setSystemTime(at('15:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('is not there for a device that answers and has no wait', async () => {
    const wrapper = await card(null, { sendable: true })
    expect(wrapper.find('[data-testid="device-wait"]').exists()).toBe(false)
  })

  it('offers to read, and to send only where something saved was not sent', async () => {
    const wrapper = await card(null, { offer: true })
    expect(paragraphs(wrapper)).toEqual(['A device on a battery is awake only for a few seconds at a time.'])
    expect(buttons(wrapper)).toEqual(['Read it when it wakes'])
    await wrapper.setProps({ sendable: true })
    expect(buttons(wrapper)).toEqual(['Read it when it wakes', 'Send when it wakes'])
  })

  it.each([['Read it when it wakes', false, 'wait-read'], ['Send when it wakes', true, 'wait-send']])(
    'starts a wait on %s', async (_words, send, button) => {
      const wrapper = await card(null, { offer: true, sendable: true })
      vi.mocked(startDeviceWait).mockResolvedValue(open({ send }))
      await wrapper.get(`[data-testid="${button}"]`).trigger('click')
      await flushPromises()
      expect(startDeviceWait).toHaveBeenCalledWith(7, send)
      const what = send ? 'to send the saved settings' : 'to read it'
      expect(paragraphs(wrapper)).toEqual([
        `Waiting since ${time('14:02')} for this device to wake, ${what}.`,
        `The button on the device wakes it at once. Stops at ${time('17:02')}.`,
      ])
    })

  it('adds a send to a wait that only reads', async () => {
    const wrapper = await card(open(), { sendable: true })
    expect(buttons(wrapper)).toEqual(['Send when it wakes', 'Stop waiting'])
  })

  it('stops a wait', async () => {
    const wrapper = await card(open())
    vi.mocked(stopDeviceWait).mockResolvedValue(open({ ended_at: at('14:10'), reason: 'stopped' }))
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await flushPromises()
    expect(stopDeviceWait).toHaveBeenCalledWith(7)
    expect(paragraphs(wrapper)).toEqual([`Stopped waiting at ${time('14:10')}.`])
    expect(wrapper.emitted('ended')).toBeUndefined()
  })

  it('keeps a stopped wait stopped when an older answer arrives after it', async () => {
    const wrapper = await card(open())
    let answer!: (wait: DeviceWait) => void
    vi.mocked(getDeviceWait).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    await vi.advanceTimersByTimeAsync(2000)
    vi.mocked(stopDeviceWait).mockResolvedValue(open({ ended_at: at('14:10'), reason: 'stopped' }))
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await flushPromises()
    answer(open())
    await flushPromises()
    expect(paragraphs(wrapper)).toEqual([`Stopped waiting at ${time('14:10')}.`])
  })

  it('does not ask while a press is on its way, and so shows what the press answered', async () => {
    const wrapper = await card(open())
    let refuse!: (error: unknown) => void
    vi.mocked(stopDeviceWait).mockImplementationOnce(() => new Promise((_resolve, reject) => { refuse = reject }))
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await vi.advanceTimersByTimeAsync(2000)
    refuse(new Error('offline'))
    await flushPromises()
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not stop waiting: offline')
    await vi.advanceTimersByTimeAsync(2000)
    expect(getDeviceWait).toHaveBeenCalledTimes(2)
  })

  it('follows a job that runs on after a stop, to its end', async () => {
    const wrapper = await card(open({ send: true }))
    const running = { send: true, running: true, woke_at: at('14:31'), ended_at: at('14:31'), reason: 'stopped' as const }
    vi.mocked(stopDeviceWait).mockResolvedValue(open(running))
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await flushPromises()
    expect(paragraphs(wrapper)).toEqual([`The device woke at ${time('14:31')}. Sending the settings…`])
    expect(buttons(wrapper)).toEqual([])

    const done = ended({ reason: 'done' })
    vi.mocked(getDeviceWait).mockResolvedValue(done)
    await vi.advanceTimersByTimeAsync(2000)
    expect(paragraphs(wrapper)).toEqual([`The device woke at ${time('14:31')} and was read.`])
    expect(wrapper.emitted('ended')).toEqual([[done]])
  })

  it('tells the page of a job that had ended when the stop arrived', async () => {
    const wrapper = await card(open({ send: true }))
    const done = ended({ reason: 'done' })
    vi.mocked(stopDeviceWait).mockResolvedValue(done)
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('ended')).toEqual([[done]])
  })

  it('tells the page of a wait that ended before its press was answered', async () => {
    const wrapper = await card(null, { offer: true })
    const done = ended({ reason: 'done' })
    vi.mocked(startDeviceWait).mockResolvedValue(done)
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('ended')).toEqual([[done]])
  })

  it('says that a sent device was not read afterwards', async () => {
    const wrapper = await card(ended({
      send: true,
      reason: 'done',
      message: 'Its settings were not read afterwards.',
      answer: {
        status: 200,
        body: { success: true, data: { success: true, applied_count: 2, failed_count: 0, requires_reboot: false } },
      },
    }))
    expect(paragraphs(wrapper)).toEqual([
      `The device woke at ${time('14:31')}. Sent to the device. What the device shows matches.`,
      'Its settings were not read afterwards.',
    ])
  })

  it('says why a press did not work', async () => {
    const wrapper = await card(null, { offer: true })
    vi.mocked(startDeviceWait).mockRejectedValue({ response: { data: { error: { message: 'Device not found' } } } })
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not start waiting: Device not found')
  })

  it('asks again after a start whose answer was lost, and takes the words back once the wait shows', async () => {
    const wrapper = await card(null, { offer: true })
    vi.mocked(startDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await flushPromises()
    vi.mocked(getDeviceWait).mockRejectedValueOnce(new Error('offline'))
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not start waiting: timeout')
    vi.mocked(getDeviceWait).mockResolvedValue(open())
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.text()).toContain('Waiting since')
    expect(wrapper.find('[data-testid="device-wait-refused"]').exists()).toBe(false)
  })

  it('keeps the words of a failed start where no wait shows, and stops asking after one read', async () => {
    const wrapper = await card(null, { offer: true })
    vi.mocked(startDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await vi.advanceTimersByTimeAsync(10_000)
    expect(getDeviceWait).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not start waiting: timeout')
  })

  it('says how a start whose answer was lost came out, also where it ended before the look-up', async () => {
    const wrapper = await card(null, { offer: true })
    vi.mocked(startDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await flushPromises()
    const done = ended({ reason: 'done' })
    vi.mocked(getDeviceWait).mockResolvedValue(done)
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.find('[data-testid="device-wait-refused"]').exists()).toBe(false)
    expect(wrapper.emitted('ended')).toEqual([[done]])
  })

  it('says how a send added to the open wait came out, where its answer was lost', async () => {
    const wrapper = await card(open(), { offer: true, sendable: true })
    vi.mocked(startDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-send"]').trigger('click')
    await flushPromises()
    const done = ended({ reason: 'done', send: false, answer: { status: 200, body: { data: { config_applied: true } } } })
    vi.mocked(getDeviceWait).mockResolvedValue(done)
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.find('[data-testid="device-wait-refused"]').exists()).toBe(false)
  })

  it('keeps the words of a failed start where only an older wait shows', async () => {
    const wrapper = await card(ended({ reason: 'done' }), { offer: true })
    vi.mocked(startDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-read"]').trigger('click')
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not start waiting: timeout')
    expect(wrapper.emitted('ended')).toBeUndefined()
  })

  it('keeps the words of a failed stop while the wait is still there', async () => {
    const wrapper = await card(open())
    vi.mocked(stopDeviceWait).mockRejectedValue(new Error('timeout'))
    await wrapper.get('[data-testid="wait-stop"]').trigger('click')
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.get('[data-testid="device-wait-refused"]').text()).toBe('Could not stop waiting: timeout')
  })

  it('asks again where the first look-up failed, until one read succeeds', async () => {
    vi.mocked(getDeviceWait).mockRejectedValueOnce(new Error('offline')).mockResolvedValue(open())
    const wrapper = mount(DeviceWaitCard, { props: { deviceId: 7, offer: false, sendable: false } })
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.text()).toContain('Waiting since')
  })

  it.each([
    [true, 'Sending the settings…'],
    [false, 'Reading it…'],
  ])('says what runs once the device woke (send: %s), with nothing to press', async (send, words) => {
    const wrapper = await card(open({ send, running: true, woke_at: at('14:31') }), { sendable: true })
    expect(paragraphs(wrapper)).toEqual([`The device woke at ${time('14:31')}. ${words}`])
    expect(buttons(wrapper)).toEqual([])
  })

  it.each([
    [{ send: true, cut_at: at('14:31') }, 'the send did not finish. Waiting to send again.'],
    [{ send: false, cut_at: at('14:31') }, 'the read did not finish. Waiting to read again.'],
  ])('says where a try got stuck: %o', async (over, words) => {
    const wrapper = await card(open(over))
    expect(paragraphs(wrapper)[0]).toBe(`At ${time('14:31')} ${words}`)
  })

  it('asks every two seconds while it waits, tells the page of the end once, and then stops asking', async () => {
    const wrapper = await card(open())
    vi.mocked(getDeviceWait).mockRejectedValueOnce(new Error('offline'))
    await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.text()).toContain('Waiting since')
    const done = ended({ reason: 'done' })
    vi.mocked(getDeviceWait).mockResolvedValue(done)
    await vi.advanceTimersByTimeAsync(2000)
    expect(paragraphs(wrapper)).toEqual([`The device woke at ${time('14:31')} and was read.`])
    expect(wrapper.emitted('ended')).toEqual([[done]])
    await vi.advanceTimersByTimeAsync(10_000)
    expect(getDeviceWait).toHaveBeenCalledTimes(3)
  })

  it('does not tell the page of an end that was there when it opened', async () => {
    const wrapper = await card(ended({ reason: 'done' }))
    expect(wrapper.emitted('ended')).toBeUndefined()
  })

  it('stops asking once the page is left', async () => {
    const wrapper = await card(open())
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(10_000)
    expect(getDeviceWait).toHaveBeenCalledTimes(1)
  })

  it('says a send in the words of an ordinary send', async () => {
    const wrapper = await card(ended({
      send: true,
      reason: 'done',
      answer: {
        status: 200,
        body: { success: true, data: { success: true, applied_count: 2, failed_count: 0, requires_reboot: false,
          warnings: ['A warning.'] } },
      },
    }))
    expect(paragraphs(wrapper)).toEqual([
      `The device woke at ${time('14:31')}. Sent to the device. What the device shows matches.`,
      'A warning.',
    ])
  })

  it.each([
    [true, 422, 'Not sent to the device: no.'],
    [false, 503, 'The settings could not be read.'],
  ])('says a failure in the words of the ordinary action (send: %s)', async (send, status, words) => {
    const wrapper = await card(ended({
      send, reason: 'failed', answer: { status, body: { success: false, error: { message: 'no' } } },
    }))
    expect(paragraphs(wrapper)).toEqual([`The device woke at ${time('14:31')}. ${words}`])
  })

  it.each([
    [{ reason: 'timed_out' as const }, 'no answer in three hours.'],
    [{ reason: 'timed_out' as const, send: true, woke_at: at('14:05'), cut_at: at('14:05') },
      'the send did not finish in three hours.'],
    // It woke, and another send held it: there was an answer.
    [{ reason: 'timed_out' as const, send: true, woke_at: at('14:05') }, 'the send did not finish in three hours.'],
    [{ reason: 'not_asked' as const, message: 'Another device answers.' }, 'Another device answers.'],
  ])('says why the wait ended: %o', async (over, words) => {
    const wrapper = await card(ended({ woke_at: undefined, ...over }))
    expect(paragraphs(wrapper)).toEqual([`Stopped waiting at ${time('14:31')}: ${words}`])
  })

  it('says that the settings were sent where the time ran out behind the send', async () => {
    const wrapper = await card(ended({
      reason: 'timed_out',
      answer: {
        status: 200,
        body: { success: true, data: { success: true, applied_count: 2, failed_count: 0, requires_reboot: false } },
      },
    }))
    expect(paragraphs(wrapper)).toEqual([
      `Stopped waiting at ${time('14:31')}: the read did not finish in three hours.`,
      'Sent to the device. What the device shows matches.',
    ])
  })

  it('gives the date of an end that was not today', async () => {
    vi.setSystemTime(at('15:00') + 24 * 3600 * 1000)
    const wrapper = await card(ended({ reason: 'stopped' }))
    expect(wrapper.text()).toContain(`Stopped waiting at ${new Date(at('14:31')).toLocaleDateString()} ${time('14:31')}.`)
  })
})
