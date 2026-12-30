import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h, watch } from 'vue'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import DifferencesPage from '../DifferencesPage.vue'
import DifferencesList from '@/components/config/DifferencesList.vue'
import { afterApply, applyStarted, settingsReads } from '@/components/devices/settingsReads'
import { handOver, takeHandedOver } from '@/components/devices/handOver'
import { dismissNotice, notice } from '@/composables/useNotice'
import { getDeviceDifferences, type DifferingDevice } from '@/api/devices'
import { applyDeviceConfigNew, type ConfigApplyData } from '@/api/configNew'
import { readDeviceSettings } from '@/api/deviceConfig'
import type { ConfigSchema } from '@/api/typedConfig'

vi.mock('@/api/devices', () => ({ getDeviceDifferences: vi.fn() }))
// The line about the scheduled check has its own tests; here it stays unread.
vi.mock('@/api/drift', () => ({ getDriftCheck: vi.fn(() => new Promise(() => {})) }))
vi.mock('@/api/configNew', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/configNew')>()),
  applyDeviceConfigNew: vi.fn(),
}))
vi.mock('@/api/deviceConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/deviceConfig')>()),
  readDeviceSettings: vi.fn(),
}))

// ginsys/shelly-manager#1112: send the saved settings to several devices. Every device here is made up, and
// nothing leaves the test.
enableAutoUnmount(afterEach)

const schema = {
  type: 'object',
  properties: {
    mqtt: { type: 'object', title: 'MQTT', properties: { server: { type: 'string', title: 'Server', 'x-applicable': true } } },
    wifi: { type: 'object', title: 'Wi-Fi', properties: { ssid: { type: 'string', title: 'Network', 'x-applicable': true } } },
  },
} as unknown as ConfigSchema

const line = (path: string) => ({ path, state: 'differs' as const, set: 'new', device: 'old' })

function device(id: number, over: Partial<DifferingDevice> = {}): DifferingDevice {
  const lines = over.lines ?? [line('mqtt.server')]
  return {
    id, name: `Lamp ${id}`, kind: 'drifted', read_at: new Date().toISOString(), differs: lines.length, lines,
    schema: 'SHSW-25/1', ...over,
  }
}

const answer = (devices: DifferingDevice[]) => ({ devices, schemas: { 'SHSW-25/1': schema }, not_compared: 0 })

const RouterLinkStub = defineComponent({
  props: { to: { type: String, required: true } },
  setup(_, { slots }) {
    return () => h('span', slots.default?.())
  },
})
const global = { stubs: { RouterLink: RouterLinkStub } }

const sent = (over: Partial<ConfigApplyData> = {}): ConfigApplyData =>
  ({ success: true, applied_count: 1, failed_count: 0, requires_reboot: false, ...over })
const refused = (status: number, message: string) =>
  ({ isAxiosError: true, response: { status, data: { error: { message } } } })
const noAnswer = { isAxiosError: true, message: 'timeout' }

const SENT = 'Sent to the device. What the device shows matches.'
const STOPPED = 'Not sent: stopped.'

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => { resolve = r })
  return { promise, resolve }
}

async function show(devices: DifferingDevice[]) {
  vi.mocked(getDeviceDifferences).mockResolvedValue(answer(devices))
  const page = mount(DifferencesPage, { global, attachTo: document.body })
  await flushPromises()
  return page
}

type Page = Awaited<ReturnType<typeof show>>
const at = (page: Page, testid: string) => page.find(`[data-testid="${testid}"]`)
const text = (page: Page, testid: string) => at(page, testid).text()
const off = (page: Page, testid: string) => (at(page, testid).element as HTMLInputElement).disabled
const ticked = (page: Page, testid: string) => (at(page, testid).element as HTMLInputElement).checked

async function tick(page: Page, ...ids: number[]) {
  for (const id of ids) await at(page, `tick-${id}`).setValue(true)
}

async function send(page: Page, ...ids: number[]) {
  await tick(page, ...ids)
  await at(page, 'send-open').trigger('click')
  await at(page, 'send-confirm-send').trigger('click')
  await flushPromises()
}

const asked = () => vi.mocked(applyDeviceConfigNew).mock.calls.map(([id]) => id)
const row = (page: Page, id: number) => text(page, `send-row-${id}`)

beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(applyDeviceConfigNew).mockResolvedValue(sent())
  vi.mocked(readDeviceSettings).mockResolvedValue({} as never)
  settingsReads.value.clear()
  afterApply.value.clear()
  dismissNotice()
})

