import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import ProvisioningSession from '../ProvisioningSession.vue'
import {
  getSession,
  lookAgain,
  setUp,
  setUpAgain,
  setUpWith,
  skip,
  startSession,
  stopSession,
  type SessionAnswer,
} from '@/api/session'
import { listTemplates } from '@/api/templates'
import { updateDevice } from '@/api/devices'
import { dismissNotice, notice } from '@/composables/useNotice'

vi.mock('@/api/session', () => ({
  getSession: vi.fn(),
  startSession: vi.fn(),
  stopSession: vi.fn(),
  setUp: vi.fn(),
  setUpWith: vi.fn(),
  skip: vi.fn(),
  setUpAgain: vi.fn(),
  lookAgain: vi.fn(),
}))
vi.mock('@/api/templates', () => ({ listTemplates: vi.fn() }))
vi.mock('@/api/devices', () => ({ updateDevice: vi.fn() }))

const template = (id: number, name: string, more: Record<string, unknown> = {}) =>
  ({ id, name, scope: 'global', config: { wifi: { ssid: 'HomeNet' } }, ...more }) as any

const session = (more: Record<string, unknown> = {}) =>
  ({
    id: 1,
    templateName: 'all',
    wifiName: 'HomeNet',
    loginSet: false,
    running: true,
    startedAt: '2026-01-02T10:00:00Z',
    warnings: [],
    devices: [],
    ...more,
  }) as any

const device = (id: number, state: string, reason?: string) => ({
  id,
  network: `shelly1-00000${id}`,
  model: 'SHSW-1',
  state,
  reason,
})

let wrapper: VueWrapper | undefined
let visibility: DocumentVisibilityState

async function show(answer: SessionAnswer = { session: null }) {
  vi.mocked(getSession).mockResolvedValue(answer)
  wrapper = mount(ProvisioningSession, { global: { stubs: { RouterLink: true } } })
  await flushPromises()
  return wrapper
}

const button = (w: VueWrapper, text: string) => w.findAll('button').find((b) => b.text() === text)

async function pass(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await flushPromises()
}

