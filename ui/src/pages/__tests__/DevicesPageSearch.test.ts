import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import DevicesPage from '../DevicesPage.vue'
import { listDevices } from '@/api/devices'
import api from '@/api/client'
import { startDeviceSearch, type DeviceSearch } from '@/api/discovery'
import { getPasswordsToEnter } from '@/api/passwords'
import type { Device } from '@/api/types'

vi.mock('@/api/devices', () => ({
  listDevices: vi.fn(),
  createDevice: vi.fn(),
  updateDevice: vi.fn(),
  deleteDevice: vi.fn(),
  controlDevice: vi.fn(),
  isAbortError: () => false
}))
vi.mock('@/api/client', () => ({ default: { get: vi.fn(), post: vi.fn() } }))
vi.mock('@/api/passwords', () => ({
  getPasswordsToEnter: vi.fn().mockResolvedValue({ places: [], storedReadable: false })
}))

const MARKER = 'marker-password-1030'

function device(id: number, name: string): Device {
  return {
    id,
    name,
    ip: `10.0.0.${id}`,
    mac: `AA:BB:CC:DD:EE:0${id}`,
    type: 'SHSW-1',
    firmware: '1.0.0',
    status: 'online',
    last_seen: '2026-11-18T20:00:00Z'
  }
}

const list = (items: Device[]) => ({ items, meta: { pagination: { total_pages: 1, has_next: false } } }) as any
const answer = (data: unknown) => ({ data: { success: true, data } }) as any

function search(over: Partial<DeviceSearch> = {}): DeviceSearch {
  return {
    status: 'never',
    networks: ['192.0.2.0/24'],
    configured_networks: ['192.0.2.0/24'],
    found: 0,
    new: 0,
    read: 0,
    timed_out: false,
    problems: [],
    ...over
  }
}

const Nothing = defineComponent({ setup: () => () => null })
const RouterLinkStub = defineComponent({
  setup(_, { slots }) {
    return () => h('span', slots.default?.())
  }
})

let mounted: VueWrapper | null = null

async function mountPage() {
  mounted = mount(DevicesPage, {
    global: { stubs: { BulkOperationsDialog: Nothing, SortIcon: Nothing, RouterLink: RouterLinkStub } }
  })
  await flushPromises()
  return mounted
}

const text = (w: VueWrapper) => w.text().replace(/\s+/g, ' ')

// ginsys/shelly-manager#1220: the list of passwords to enter again names devices.
describe('the passwords to enter after a delete', () => {
  it('are read again', async () => {
    setActivePinia(createPinia())
    vi.stubGlobal('confirm', () => true)
    vi.mocked(listDevices).mockResolvedValue(list([device(1, 'Alpha')]))
    vi.mocked(api.get).mockResolvedValue(answer(search()))
    const w = await mountPage()
    vi.mocked(getPasswordsToEnter).mockClear()

    await w.get('button[title="Delete"]').trigger('click')
    await flushPromises()

    expect(getPasswordsToEnter).toHaveBeenCalledTimes(1)
    // A bulk operation can end a line too: a check of past devices that logs in saves the login.
    w.findComponent(Nothing).vm.$emit('complete')
    await flushPromises()
    expect(getPasswordsToEnter).toHaveBeenCalledTimes(2)
    w.unmount()
    mounted = null
    vi.unstubAllGlobals()
  })
})

// ginsys/shelly-manager#1153
describe('a record without an address', () => {
  it('reads Not known in the list, and its problem line has no empty address', async () => {
    vi.mocked(listDevices).mockResolvedValue(list([{ ...device(1, 'Alpha'), ip: '' }]))
    const problems = [{ device_id: 1, name: 'Alpha', ip: '', reason: 'no_address' as const }]
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done', found: 1, read: 1, problems })))

    const w = await mountPage()

    expect(w.get('tbody').text()).toContain('Not known')
    expect(w.get('[data-testid="device-status"]').text()).toBe('address not known')
    expect(w.get('[data-testid="search-problems"]').text().replace(/\s+/g, ' ')).toBe('Alpha: the address is not known')
  })

  it('has ON and OFF off, and says why', async () => {
    vi.mocked(listDevices).mockResolvedValue(list([{ ...device(1, 'Alpha'), ip: '' }]))

    const w = await mountPage()

    for (const label of ['ON', 'OFF']) {
      const button = w.get('tbody').findAll('button').find((b) => b.text() === label)!
      expect(button.attributes('disabled'), label).toBeDefined()
      expect(button.attributes('title'), label).toBe(
        'The address of this device is not known. Search for devices to find it.')
    }
  })
})

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  vi.mocked(listDevices).mockReset().mockResolvedValue(list([device(1, 'Alpha')]))
  vi.mocked(api.get).mockReset().mockResolvedValue(answer(search()))
  vi.mocked(api.post).mockReset().mockResolvedValue(answer({ already_running: false }))
})