// ginsys/shelly-manager#1169: the card "Send saved settings" of Bulk Operations opens this page.
describe('the devices ticked on the Devices page', () => {
  const picked = (id: number, name: string) => ({ id, name, ip: `192.0.2.${id}` })
  beforeEach(() => { takeHandedOver() })

  it('ticks exactly those on the list, names the others with the reason, and sends nothing', async () => {
    handOver([picked(1, 'Lamp 1'), picked(3, 'Lamp 3'), picked(7, 'Porch')])

    const page = await show([device(1), device(2), device(3, { kind: 'not_sent' })])

    expect([1, 2, 3].map((id) => ticked(page, `tick-${id}`))).toEqual([true, false, true])
    expect(text(page, 'send-open')).toBe('Send to device (2)')
    expect(text(page, 'differences-nothing')).toBe(
      'Nothing to send to Porch: it has no saved settings, or it was sent and no difference is known.')
    expect(at(page, 'send-confirm').exists()).toBe(false)
    expect(asked()).toEqual([])
  })

  it('names two devices in one line, also where nothing is listed', async () => {
    handOver([picked(7, 'Porch'), picked(8, '')])

    const page = await show([])

    expect(text(page, 'differences-nothing')).toBe(
      'Nothing to send to Porch, Device 8: each has no saved settings, or was sent and no difference is known.')
  })

  it('ticks nothing and says nothing when the page is opened again', async () => {
    handOver([picked(1, 'Lamp 1'), picked(7, 'Porch')])
    await show([device(1)])

    const again = await show([device(1)])

    expect(ticked(again, 'tick-1')).toBe(false)
    expect(at(again, 'differences-nothing').exists()).toBe(false)
  })

  it('drops the line once something is sent, for the list can change with the send', async () => {
    handOver([picked(1, 'Lamp 1'), picked(7, 'Porch')])
    const page = await show([device(1)])
    expect(at(page, 'differences-nothing').exists()).toBe(true)

    await at(page, 'send-open').trigger('click')
    await at(page, 'send-confirm-send').trigger('click')
    await flushPromises()

    expect(at(page, 'differences-nothing').exists()).toBe(false)
  })

  it('does not name a device that its send took off the list', async () => {
    handOver([picked(1, 'Lamp 1')])
    const page = await show([device(1)])
    vi.mocked(getDeviceDifferences).mockResolvedValue(answer([]))

    await at(page, 'send-open').trigger('click')
    await at(page, 'send-confirm-send').trigger('click')
    await flushPromises()

    expect(asked()).toEqual([1])
    expect(at(page, 'differences-nothing').exists()).toBe(false)
  })
})