function setVisibility(state: DocumentVisibilityState) {
  visibility = state
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.resetAllMocks()
  dismissNotice()
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  vi.mocked(listTemplates).mockResolvedValue([template(7, 'all', { base_template: true })])
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('before a session', () => {
  it('starts with the base template, names its Wi-Fi and warns about neighbours', async () => {
    const w = await show()
    expect(w.text()).toContain('Wi-Fi: HomeNet')
    expect(w.text()).toContain("also a neighbour's")
    expect(w.text()).not.toContain('login')

    // Without a router the one input is the choice to be asked, which is off.
    expect(w.findAll('input').map((i) => (i.element as HTMLInputElement).type)).toEqual(['checkbox'])

    await w.find('form').trigger('submit')
    expect(startSession).toHaveBeenCalledWith(7, false, false)
  })

  it('starts a session that asks, and then warns about a press and not about neighbours', async () => {
    const w = await show()
    expect(w.text()).not.toContain('waits until you press')
    await w.find('input[type="checkbox"]').setValue(true)
    expect(w.text()).toContain('Each new device waits until you press Set up or Skip.')
    expect(w.text()).toContain('A device gets your Wi-Fi password only when you press Set up.')
    expect(w.text()).not.toContain("also a neighbour's")

    await w.find('form').trigger('submit')
    expect(startSession).toHaveBeenCalledWith(7, true, false)
  })

  it('says when the login of a template is sent', async () => {
    vi.mocked(listTemplates).mockResolvedValue([
      template(7, 'all', { base_template: true, has_auth_password: true }),
    ])
    const w = await show()
    expect(w.text()).toContain('The login of the template is sent after the device has joined.')
  })

  it('offers only a template a session can use', async () => {
    vi.mocked(listTemplates).mockResolvedValue([
      template(1, 'one model', { base_refused: ['It is made for one model.'] }),
      template(2, 'no wifi', { config: {} }),
      template(3, 'usable'),
    ])
    const w = await show()
    expect(w.findAll('option').map((o) => o.text())).toEqual(['Choose a template', 'usable'])
    expect(button(w, 'Start session')!.attributes('disabled')).toBeDefined()
    await w.find('select').setValue(3)
    expect(button(w, 'Start session')!.attributes('disabled')).toBeUndefined()
  })

  it('says what a template needs when none can be used', async () => {
    vi.mocked(listTemplates).mockResolvedValue([])
    const w = await show()
    expect(w.text()).toContain('No template can be used yet.')
    expect(w.text()).toContain('A session needs a template for all models that fits every device')
    expect(w.find('router-link-stub').attributes('to')).toBe('/templates')
  })

  it('does not call a list that cannot be read an empty one', async () => {
    vi.mocked(listTemplates).mockRejectedValue(new Error('no'))
    const w = await show()
    expect(w.text()).toContain('The templates could not be read.')
    expect(w.text()).not.toContain('No template can be used yet.')
  })

  it('offers no start on a server that cannot run a session', async () => {
    const w = await show({ session: null, cannotStart: 'This server has no agent key.' })
    expect(w.text()).toContain('This server has no agent key.')
    expect(button(w, 'Start session')).toBeUndefined()
  })

  it('says what is wrong with the agents', async () => {
    const w = await show({ session: null, agentWarning: 'No approved agent is online.' })
    expect(w.text()).toContain('No approved agent is online.')
  })

  it('shows why the server refuses a start', async () => {
    vi.mocked(startSession).mockRejectedValue(
      Object.assign(new Error('Request failed'), {
        response: { data: { error: { details: 'There is no such template.' } } },
      }),
    )
    const w = await show()
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid="session-error"]').text()).toBe('There is no such template.')
    expect(notice.value).toBeNull()
  })

  // An older server, during an update, has no route that starts a session that asks.
  it.each([404, 405])('says that the server cannot ask when it answers %i', async (status) => {
    vi.mocked(startSession).mockRejectedValue(
      Object.assign(new Error('Request failed'), { response: { status, data: '404 page not found' } }),
    )
    const w = await show()
    await w.find('input[type="checkbox"]').setValue(true)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid="session-error"]').text()).toBe(
      'This server cannot ask before each device yet. Try again when the update is over.',
    )
    expect(button(w, 'Stop session')).toBeUndefined()
  })

  it('shows what the press answered when the next read fails', async () => {
    vi.mocked(startSession).mockResolvedValue({ session: session() })
    const w = await show()
    vi.mocked(getSession).mockRejectedValue(new Error('refused'))
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(button(w, 'Stop session')).toBeDefined()
    expect(button(w, 'Start session')).toBeUndefined()
  })

  it('keeps the newer list of templates when an older read ends late', async () => {
    const list = (ssid: string) => [template(7, 'all', { base_template: true, config: { wifi: { ssid } } })]
    let late: (v: any) => void = () => {}
    let fail: (e: Error) => void = () => {}
    vi.mocked(listTemplates)
      .mockImplementationOnce(() => new Promise((resolve) => { late = resolve }))
      .mockImplementationOnce(() => new Promise((_, reject) => { fail = reject }))
      .mockResolvedValue(list('NewNet'))
    const w = await show()
    setVisibility('visible')
    setVisibility('visible')
    await flushPromises()
    late(list('OldNet'))
    fail(new Error('old'))
    await flushPromises()
    expect(w.text()).toContain('Wi-Fi: NewNet')
    expect(w.text()).not.toContain('could not be read')
  })

  it('sends one start for two presses', async () => {
    vi.mocked(startSession).mockImplementation(() => new Promise(() => {}))
    const w = await show()
    await w.find('form').trigger('submit')
    await w.find('form').trigger('submit')
    expect(startSession).toHaveBeenCalledTimes(1)
  })

  it('says a refusal in the app notice when the page was left', async () => {
    let refuse: (e: Error) => void = () => {}
    vi.mocked(startSession).mockImplementation(() => new Promise((_, reject) => { refuse = reject }))
    const w = await show()
    await w.find('form').trigger('submit')
    w.unmount()
    wrapper = undefined
    refuse(new Error('no start'))
    await flushPromises()
    expect(notice.value).not.toBeNull()
    expect(getSession).toHaveBeenCalledTimes(1)
  })
})