afterEach(() => {
  mounted?.unmount()
  mounted = null
  vi.useRealTimers()
})

describe('Devices page: search for devices', () => {
  // ginsys/shelly-manager#1205: the host name has a column of its own, also where it is the name.
  it('shows each host name in its column, as text', async () => {
    vi.mocked(listDevices).mockResolvedValue(list([
      { ...device(1, 'Porch light'), hostname: '<b>porch</b>' },
      { ...device(2, 'kettle-plug'), hostname: 'kettle-plug' },
      device(3, 'Workshop fan'),
    ]))

    const w = await mountPage()

    expect(w.findAll('[data-testid="device-hostname"]').map((e) => e.text())).toEqual(['<b>porch</b>', 'kettle-plug', '-'])
    expect(w.find('tbody b').exists()).toBe(false)
    expect(w.get('[data-testid="device-search"]').attributes('placeholder')).toContain('host name, description')
  })

  // ginsys/shelly-manager#1125: the window names the base template whose login a search tries. The
  // state is read again when it opens: the template can have been marked since.
  it('says that the login of the base template is tried, by its name alone', async () => {
    const sentence =
      'A device that asks for a login and has none saved gets the one you enter here first, ' +
      'then the one of the base template "Home".'
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    await flushPromises()
    expect(text(w)).not.toContain('base template')

    await w.get('[data-testid="search-dialog"] button[type="button"]').trigger('click')
    vi.mocked(api.get).mockResolvedValue(answer(search({ base_login_template: 'Home' })))
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="search-base-login"]').text()).toBe(sentence)

    // A name read before is not shown where the window cannot read it again.
    await w.get('[data-testid="search-dialog"] button[type="button"]').trigger('click')
    vi.mocked(api.get).mockRejectedValue(new Error('offline'))
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="search-base-login"]').exists()).toBe(false)
  })

  it('runs a search and shows the new device without a reload', async () => {
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    expect(text(w)).toContain('Shelly Manager searches these networks: 192.0.2.0/24.')

    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'running', phase: 'reading', found: 2, read: 1 })))
    await w.get('[data-testid="search-password"]').setValue(MARKER)
    await w.get('[data-testid="search-dialog"]').trigger('submit')
    await flushPromises()

    expect(api.post).toHaveBeenCalledWith('/discover', { username: 'admin', password: MARKER })
    expect(w.find('[data-testid="search-dialog"]').exists()).toBe(false)
    expect(text(w)).toContain('Searching for devices on 192.0.2.0/24…')
    expect(text(w)).toContain('Reading device settings: 1 of 2.')
    expect(w.get('[data-testid="search-devices-btn"]').attributes('disabled')).toBeDefined()

    vi.mocked(listDevices).mockResolvedValue(list([device(1, 'Alpha'), device(2, 'Bravo')]))
    vi.mocked(api.get).mockResolvedValue(
      answer(
        search({
          status: 'done',
          ended_at: '2026-12-25T12:00:00Z',
          found: 2,
          new: 1,
          read: 2,
          timed_out: true,
          problems: [{ device_id: 2, name: 'Bravo', ip: '10.0.0.2', reason: 'login_refused' }]
        })
      )
    )
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(text(w)).toContain('2 devices found, 1 new.')
    expect(text(w)).toContain('Settings were read for 1 device.')
    expect(text(w)).toContain('Settings could not be read for 1 device:')
    expect(text(w)).toContain('Bravo (10.0.0.2): the login was refused')
    expect(text(w)).toContain('1 device still needs a login. Search again with its password.')
    expect(text(w)).toContain('The search ran out of time. Some addresses were not searched.')
    expect(w.findAll('[data-testid="device-row"]')).toHaveLength(2)

    // Nothing runs: the page no longer asks every two seconds, only once a minute.
    const asked = vi.mocked(api.get).mock.calls.length
    await vi.advanceTimersByTimeAsync(10000)
    expect(vi.mocked(api.get).mock.calls.length).toBe(asked)

    // The password stays nowhere in the browser.
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    expect((w.get('[data-testid="search-password"]').element as HTMLInputElement).value).toBe('')
    expect(JSON.stringify({ ...localStorage })).not.toContain(MARKER)
    expect(JSON.stringify({ ...sessionStorage })).not.toContain(MARKER)
    expect(window.location.href).not.toContain(MARKER)
    expect(w.html()).not.toContain(MARKER)
  })

  it('shows a running search and its end to somebody who comes back', async () => {
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'running', phase: 'scanning' })))
    const w = await mountPage()
    expect(text(w)).toContain('Searching for devices on 192.0.2.0/24…')

    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'stopped' })))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(text(w)).toContain('The last search stopped before it finished. Start it again.')
  })

  it.each([
    ['every read failed', 1, 'Settings were read for 0 devices.'],
    ['nothing was found', 0, null]
  ])('says what was read when %s', async (_, found, line) => {
    const problems = found ? [{ device_id: 1, name: 'Alpha', ip: '10.0.0.1', reason: 'no_answer' as const }] : []
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done', found, read: found, problems })))
    const w = await mountPage()
    if (line) expect(text(w)).toContain(line)
    else expect(w.find('[data-testid="search-read"]').exists()).toBe(false)
  })

  it('says that the login was not used when a search already ran', async () => {
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    vi.mocked(api.post).mockResolvedValue(answer({ already_running: true }))
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'running', phase: 'scanning' })))
    await w.get('[data-testid="search-password"]').setValue(MARKER)
    await w.get('[data-testid="search-dialog"]').trigger('submit')
    await flushPromises()
    expect(text(w)).toContain('A search was already running. The login you entered was not used.')

    // The notice stays when that search ends.
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done' })))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(text(w)).toContain('no devices found.')
    expect(text(w)).toContain('The login you entered was not used.')
  })

  it('shows the search that runs after the answer to its start was lost', async () => {
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    vi.mocked(api.post).mockRejectedValue(new Error('Network Error'))
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'running', phase: 'scanning' })))
    await w.get('[data-testid="search-dialog"]').trigger('submit')
    await flushPromises()
    expect(text(w)).toContain('Searching for devices on 192.0.2.0/24…')
    expect(text(w)).toContain('Network Error')
  })

  it('reloads the list for a search that ended before the lost answer to its start', async () => {
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    vi.mocked(api.post).mockRejectedValue(new Error('Network Error'))
    // The read after the failed start fails too, and the next one finds the search done.
    vi.mocked(api.get).mockRejectedValue(new Error('Network Error'))
    await w.get('[data-testid="search-dialog"]').trigger('submit')
    await flushPromises()
    const before = vi.mocked(listDevices).mock.calls.length
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done' })))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(vi.mocked(listDevices).mock.calls.length).toBe(before + 1)
  })

  it('drops the unused-login line when a new search is submitted', async () => {
    const w = await mountPage()
    const submit = async () => {
      await w.get('[data-testid="search-devices-btn"]').trigger('click')
      await w.get('[data-testid="search-password"]').setValue(MARKER)
      await w.get('[data-testid="search-dialog"]').trigger('submit')
      await flushPromises()
    }
    vi.mocked(api.post).mockResolvedValue(answer({ already_running: true }))
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done' })))
    await submit()
    expect(text(w)).toContain('The login you entered was not used.')
    vi.mocked(api.post).mockRejectedValue(new Error('Network Error'))
    await submit()
    expect(text(w)).not.toContain('The login you entered was not used.')
  })

  it('lists a found device that could not be saved, without a link', async () => {
    const problems = ['10.0.0.8', '10.0.0.9'].map((ip) => ({ device_id: 0, name: 'plug', ip, reason: 'not_saved' as const }))
    vi.mocked(api.get).mockResolvedValue(answer(search({ status: 'done', found: 3, read: 3, problems })))
    const w = await mountPage()
    expect(text(w)).toContain('Settings were read for 1 device.')
    expect(text(w)).toContain('plug (10.0.0.8): could not be saved. See the server log.')
    expect(text(w)).toContain('plug (10.0.0.9): could not be saved. See the server log.')
    expect(w.get('[data-testid="search-problems"]').findComponent(RouterLinkStub).exists()).toBe(false)
  })

  const checking = (over: Partial<DeviceSearch> = {}) =>
    answer(search({ kind: 'check', status: 'running', phase: 'checking', found: 40, read: 12, ...over }))
  const pressCheck = async (w: VueWrapper) => {
    await w.get('[data-testid="check-devices-btn"]').trigger('click')
    await flushPromises()
  }
  const disabled = (w: VueWrapper, button: string) => w.get(`[data-testid="${button}"]`).attributes('disabled')

  it('checks all devices, says how far it is and what it did, and loads the list again', async () => {
    const w = await mountPage()
    expect(api.post).not.toHaveBeenCalled()

    vi.mocked(api.get).mockResolvedValue(checking())
    await pressCheck(w)

    expect(api.post).toHaveBeenCalledWith('/devices/check')
    expect(text(w)).toContain('Checking devices: 12 of 40.')
    expect(disabled(w, 'check-devices-btn')).toBeDefined()
    expect(disabled(w, 'search-devices-btn')).toBeDefined()

    const loads = vi.mocked(listDevices).mock.calls.length
    const ended_at = '2026-12-25T12:00:00Z'
    const problems = [{ device_id: 1, name: 'Alpha', ip: '10.0.0.1', reason: 'no_answer' as const }]
    vi.mocked(api.get).mockResolvedValue(checking({ status: 'done', phase: undefined, ended_at, read: 40, problems }))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    const at = new Date(ended_at).toLocaleString()
    expect(text(w)).toContain(`Last check finished ${at}: 39 of 40 devices checked. 1 could not be checked.`)
    expect(text(w)).not.toContain('Last search')
    expect(w.find('[data-testid="search-problems"]').exists()).toBe(false)
    expect(vi.mocked(listDevices).mock.calls.length).toBe(loads + 1)
    expect(disabled(w, 'check-devices-btn')).toBeUndefined()
  })

  it.each([
    [1, '1 of 1 device checked.'],
    [0, 'no devices to check.']
  ])('says the end of a check of %i devices', async (found, words) => {
    vi.mocked(api.get).mockResolvedValue(checking({ status: 'done', found, read: found, ended_at: '2026-12-25T12:00:00Z' }))
    const w = await mountPage()
    expect(text(w)).toContain(words)
    expect(text(w)).not.toContain('could not be checked')
  })

  // ginsys/shelly-manager#1169: "Check now" in the bulk window starts the check the page shows.
  it('checks exactly the devices that the bulk window names', async () => {
    const Dialog = defineComponent({ name: 'BulkOperationsDialog', emits: ['check'], setup: () => () => null })
    mounted = mount(DevicesPage, {
      global: { stubs: { BulkOperationsDialog: Dialog, SortIcon: Nothing, RouterLink: RouterLinkStub } }
    })
    await flushPromises()
    vi.mocked(api.get).mockResolvedValue(checking({ found: 1, read: 0 }))

    mounted.getComponent(Dialog).vm.$emit('check', [1])
    await flushPromises()

    expect(api.post).toHaveBeenCalledWith('/devices/check', { device_ids: [1] })
    expect(text(mounted)).toContain('Checking devices: 0 of 1.')
  })

  // ginsys/shelly-manager#1169: a check of the ticked devices keeps what the check of all devices said.
  const ofSome = (found: number, problems: DeviceSearch['problems'] = []) =>
    checking({
      status: 'done',
      some_devices: true,
      found,
      read: found,
      problems,
      ended_at: '2026-12-25T12:05:00Z',
      last_check: { ended_at: '2026-12-25T12:00:00Z', found: 40, problems: 1 }
    })
  const some = new Date('2026-12-25T12:05:00Z').toLocaleString()
  const all = new Date('2026-12-25T12:00:00Z').toLocaleString()

  it('says what a check of the ticked devices did, and under it what the last check of all did', async () => {
    const problems = [{ device_id: 1, name: 'Alpha', ip: '10.0.0.1', reason: 'no_answer' as const }]
    vi.mocked(api.get).mockResolvedValue(ofSome(3, problems))

    const w = await mountPage()

    expect(text(w)).toContain(
      `Check of the ticked devices finished ${some}: 2 of 3 devices checked. 1 could not be checked. ` +
        `Last check of all devices finished ${all}: 39 of 40 devices checked. 1 could not be checked.`)
  })

  it('says that none of the ticked devices exists any more', async () => {
    vi.mocked(api.get).mockResolvedValue(ofSome(0))

    const w = await mountPage()

    expect(text(w)).toContain('None of the ticked devices exists any more. Nothing was checked.')
    expect(text(w)).not.toContain('0 of 0')
    expect(text(w)).toContain(`Last check of all devices finished ${all}`)
  })

  it('shows a running check to somebody who comes back, and that it stopped', async () => {
    vi.mocked(api.get).mockResolvedValue(checking())
    const w = await mountPage()
    expect(text(w)).toContain('Checking devices: 12 of 40.')

    vi.mocked(api.get).mockResolvedValue(checking({ status: 'stopped' }))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(text(w)).toContain('The last check stopped before it finished. Start it again.')
  })

  it.each([
    ['search', 'A search for devices was running, so the check did not start.'],
    ['check', 'A check was already running.']
  ] as const)('says that a %s already ran when the check was pressed', async (kind, words) => {
    const w = await mountPage()
    vi.mocked(api.post).mockResolvedValue(answer({ already_running: true }))
    vi.mocked(api.get).mockResolvedValue(answer(search({ kind, status: 'running' })))
    await pressCheck(w)
    expect(text(w)).toContain(words)
  })

  it('says that a check runs when a search was started during it', async () => {
    const w = await mountPage()
    await w.get('[data-testid="search-devices-btn"]').trigger('click')
    vi.mocked(api.post).mockResolvedValue(answer({ already_running: true }))
    vi.mocked(api.get).mockResolvedValue(checking())
    await w.get('[data-testid="search-password"]').setValue(MARKER)
    await w.get('[data-testid="search-dialog"]').trigger('submit')
    await flushPromises()
    expect(text(w)).toContain('A check of the devices was running, so the search did not start.')
    expect(text(w)).toContain('The login you entered was not used.')
  })

  it.each(['button', 'R key'])('reads the last check again on a refresh by %s', async (how) => {
    const w = await mountPage()
    vi.mocked(api.get).mockResolvedValue(checking({ status: 'done', found: 3, read: 3, ended_at: '2026-12-25T12:00:00Z' }))

    if (how === 'button') await w.get('[data-testid="refresh-btn"]').trigger('click')
    else window.dispatchEvent(new KeyboardEvent('keydown', { key: 'r' }))
    await flushPromises()

    expect(text(w)).toContain('3 of 3 devices checked.')
  })

  // A check that ended elsewhere can have ended after the refresh read its list.
  it.each([
    ['that ended unseen', '2026-12-25T12:00:00Z', 2],
    ['it has already shown', '2026-12-24T12:00:00Z', 1]
  ])('loads the list once more after a refresh only for a run %s', async (_, ended_at, more) => {
    const done = (at: string) => checking({ status: 'done', found: 1, read: 1, ended_at: at })
    vi.mocked(api.get).mockResolvedValue(done('2026-12-24T12:00:00Z'))
    const w = await mountPage()
    const loads = vi.mocked(listDevices).mock.calls.length
    vi.mocked(api.get).mockResolvedValue(done(ended_at))

    await w.get('[data-testid="refresh-btn"]').trigger('click')
    await flushPromises()

    expect(vi.mocked(listDevices).mock.calls.length).toBe(loads + more)
  })

  it('says why the check did not start', async () => {
    const w = await mountPage()
    vi.mocked(api.post).mockRejectedValue(new Error('Network Error'))
    await pressCheck(w)
    expect(w.get('[role="alert"]').text()).toBe('Network Error')
  })

  it('keeps the password out of the error of a failed start', async () => {
    vi.mocked(api.post).mockRejectedValue(
      Object.assign(new Error('Request failed with status code 500'), {
        config: { data: JSON.stringify({ password: MARKER }) }
      })
    )
    const error = await startDeviceSearch('admin', MARKER).catch((e) => e)
    expect(error.message).toBe('Request failed with status code 500')
    expect(JSON.stringify({ ...error })).not.toContain(MARKER)
  })
})