describe('choosing and confirming', () => {
  it('ticks nothing on open, and counts what is ticked, one by one and by group', async () => {
    const page = await show([device(1), device(2), device(3, { kind: 'not_sent' })])

    expect(text(page, 'send-open')).toBe('Send to device (0)')
    expect(off(page, 'send-open')).toBe(true)
    expect(ticked(page, 'tick-1')).toBe(false)

    await at(page, 'tick-all-drifted').setValue(true)
    expect(text(page, 'send-open')).toBe('Send to device (2)')
    expect(ticked(page, 'tick-3')).toBe(false)

    await tick(page, 3)
    expect(text(page, 'send-open')).toBe('Send to device (3)')

    await at(page, 'tick-all-drifted').setValue(false)
    expect(text(page, 'send-open')).toBe('Send to device (1)')
  })

  it('sends nothing before the confirmation, which names each ticked device, and nothing on Cancel', async () => {
    const page = await show([device(1), device(2), device(3)])
    await tick(page, 1, 3)
    await at(page, 'send-open').trigger('click')

    const dialog = text(page, 'send-confirm')
    expect(dialog).toContain('Send to 2 devices?')
    expect(page.findAll('[data-testid="send-confirm-name"]').map((n) => n.text())).toEqual(['Lamp 1', 'Lamp 3'])
    expect(dialog).toContain('Each device gets everything that is saved for it now and that it has, not only the lines ' +
      'shown here. Saved settings may have changed since this page was opened.')
    expect(dialog).toContain('A saved Wi-Fi password is sent along where one is set. This page cannot show or compare ' +
      'it, and a wrong one cuts the device off from Shelly Manager.')
    expect(at(page, 'send-network').exists()).toBe(false)
    expect(at(page, 'send-network-unknown').exists()).toBe(false)
    expect(asked()).toEqual([])

    await at(page, 'send-confirm-cancel').trigger('click')
    await flushPromises()

    expect(at(page, 'send-confirm').exists()).toBe(false)
    expect(asked()).toEqual([])
    expect(text(page, 'send-open')).toBe('Send to device (2)')
  })

  it('names the devices whose network settings change, and those it cannot tell of', async () => {
    const page = await show([
      device(1, { lines: [line('wifi.ssid')] }),
      device(2),
      device(3, { kind: 'not_sent', read_at: null, lines: [] }),
      device(4, { kind: 'not_sent', reason: 'The reading cannot be compared.', lines: [] }),
    ])
    await tick(page, 1, 2, 3, 4)
    await at(page, 'send-open').trigger('click')

    expect(text(page, 'send-network')).toBe('This changes how this device joins your network: Lamp 1. A wrong name, ' +
      'password or address cuts the device off from Shelly Manager.')
    expect(text(page, 'send-network-unknown'))
      .toBe('This page cannot tell whether the network settings change for: Lamp 3, Lamp 4.')
  })

  // ginsys/shelly-manager#1190
  it('says what the model lacks, and leaves the firmware to the Settings tab', () => {
    const lacked = device(1, { not_sent: { settings: ['Eco mode'], model: ['LED Indicator'] } })

    const list = mount(DifferencesList, { props: { devices: [lacked], schemas: {} }, global })

    expect(list.find('[data-testid="not-on-model"]').text())
      .toBe('Not on this model, so a send leaves it out: LED Indicator.')
  })

  it('has no tick box in a list that was not asked for one', () => {
    const list = mount(DifferencesList, { props: { devices: [device(1)], schemas: {} }, global })

    expect(list.find('input[type="checkbox"]').exists()).toBe(false)
  })
})