describe('the devices of a session', () => {
  const devices = [
    device(1, 'waiting'),
    device(2, 'setting_up'),
    device(3, 'done'),
    device(4, 'failed', 'no answer'),
    device(5, 'not_known', 'no report'),
    device(6, 'in_list'),
  ]

  it('has words and a button for each state', async () => {
    const w = await show({ session: session({ devices, warnings: ['The agent of this session is silent.'] }) })
    const cells = w.findAll('tbody tr').map((row) => row.findAll('td')[3].text())
    expect(cells).toEqual([
      'Waiting',
      'Setting up',
      'Waiting for it on your network',
      'Failed: no answer Try again',
      'Not known: no report Try again',
      'Already in your list Set up again',
    ])
    expect(w.text()).toContain('The agent of this session is silent.')
    expect(button(w, 'Start session')).toBeUndefined()

    await button(w, 'Set up again')!.trigger('click')
    await flushPromises()
    expect(setUpAgain).toHaveBeenCalledWith(6)
  })

  it('stops the session and reads it again at once', async () => {
    const w = await show({ session: session() })
    vi.mocked(getSession).mockResolvedValue({
      session: session({ running: false, endedAt: '2026-01-02T10:05:00Z', endReason: 'Stopped', devices }),
    })
    await button(w, 'Stop session')!.trigger('click')
    await flushPromises()
    expect(stopSession).toHaveBeenCalledTimes(1)
    expect(w.text()).toContain('Last session ended')
    expect(w.text()).toContain(': Stopped.')
    expect(w.findAll('tbody tr')).toHaveLength(6)
    expect(button(w, 'Try again')).toBeUndefined()
    expect(button(w, 'Start session')).toBeDefined()
  })

  it('says after the end that a device it never started on was not set up', async () => {
    const w = await show({ session: session({ running: false, endedAt: '2026-01-02T10:05:00Z', devices }) })
    const cells = w.findAll('tbody tr').map((row) => row.findAll('td')[3].text())
    expect(cells.slice(0, 2)).toEqual(['Not set up', 'Setting up'])
    expect(cells).not.toContain('Waiting')
  })

  it('offers Set up and Skip for a device that waits for a press, and Set up for a skipped one', async () => {
    const asked = [device(1, 'asking'), device(2, 'skipped'), device(3, 'setting_up')]
    const w = await show({ session: session({ asks: true, devices: asked }) })
    expect(w.text()).toContain('Asks before each device.')
    const rows = () => w.findAll('tbody tr')
    expect(rows().map((row) => row.findAll('td')[3].text().replace(/\s+/g, ' '))).toEqual([
      'Waiting for you Set up Skip Change for this device',
      'Skipped Set up Change for this device',
      'Setting up',
    ])
    const press = async (row: number, text: string) => {
      await rows()[row].findAll('button').find((b) => b.text() === text)!.trigger('click')
      await flushPromises()
    }

    await press(0, 'Set up')
    expect(setUp).toHaveBeenLastCalledWith(1)
    await press(0, 'Skip')
    expect(skip).toHaveBeenLastCalledWith(1)
    await press(1, 'Set up')
    expect(setUp).toHaveBeenLastCalledWith(2)
  })

  it('offers no press for them after the end, and does not say Asks of a session that does not', async () => {
    const w = await show({
      session: session({ running: false, asks: true, devices: [device(1, 'asking'), device(2, 'skipped')] }),
    })
    expect(w.findAll('tbody tr').map((row) => row.findAll('td')[3].text())).toEqual(['Not set up', 'Skipped'])
    wrapper?.unmount()
    const plain = await show({ session: session({ asks: false }) })
    expect(plain.text()).not.toContain('Asks before each device.')
  })

  it('offers Try again for a device not seen whose setup is not known to have worked', async () => {
    const w = await show({
      session: session({ devices: [device(1, 'not_seen', 'no report'), device(2, 'not_seen')] }),
    })
    const buttons = w.findAll('tbody tr').map((row) => row.text().includes('Try again'))
    expect(buttons).toEqual([true, false])

    await button(w, 'Try again')!.trigger('click')
    await flushPromises()
    expect(setUpAgain).toHaveBeenCalledWith(1)
  })

  it.each([true, false])('looks again for a device not seen, with the session running: %s', async (running) => {
    const w = await show({ session: session({ running, devices: [device(1, 'not_seen'), device(2, 'failed')] }) })
    expect(w.findAll('button').filter((b) => b.text() === 'Look again')).toHaveLength(1)

    await button(w, 'Look again')!.trigger('click')
    await flushPromises()
    expect(lookAgain).toHaveBeenCalledWith(1)
  })

  it('links a device of the list to its page once its row has ended', async () => {
    const listed = (id: number, state: string, deviceId?: number) => ({ ...device(id, state), deviceId })
    const w = await show({
      session: session({
        running: false,
        devices: [listed(1, 'configured', 11), listed(2, 'partly', 12), listed(3, 'partly'), listed(4, 'sending', 14)],
      }),
    })
    const links = w.findAll('tbody tr').map((row) => row.find('router-link-stub'))
    expect(links.map((link) => link.exists() && link.attributes('to'))).toEqual([
      '/devices/11',
      '/devices/12',
      false,
      false,
    ])
  })

  it('keeps the warning of a device that still waits after the end', async () => {
    const warnings = ['No network is set to search: set discovery.networks.']
    const w = await show({ session: session({ running: false, warnings, devices: [device(1, 'done')] }) })
    expect(w.findAll('.warning').map((p) => p.text())).toContain(warnings[0])
  })

  it('says a warning of a running session once', async () => {
    const w = await show({ session: session({ warnings: ['The agent of this session is silent.'] }) })
    expect(w.findAll('.warning')).toHaveLength(1)
  })

  it('says how far a device that got the Wi-Fi is', async () => {
    const w = await show({
      session: session({
        running: false,
        devices: [
          device(1, 'sending'),
          device(2, 'configured'),
          device(3, 'partly', 'the login was refused'),
          device(4, 'not_seen', 'it is not known'),
        ],
      }),
    })
    const cells = w.findAll('tbody tr').map((row) => row.findAll('td')[3].text())
    expect(cells).toEqual([
      'Sending the settings',
      'Configured',
      'Some settings did not arrive: the login was refused',
      expect.stringMatching(
        /^Not seen on your network\. Check the Wi-Fi password, and that this server can reach that network\.\s+Look again$/,
      ),
    ])
  })
})

// ginsys/shelly-manager#1190
describe('a configured device whose model lacks a setting', () => {
  it('says which one was left out', async () => {
    const w = await show({
      session: session({ devices: [device(1, 'configured', 'not on this model: LED Indicator')] }),
    })

    expect(w.findAll('tbody tr')[0].findAll('td')[3].text()).toBe('Configured: not on this model: LED Indicator')
  })
})

// ginsys/shelly-manager#1131
describe('a session that reserves addresses', () => {
  const LABEL = 'Reserve an address for each device'
  const DROPPED =
    'This session reserves no addresses: an older server started it. Stop it and start again when the update is over.'
  const box = (w: VueWrapper) => w.findAll('label.check').find((l) => l.text() === LABEL)
  const startWith = async (answer: SessionAnswer, tick: boolean) => {
    vi.mocked(startSession).mockResolvedValue(answer)
    const w = await show({ session: null, canReserve: true })
    if (tick) await box(w)!.find('input').setValue(true)
    vi.mocked(getSession).mockResolvedValue(answer)
    await w.find('form').trigger('submit')
    await flushPromises()
    return w
  }

  it('offers the choice only where the server has a router, off at first', async () => {
    const without = await show()
    expect(box(without)).toBeUndefined()
    without.unmount()

    const w = await show({ session: null, canReserve: true })
    expect((box(w)!.find('input').element as HTMLInputElement).checked).toBe(false)
    expect(w.text()).toContain(
      'For each new reservation the DHCP service of the router restarts for a moment, which also puts into effect ' +
        'what somebody saved there and did not apply.',
    )
  })

  it.each([true, false])('starts as chosen: %s', async (tick) => {
    const w = await startWith({ session: session({ reserve: tick }) }, tick)
    expect(startSession).toHaveBeenCalledWith(7, false, tick)
    expect(w.text().includes('Reserves an address for each device.')).toBe(tick)
    expect(w.text()).not.toContain(DROPPED)
  })

  // An older server drops the field in silence.
  it.each([undefined, false])('says that a started session reserves nothing, answered %s', async (reserve) => {
    const w = await startWith({ session: session({ reserve }) }, true)
    expect(w.text()).toContain(DROPPED)

    vi.mocked(getSession).mockResolvedValue({ session: session({ id: 2 }) })
    await pass(10_000)
    expect(w.text()).not.toContain(DROPPED)
  })

  // A poll that an older server answers has no canReserve: the choice of the person stays theirs.
  it('keeps a ticked box and sends it, also where a later read names no router', async () => {
    const w = await show({ session: null, canReserve: true })
    await box(w)!.find('input').setValue(true)
    vi.mocked(getSession).mockResolvedValue({ session: null })
    await pass(60_000)
    expect((box(w)!.find('input').element as HTMLInputElement).checked).toBe(true)

    vi.mocked(startSession).mockResolvedValue({ session: session() })
    vi.mocked(getSession).mockResolvedValue({ session: session() })
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(startSession).toHaveBeenCalledWith(7, false, true)
    expect(w.text()).toContain(DROPPED)
  })

  it('says on each row how the reservation ended', async () => {
    const w = await show({
      session: session({
        running: false,
        devices: [{ ...device(1, 'configured'), reservation: 'Reserved address: 192.0.2.50.' }, device(2, 'failed')],
      }),
    })
    const lines = w.findAll('tbody tr').map((row) => row.find('[data-testid="reservation"]'))
    expect(lines.map((line) => line.exists() && line.text())).toEqual(['Reserved address: 192.0.2.50.', false])
  })

  // The one sentence that concerns every device in the house. The server says which rows, not their text.
  it('shows a row as a warning where the DHCP service can be down', async () => {
    const row = (id: number, dhcpDown?: boolean) => ({ ...device(id, 'done'), reservation: 'A sentence.', dhcpDown })
    const w = await show({ session: session({ running: false, devices: [row(1, true), row(2)] }) })
    const lines = w.findAll('[data-testid="reservation"]')
    expect(lines.map((line) => line.classes().filter((c) => c !== 'reservation'))).toEqual([['warning'], ['help-text']])
  })
})