describe('the run', () => {
  it('asks only the ticked devices, each once, one after another, and a second press sends nothing', async () => {
    const first = deferred<ConfigApplyData>()
    const firstRead = deferred<never>()
    vi.mocked(applyDeviceConfigNew).mockReturnValueOnce(first.promise)
    vi.mocked(readDeviceSettings).mockReturnValueOnce(firstRead.promise)
    const page = await show([device(1), device(2), device(3)])
    await send(page, 1, 3)

    expect(asked()).toEqual([1])
    expect(text(page, 'send-heading')).toBe('Sending: 1 of 2')
    expect(row(page, 1)).toContain('Sending to the device...')
    expect(row(page, 3)).toContain('Waiting')
    expect(off(page, 'tick-1')).toBe(true)
    expect(off(page, 'tick-all-drifted')).toBe(true)
    expect(off(page, 'send-open')).toBe(true)
    expect(ticked(page, 'tick-1')).toBe(false)
    await at(page, 'send-open').trigger('click')
    expect(at(page, 'send-confirm').exists()).toBe(false)

    first.resolve(sent())
    await flushPromises()
    expect(row(page, 1)).toContain('Reading it again...')
    expect(asked()).toEqual([1])

    firstRead.resolve({} as never)
    await flushPromises()
    expect(asked()).toEqual([1, 3])
    expect(vi.mocked(readDeviceSettings).mock.calls.map(([id]) => id)).toEqual([1, 3])
    expect(text(page, 'send-heading')).toBe('Send finished: 2 of 2')
    expect(at(page, 'send-stop').exists()).toBe(false)
    expect(off(page, 'tick-1')).toBe(false)
    expect(ticked(page, 'tick-1')).toBe(false)
    expect(notice.value).toBeNull()

    // The run is over, so Send works again.
    await send(page, 2)
    expect(asked()).toEqual([1, 3, 2])
  })

  it('gives each device its own words, and a refusal or silence stops nothing', async () => {
    vi.mocked(applyDeviceConfigNew)
      .mockRejectedValueOnce(refused(422, 'settings that cannot be applied'))
      .mockRejectedValueOnce(noAnswer)
      .mockResolvedValueOnce(sent())
    vi.mocked(readDeviceSettings).mockRejectedValueOnce(refused(408, 'no answer from the device'))
    const page = await show([device(1), device(2), device(3)])
    await send(page, 1, 2, 3)

    expect(row(page, 1)).toContain('Not sent to the device: settings that cannot be applied.')
    expect(row(page, 1)).toContain('Reading it again failed: no answer from the device')
    expect(row(page, 2)).toContain(
      'Not known whether the device took it: no answer came back. Check it on the Settings tab of the device.')
    // The list on this page is not the table of one device, so the row does not send a person to it.
    expect(row(page, 2)).not.toContain('look at the table')
    expect(row(page, 3)).toContain(SENT)
    expect(asked()).toEqual([1, 2, 3])
  })

  it('loads the list again at the end and keeps the result of a device that left it', async () => {
    const page = await show([device(1), device(2)])
    vi.mocked(getDeviceDifferences).mockResolvedValue(answer([device(2)]))
    await send(page, 1)

    expect(getDeviceDifferences).toHaveBeenCalledTimes(2)
    expect(at(page, 'differences-device-1').exists()).toBe(false)
    expect(row(page, 1)).toContain('Lamp 1')
    expect(row(page, 1)).toContain(SENT)
  })

  it('keeps the old list, unticked, and says so when it cannot be loaded again', async () => {
    const page = await show([device(1), device(2)])
    vi.mocked(getDeviceDifferences).mockRejectedValue(new Error('server down'))
    await send(page, 1)

    expect(at(page, 'differences-device-1').exists()).toBe(true)
    expect(ticked(page, 'tick-1')).toBe(false)
    expect(row(page, 1)).toContain(SENT)
    expect(text(page, 'send-reload-failed')).toBe('The list could not be loaded again. Reload the page to see it.')
  })

  it.each([
    ['sent to', () => applyStarted(1, null)],
    ['read', () => settingsReads.value.set(1, { busy: true, text: '' })],
  ])('leaves out, and does not count, a device that is being %s', async (_, busy) => {
    const page = await show([device(1), device(2)])
    busy()
    await send(page, 1, 2)

    expect(row(page, 1)).toContain('Not sent: the device is being read or sent to.')
    expect(asked()).toEqual([2])
    expect(text(page, 'send-heading')).toBe('Send finished: 1 of 2')
  })

  it('says that a silent device got nothing, and does not read it', async () => {
    vi.mocked(applyDeviceConfigNew).mockRejectedValueOnce({ isAxiosError: true, response: { status: 504,
      data: { error: { message: 'The device did not answer. Nothing was sent to it.', details: 'no_answer' } } } })
    const page = await show([device(1), device(2)])
    await send(page, 1, 2)

    expect(at(page, 'send-row-1').text()).toContain('Not sent to the device: the device did not answer.')
    expect(row(page, 1)).not.toContain('Not known')
    expect(vi.mocked(readDeviceSettings).mock.calls.map(([id]) => id)).toEqual([2])
    expect(afterApply.value.get(1)).toBeUndefined()
    expect(text(page, 'send-heading')).toBe('Send finished: 2 of 2')
  })

  it('stays busy until the list is loaded again', async () => {
    const reload = deferred<ReturnType<typeof answer>>()
    const page = await show([device(1), device(2)])
    vi.mocked(getDeviceDifferences).mockReturnValue(reload.promise)
    await send(page, 1)

    expect(off(page, 'tick-1')).toBe(true)
    reload.resolve(answer([device(1), device(2)]))
    await flushPromises()
    expect(off(page, 'tick-1')).toBe(false)
  })

  it('reports the run when the page is left while the list is loaded again', async () => {
    const reload = deferred<ReturnType<typeof answer>>()
    const page = await show([device(1)])
    vi.mocked(getDeviceDifferences).mockReturnValue(reload.promise)
    await send(page, 1)
    const shown: string[] = []
    // A result is set once and then loses its error code, so one report is one notice without a code.
    const stop = watch(notice, (n) => { if (n && !n.code) shown.push(n.message) }, { flush: 'sync' })
    page.unmount()
    reload.resolve(answer([device(1)]))
    await flushPromises()
    stop()

    expect(shown).toEqual(['1 of 1 sent and matching.'])
  })

  it.each([
    ['had nothing to write', sent({ applied_count: 0 }), false,
      '0 of 1 sent and matching. Lamp 1: Nothing was written to the device'],
    ['could not be read again', sent(), true,
      `1 of 1 sent and matching. Lamp 1: ${SENT} Reading it again failed: too slow`],
  ])('reports a device that %s after the page is left', async (_, result, unread, message) => {
    const first = deferred<ConfigApplyData>()
    vi.mocked(applyDeviceConfigNew).mockReturnValueOnce(first.promise)
    if (unread) vi.mocked(readDeviceSettings).mockRejectedValue(refused(408, 'too slow'))
    const page = await show([device(1)])
    await send(page, 1)
    page.unmount()
    first.resolve(result)
    await flushPromises()

    expect(notice.value?.message).toContain(message)
  })

  const LEFT_OUT = 'This device does not have this setting, so it was not sent: eco_mode. A newer firmware may ' +
    'have it. Or take it out of the template or this device\'s own settings.'
  it.each([
    ['left a setting out', sent({ not_sent: { settings: ['eco_mode'] } }),
      ` Lamp 1: Sent to the device. The other settings match. ${LEFT_OUT}`],
    ['came with a warning', sent({ warnings: ['A reboot is still owed'] }), ` Lamp 1: ${SENT} A reboot is still owed`],
    ['was sent without a remark', sent(), ''],
    ['had only settings its model does not have', sent({ applied_count: 0, not_sent: { model: ['LED Indicator'] } }),
      ' Lamp 1: Nothing was written to the device. Not on this model, so not sent: LED Indicator.'],
  ])('names, after the page is left, a device whose send %s', async (_, result, line) => {
    const first = deferred<ConfigApplyData>()
    vi.mocked(applyDeviceConfigNew).mockReturnValueOnce(first.promise)
    const page = await show([device(1)])
    await send(page, 1)
    page.unmount()
    first.resolve(result)
    await flushPromises()

    expect(notice.value?.message).toBe(`1 of 1 sent and matching.${line}`)
  })

  it('keeps the note of an earlier failed reading when the server refuses a send', async () => {
    const earlier = { busy: false, note: 'Read before the last send. Reading it again failed: no answer' }
    afterApply.value.set(1, { ...earlier })
    vi.mocked(applyDeviceConfigNew).mockRejectedValue(refused(429, 'Rate limit exceeded'))
    const page = await show([device(1)])
    await send(page, 1)

    expect(afterApply.value.get(1)).toEqual(earlier)
  })

  it('starts no further device after Stop', async () => {
    const first = deferred<ConfigApplyData>()
    vi.mocked(applyDeviceConfigNew).mockReturnValueOnce(first.promise)
    const page = await show([device(1), device(2), device(3)])
    await send(page, 1, 2, 3)
    await at(page, 'send-stop').trigger('click')
    first.resolve(sent())
    await flushPromises()

    expect(asked()).toEqual([1])
    expect(row(page, 1)).toContain(SENT)
    expect(row(page, 2)).toContain(STOPPED)
    expect(row(page, 3)).toContain(STOPPED)
    expect(text(page, 'send-heading')).toBe('Send stopped: 1 of 3')
  })

  it('starts no further device after the page is left, and reports to the app notice', async () => {
    const first = deferred<ConfigApplyData>()
    vi.mocked(applyDeviceConfigNew).mockReturnValueOnce(first.promise)
    const page = await show([device(1), device(2)])
    await send(page, 1, 2)
    page.unmount()
    first.resolve(sent())
    await flushPromises()

    expect(asked()).toEqual([1])
    expect(notice.value?.message).toBe(`1 of 2 sent and matching. Lamp 2: ${STOPPED}`)
  })

  it.each([
    [429, 'Rate limit exceeded', 'Not sent: the server takes no more requests for now.'],
    [401, 'Admin key required', 'Not sent: the admin key is missing or wrong.'],
  ])('ends the run when the server answers a send with %i', async (status, message, rest) => {
    vi.mocked(applyDeviceConfigNew).mockRejectedValueOnce(refused(status, message))
    const page = await show([device(1), device(2), device(3)])
    await send(page, 1, 2, 3)

    expect(asked()).toEqual([1])
    expect(row(page, 1)).toContain(`Not sent to the device: ${message}.`)
    expect(row(page, 2)).toContain(rest)
    expect(row(page, 3)).toContain(rest)
    // The refused request never reached the device.
    expect(text(page, 'send-heading')).toBe('Send stopped: 0 of 3')
    expect(readDeviceSettings).not.toHaveBeenCalled()
  })

  it('keeps the words of a send whose reading is refused for the limit, and ends the run', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValueOnce(refused(429, 'Rate limit exceeded'))
    const page = await show([device(1), device(2)])
    await send(page, 1, 2)

    expect(row(page, 1)).toContain(SENT)
    expect(row(page, 2)).toContain('Not sent: the server takes no more requests for now.')
    expect(asked()).toEqual([1])
  })
})