// ginsys/shelly-manager#1124
describe('what is changed for one device', () => {
  const asked = (more: Record<string, unknown> = {}) => ({
    session: session({ asks: true, devices: [device(1, 'asking'), device(2, 'asking')], ...more }),
  })
  const rows = (w: VueWrapper) => w.findAll('tbody tr')
  const fields = (w: VueWrapper) => w.find('[data-testid="device-choice"]')
  const field = (w: VueWrapper, label: string) => {
    const id = fields(w).findAll('label').find((l) => l.text() === label)!.attributes('for')
    return fields(w).find(`#${id}`)
  }
  const press = async (w: VueWrapper, row: number, text: string) => {
    await rows(w)[row].findAll('button').find((b) => b.text() === text)!.trigger('click')
    await flushPromises()
  }
  const opened = async () => {
    const w = await show(asked())
    await press(w, 0, 'Change for this device')
    return w
  }
  const value = (w: VueWrapper, label: string) => (field(w, label).element as HTMLInputElement).value

  it('is closed at first, and Set up then takes the template as it is', async () => {
    const w = await show(asked())
    expect(fields(w).exists()).toBe(false)
    await press(w, 0, 'Change for this device')
    expect(fields(w).text()).toContain('An empty field is as in the template.')
    await press(w, 0, 'Set up')
    expect(setUp).toHaveBeenLastCalledWith(1)
    expect(setUpWith).not.toHaveBeenCalled()
  })

  it('keeps what is typed through a read and sends it with Set up', async () => {
    const w = await opened()
    await field(w, 'Name').setValue('Made-up lamp')
    await field(w, 'Template').setValue(7)
    await field(w, 'Wi-Fi network').setValue('OtherNet')
    await field(w, 'Wi-Fi password').setValue('other-made-up-password')
    await field(w, 'Login name').setValue('admin')
    await field(w, 'Login password').setValue('typed-made-up-login')
    for (const label of ['Wi-Fi password', 'Login password'])
      expect(field(w, label).attributes('type')).toBe('password')
    await pass(10_000)
    expect(value(w, 'Name')).toBe('Made-up lamp')

    await press(w, 0, 'Set up')
    expect(setUpWith).toHaveBeenLastCalledWith(1, {
      name: 'Made-up lamp',
      templateId: 7,
      wifiName: 'OtherNet',
      wifiPassword: 'other-made-up-password',
      loginName: 'admin',
      loginPassword: 'typed-made-up-login',
    })
    expect(setUp).not.toHaveBeenCalled()
  })

  it('shows a refusal under the row and keeps the fields', async () => {
    const w = await opened()
    await field(w, 'Wi-Fi password').setValue('short')
    vi.mocked(setUpWith).mockRejectedValue(
      Object.assign(new Error('400'), {
        response: { status: 400, data: { success: false, error: { message: 'The Wi-Fi password is too short.' } } },
      }),
    )
    await press(w, 0, 'Set up')
    expect(fields(w).text()).toContain('The Wi-Fi password is too short.')
    expect(w.find('[data-testid="session-error"]').exists()).toBe(false)
    expect(value(w, 'Wi-Fi password')).toBe('short')
  })

  it('says of an older server that it cannot take the values', async () => {
    const w = await opened()
    await field(w, 'Name').setValue('Made-up lamp')
    vi.mocked(setUpWith).mockRejectedValue(Object.assign(new Error('404'), { response: { status: 404 } }))
    await press(w, 0, 'Set up')
    expect(fields(w).text()).toContain(
      'This server cannot change them for one device yet. Try again when the update is over.',
    )
  })

  it.each([
    ['the row leaves Waiting for you', { devices: [device(1, 'setting_up'), device(2, 'asking')] }],
    ['the session ends', { running: false }],
  ])('drops what was typed when %s', async (_name, after) => {
    const w = await opened()
    await field(w, 'Wi-Fi password').setValue('other-made-up-password')
    vi.mocked(getSession).mockResolvedValue(asked(after))
    await pass(10_000)
    expect(fields(w).exists()).toBe(false)

    vi.mocked(getSession).mockResolvedValue(asked())
    await pass(60_000)
    await press(w, 0, 'Change for this device')
    expect(value(w, 'Wi-Fi password')).toBe('')
  })

  it('says on a row that what was typed for it was removed', async () => {
    const removed = (id: number, state: string, reason?: string) => ({ ...device(id, state, reason), typedRemoved: true })
    const w = await show({
      session: session({
        devices: [removed(1, 'failed', 'no answer'), removed(2, 'not_seen'), device(3, 'failed', 'no answer')],
      }),
    })
    expect(rows(w).map((row) => row.text().includes('What you typed for this device was removed.'))).toEqual([
      true,
      true,
      false,
    ])
  })

  it('says why a device waits again', async () => {
    const w = await show(asked({ devices: [device(1, 'asking', 'There is no such template.')] }))
    expect(rows(w)[0].text()).toContain('Waiting for you: There is no such template.')
  })
})

// ginsys/shelly-manager#1123
describe('the devices set up lately', () => {
  const setUp = (deviceId: number, more: Record<string, unknown> = {}) => ({
    deviceId,
    name: `shellyplug-s-00000${deviceId}`,
    hostname: `shellyplug-s-00000${deviceId}`,
    model: 'SHPLG-S',
    state: 'configured' as const,
    updatedAt: `2026-01-02T10:00:0${deviceId}Z`,
    ...more,
  })
  const answer = (...devicesSetUp: ReturnType<typeof setUp>[]) =>
    ({ session: session({ running: false }), devicesSetUp }) as SessionAnswer
  const saved = (id: number, name: string) => ({ id, name, updated_at: '2026-01-02T11:00:00Z' }) as any
  const rows = (w: VueWrapper) => w.findAll('[data-testid="set-up"] tbody tr')
  const field = (w: VueWrapper, row: number) => rows(w)[row].find('input')
  const value = (w: VueWrapper, row: number) => (field(w, row).element as HTMLInputElement).value
  const submit = async (w: VueWrapper, row: number) => {
    await rows(w)[row].find('form').trigger('submit')
    await flushPromises()
  }

  it('lists them with their names and says where the name is kept', async () => {
    const w = await show(answer(setUp(2, { state: 'partly', hostname: '' }), setUp(1)))
    expect(w.text()).toContain('Devices set up lately')
    expect(w.text()).toContain('The name is kept in Shelly Manager. The device and its host name stay as they are.')
    expect([value(w, 0), value(w, 1)]).toEqual(['shellyplug-s-000002', 'shellyplug-s-000001'])
    expect(rows(w)[0].findAll('td').slice(1, 4).map((td) => td.text())).toEqual([
      'Not known',
      'SHPLG-S',
      'Some settings did not arrive',
    ])
    expect(rows(w)[1].findAll('td')[3].text()).toBe('Configured')
    expect(rows(w)[0].find('router-link-stub').attributes('to')).toBe('/devices/2')
    expect(button(w, 'Save')).toBeUndefined()
  })

  it('is not there without a device, also in the answer of an older server', async () => {
    let w = await show({ session: session(), devicesSetUp: [] } as SessionAnswer)
    expect(w.find('[data-testid="set-up"]').exists()).toBe(false)
    w.unmount()
    w = await show({ session: session() })
    expect(w.find('[data-testid="set-up"]').exists()).toBe(false)
  })

  it('saves the name over the version the typing started on, and nothing else', async () => {
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('Kitchen plug')
    vi.mocked(getSession).mockResolvedValue(answer(setUp(1, { updatedAt: '2026-01-02T10:30:00Z' })))
    await pass(60_000)
    vi.mocked(updateDevice).mockResolvedValue(saved(1, 'Kitchen plug'))
    vi.mocked(getSession).mockResolvedValue(answer(setUp(1, { name: 'Kitchen plug' })))
    const focus = vi.spyOn(field(w, 0).element as HTMLInputElement, 'focus')
    await submit(w, 0)
    expect(focus).toHaveBeenCalled()
    expect(updateDevice).toHaveBeenCalledWith('1', { name: 'Kitchen plug', updated_at: '2026-01-02T10:00:01Z' })
    expect(value(w, 0)).toBe('Kitchen plug')
    expect(button(w, 'Save')).toBeUndefined()
  })

  it('keeps a saved name when an older read ends after the save', async () => {
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('Kitchen plug')
    let late: (a: SessionAnswer) => void = () => {}
    vi.mocked(getSession)
      .mockImplementationOnce(() => new Promise((resolve) => { late = resolve }))
      .mockRejectedValue(new Error('no'))
    await pass(60_000)
    vi.mocked(updateDevice).mockResolvedValue(saved(1, 'Kitchen plug'))
    // Somebody who looks elsewhere after Enter: no new read replaces the one under way.
    setVisibility('hidden')
    await submit(w, 0)
    late(answer(setUp(1)))
    await flushPromises()
    expect(value(w, 0)).toBe('Kitchen plug')
  })

  it('keeps typed texts over a read and over the save of another row', async () => {
    const w = await show(answer(setUp(2), setUp(1)))
    await field(w, 0).setValue('Hall plug')
    await field(w, 1).setValue('Kitchen plug')
    vi.mocked(getSession).mockResolvedValue(answer(setUp(3), setUp(2), setUp(1)))
    await pass(60_000)
    expect([value(w, 1), value(w, 2)]).toEqual(['Hall plug', 'Kitchen plug'])
    vi.mocked(updateDevice).mockResolvedValue(saved(2, 'Hall plug'))
    vi.mocked(getSession).mockResolvedValue(answer(setUp(3), setUp(2, { name: 'Hall plug' }), setUp(1)))
    await submit(w, 1)
    expect([value(w, 1), value(w, 2)]).toEqual(['Hall plug', 'Kitchen plug'])
    expect(updateDevice).toHaveBeenCalledTimes(1)
  })

  it('keeps the text after a refusal for a newer record, and Cancel shows the present name', async () => {
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('Kitchen plug')
    vi.mocked(updateDevice).mockRejectedValue(
      Object.assign(new Error('Reload it and try again.'), { response: { status: 409 } }),
    )
    vi.mocked(getSession).mockResolvedValue(answer(setUp(1, { name: 'shellyplug-s-123456' })))
    await submit(w, 0)
    expect(getSession).toHaveBeenCalledTimes(2)
    expect(value(w, 0)).toBe('Kitchen plug')
    expect(rows(w)[0].find('[role="alert"]').text()).toBe(
      'The device changed while you typed. Press Cancel to see its present name, then type the name again.',
    )
    await field(w, 0).setValue('Kitchen plug 2')
    expect(rows(w)[0].find('[role="alert"]').exists()).toBe(true)
    const focus = vi.spyOn(field(w, 0).element as HTMLInputElement, 'focus')
    await button(w, 'Cancel')!.trigger('click')
    expect(focus).toHaveBeenCalled()
    expect(value(w, 0)).toBe('shellyplug-s-123456')
    expect(rows(w)[0].find('[role="alert"]').exists()).toBe(false)
  })

  it('says why a save failed and sends it again on the next press', async () => {
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('Kitchen plug')
    vi.mocked(updateDevice).mockRejectedValueOnce(new Error('the server is busy'))
    await submit(w, 0)
    expect(rows(w)[0].find('[role="alert"]').text()).toBe('the server is busy')
    expect(value(w, 0)).toBe('Kitchen plug')
    vi.mocked(updateDevice).mockResolvedValue(saved(1, 'Kitchen plug'))
    await submit(w, 0)
    expect(updateDevice).toHaveBeenCalledTimes(2)
    expect(rows(w)[0].find('[role="alert"]').exists()).toBe(false)
  })

  it('keeps a text until its save is answered: no Cancel or Escape meanwhile', async () => {
    const w = await show(answer(setUp(1)))
    let done!: (device: any) => void
    vi.mocked(updateDevice).mockReturnValue(new Promise((resolve) => (done = resolve)))
    await field(w, 0).setValue('Kitchen plug')
    await submit(w, 0)
    expect(button(w, 'Cancel')!.attributes('disabled')).toBeDefined()
    await field(w, 0).trigger('keydown.esc')
    expect(value(w, 0)).toBe('Kitchen plug')
    expect(button(w, 'Saving...')).toBeDefined()
    done(saved(1, 'Kitchen plug'))
    await flushPromises()
    expect(button(w, 'Cancel')).toBeUndefined()
  })

  it('sends no empty name', async () => {
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('  ')
    await submit(w, 0)
    expect(updateDevice).not.toHaveBeenCalled()
    expect(rows(w)[0].find('[role="alert"]').text()).toBe('Enter a name.')
  })

  it('shows a host name that arrives in a field nobody typed in', async () => {
    const w = await show(answer(setUp(1, { name: 'shelly-made-up', hostname: '' })))
    vi.mocked(getSession).mockResolvedValue(answer(setUp(1)))
    await pass(60_000)
    expect(value(w, 0)).toBe('shellyplug-s-000001')
  })

  it('says a failed save in the app notice when the page was left', async () => {
    let refuse: (e: Error) => void = () => {}
    vi.mocked(updateDevice).mockImplementation(() => new Promise((_, reject) => { refuse = reject }))
    const w = await show(answer(setUp(1)))
    await field(w, 0).setValue('Kitchen plug')
    await rows(w)[0].find('form').trigger('submit')
    await rows(w)[0].find('form').trigger('submit')
    expect(updateDevice).toHaveBeenCalledTimes(1)
    w.unmount()
    wrapper = undefined
    refuse(new Error('no save'))
    await flushPromises()
    expect(notice.value).not.toBeNull()
  })
})

describe('reading the session', () => {
  it.each([
    ['every 10 seconds while one runs', { session: session() }, 10_000],
    ['every 60 seconds otherwise', { session: null }, 60_000],
    [
      'every 10 seconds while a device waits after the end',
      { session: session({ running: false, devices: [device(3, 'done')] }) },
      10_000,
    ],
  ])('%s', async (_name, answer, ms) => {
    await show(answer)
    await pass(ms - 1)
    expect(getSession).toHaveBeenCalledTimes(1)
    await pass(1)
    expect(getSession).toHaveBeenCalledTimes(2)
  })

  it('stops while the page is hidden and reads at once on return', async () => {
    await show({ session: session() })
    setVisibility('hidden')
    await pass(120_000)
    expect(getSession).toHaveBeenCalledTimes(1)
    setVisibility('visible')
    await flushPromises()
    expect(getSession).toHaveBeenCalledTimes(2)
  })

  it('stops when the page is left, also with a read under way', async () => {
    let answer: (a: SessionAnswer) => void = () => {}
    const w = await show({ session: session() })
    vi.mocked(getSession).mockImplementation(() => new Promise((resolve) => { answer = resolve }))
    await pass(10_000)
    w.unmount()
    wrapper = undefined
    answer({ session: session() })
    await flushPromises()
    expect(vi.getTimerCount()).toBe(0)
    await pass(120_000)
    expect(getSession).toHaveBeenCalledTimes(2)
  })

  it('keeps the last answer when a read fails, and says that it may be old', async () => {
    const w = await show({ session: session() })
    vi.mocked(getSession).mockRejectedValue(new Error('no'))
    await pass(10_000)
    expect(w.find('[data-testid="session-unread"]').text()).toContain('may be old')
    expect(w.text()).toContain('Session running since')
  })

  it('waits as long as a refused read says, also over a return to the page', async () => {
    await show({ session: session() })
    vi.mocked(getSession).mockRejectedValue(
      Object.assign(new Error('429'), { response: { data: { meta: { retry_after: 900 } } } }),
    )
    await pass(10_000)
    setVisibility('hidden')
    setVisibility('visible')
    await pass(889_000)
    expect(getSession).toHaveBeenCalledTimes(2)
    await pass(11_000)
    expect(getSession).toHaveBeenCalledTimes(3)
  })

  it('takes only the answer of the latest read', async () => {
    const w = await show({ session: session() })
    const late: ((a: SessionAnswer) => void)[] = []
    vi.mocked(getSession).mockImplementation(() => new Promise((resolve) => { late.push(resolve) }))
    await pass(10_000)
    setVisibility('visible')
    await flushPromises()
    late[1]({ session: session({ templateName: 'newer' }) })
    late[0]({ session: session({ templateName: 'older' }) })
    await flushPromises()
    expect(w.text()).toContain('Template: newer')
  })
})
