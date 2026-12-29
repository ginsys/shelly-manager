import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceDetailPage from '../DevicePage.vue'
import { settingsReads } from '../../components/devices/settingsReads'

vi.mock('../../api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: () => false,
  updateDeviceAuth: vi.fn(),
}))
vi.mock('../../api/deviceConfig', () => ({ readDeviceSettings: vi.fn() }))
vi.mock('../../api/configNew', () => ({ getDesiredConfigNew: () => Promise.resolve({}) }))
vi.mock('../../api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy, updateDevice } from '../../api/devices'
import { readDeviceSettings } from '../../api/deviceConfig'
import { getDeviceCapabilities } from '../../api/typedConfig'

const device = {
  id: 7,
  ip: '10.0.0.7',
  mac: 'AA',
  type: 'SHSW-1',
  name: 'Plug',
  firmware: '',
  status: 'online',
  last_seen: '',
  settings: '{}',
}

// Opening the page reads the device. That read ends at once here and is not counted, nor are the reads of the
// record up to then: these tests are of the button.
async function openPage() {
  vi.mocked(readDeviceSettings).mockResolvedValueOnce()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/devices', component: { render: () => null } },
      { path: '/devices/:id', component: DeviceDetailPage },
    ],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } } })
  await flushPromises()
  vi.mocked(readDeviceSettings).mockClear()
  vi.mocked(getDevice).mockClear()
  return wrapper
}

const failed = (status: number, details?: string) => ({
  response: { status, data: { success: false, error: { code: 'X', message: 'x', details } } },
})

const could = 'The settings could not be read'

// The running reads are kept outside the page, so they live on from one test to the next.
enableAutoUnmount(afterEach)

describe('DeviceDetailPage "Read settings from device"', () => {
  beforeEach(() => {
    settingsReads.value.clear()
    vi.resetAllMocks()
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  it('keeps what is typed as the name, and saves it over the record it was opened on', async () => {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    // Opening the page reads the record three times, the last one after its read of the settings.
    vi.mocked(getDevice).mockResolvedValueOnce({ ...device, updated_at: 'before' })
      .mockResolvedValueOnce({ ...device, updated_at: 'before' })
      .mockResolvedValueOnce({ ...device, updated_at: 'before' })
      .mockResolvedValue({ ...device, updated_at: 'after' })
    const wrapper = await openPage()

    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await wrapper.get('[data-testid="this-device"] input').setValue('Kitchen')
    finish()
    await flushPromises()

    expect((wrapper.get('[data-testid="this-device"] input').element as HTMLInputElement).value).toBe('Kitchen')
    await wrapper.get('[data-testid="this-device"] form').trigger('submit')
    await flushPromises()
    expect(vi.mocked(updateDevice)).toHaveBeenCalledWith('7', { name: 'Kitchen', updated_at: 'before' })
  })

  it('keeps one device reading while the read of another ends', async () => {
    const finish: Record<number, () => void> = {}
    vi.mocked(readDeviceSettings).mockImplementation((id) => new Promise<void>((resolve) => { finish[Number(id)] = resolve }))
    vi.mocked(getDevice).mockImplementation(async (id) => ({ ...device, id: Number(id) }))
    const wrapper = await openPage()
    const button = () => wrapper.get('[data-testid="read-settings"]')
    await button().trigger('click')

    await wrapper.vm.$router.push('/devices/8')
    await wrapper.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()
    await button().trigger('click')
    finish[7]()
    await flushPromises()

    expect(button().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Reading the settings from the device…')
  })

  it('reads once while a read runs, says so, and then re-reads the device', async () => {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    const wrapper = await openPage()
    const button = wrapper.get('[data-testid="read-settings"]')

    await button.trigger('click')
    await button.trigger('click')
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledTimes(1)
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledWith(7)
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Reading the settings from the device…')

    finish()
    await flushPromises()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Settings were read from the device.')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['a login is needed', failed(502, 'login_needed'),
      `${could}: a login is needed. Enter it under Login on the Overview tab.`],
    ['the configured login is refused', failed(502, 'login_refused'),
      `${could}: the login was refused. Enter this device's own login under Login on the Overview tab.`],
    ['the saved login is refused', failed(502, 'stored_login_refused'),
      `${could}: the saved login was refused. Change it under Login on the Overview tab.`],
    ['no answer', failed(504, 'no_answer'), `${could}: no answer.`],
    ['the base template cannot be read', failed(500, 'base_template_unreadable'),
      `${could}: the base template could not be read.`],
    ['any other failure', failed(500, 'read_failed'), `${could}.`],
    ['a failure without a reason', new Error('network'), `${could}.`],
    ['another device or no MAC', failed(409, 'read_failed'),
      `${could}: this record has no MAC address, or another device answers at its address. ` +
      'Without a MAC address, first check that the record\'s address is still this device\'s. ' +
      'If it is not, delete the record on the Devices page, which also deletes its stored login and settings, and search again. ' +
      'Otherwise "Search for devices" on the Devices page corrects the record.'],
    ['the request deadline passed', failed(408),
      'Reading the settings took too long. It can still finish. Wait a little before you press the button again.'],
  ])('says why: %s', async (_name, failure, sentence) => {
    vi.mocked(readDeviceSettings).mockRejectedValue(failure)
    const wrapper = await openPage()

    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe(sentence)
    // A failed read may have saved a login too, so the record is read again.
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(1)
  })

  // ginsys/shelly-manager#1044: that a read runs is known outside the page.
  it('stays off for a person who comes back during the read, and reads the device when it ends', async () => {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    const wrapper = await openPage()
    await wrapper.get('[data-testid="read-settings"]').trigger('click')

    vi.mocked(getDevice).mockClear()
    await wrapper.vm.$router.push('/devices')
    await flushPromises()
    expect(vi.mocked(getDevice)).not.toHaveBeenCalled()
    await wrapper.vm.$router.push('/devices/7')
    await flushPromises()
    const button = wrapper.get('[data-testid="read-settings"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledTimes(1)

    vi.mocked(getDevice).mockClear()
    finish()
    await flushPromises()
    expect(button.attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Settings were read from the device.')
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(1)
  })

  it('keeps the record when the settings read ends before the first read of the returned page', async () => {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    const wrapper = await openPage()
    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await wrapper.vm.$router.push('/devices')

    let answer!: () => void
    vi.mocked(getDevice)
      .mockReset()
      .mockImplementationOnce(() => new Promise((resolve) => { answer = () => resolve({ ...device }) }))
      .mockRejectedValue(new Error('down'))
    await wrapper.vm.$router.push('/devices/7')
    finish()
    await flushPromises()
    answer()
    await flushPromises()

    // The button is on only for a record that loaded.
    expect(wrapper.get('[data-testid="read-settings"]').attributes('disabled')).toBeUndefined()
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(3)
  })

  // A return visit whose first read is held, after the settings read has ended.
  async function returnBeforeTheFirstRead() {
    let finish!: () => void
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise<void>((resolve) => { finish = resolve }))
    const wrapper = await openPage()
    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await wrapper.vm.$router.push('/devices')

    const answers: (() => void)[] = []
    const held = () => new Promise<typeof device>((resolve) => { answers.push(() => resolve({ ...device })) })
    vi.mocked(getDevice)
      .mockReset()
      .mockImplementationOnce(held)
      .mockImplementationOnce(held)
      .mockRejectedValue(new Error('down'))
    await wrapper.vm.$router.push('/devices/7')
    finish()
    await flushPromises()
    return { wrapper, answers }
  }

  it('leaves the record to a Refresh pressed before the first read answered', async () => {
    const { wrapper, answers } = await returnBeforeTheFirstRead()
    await wrapper.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    answers[0]()
    await flushPromises()
    answers[1]()
    await flushPromises()

    expect(wrapper.get('[data-testid="read-settings"]').attributes('disabled')).toBeUndefined()
    // The page's own read, the Refresh, the one that follows the Refresh's live reads, and the one that
    // follows the Refresh's read of the settings.
    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(4)
  })

  it('reads nothing more for a page left before its first read answered', async () => {
    const { wrapper, answers } = await returnBeforeTheFirstRead()
    await wrapper.vm.$router.push('/devices')
    answers[0]()
    await flushPromises()

    expect(vi.mocked(getDevice)).toHaveBeenCalledTimes(1)
  })

  it('shows no result of an earlier visit', async () => {
    vi.mocked(readDeviceSettings).mockResolvedValue()
    const wrapper = await openPage()
    await wrapper.get('[data-testid="read-settings"]').trigger('click')
    await flushPromises()

    await wrapper.vm.$router.push('/devices')
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}))
    await wrapper.vm.$router.push('/devices/7')
    await flushPromises()

    // The return visit reads the device itself, and says nothing of the read before.
    expect(wrapper.get('[data-testid="read-settings-result"]').text()).toBe('Reading the settings from the device…')
  })

  it('offers no edit and no read of a record that could not be loaded', async () => {
    vi.mocked(getDevice).mockRejectedValue(new Error('down'))
    const wrapper = await openPage()

    expect(wrapper.find('[data-testid="this-device"] input').exists()).toBe(false)
    expect(wrapper.get('[data-testid="read-settings"]').attributes('disabled')).toBeDefined()
  })
})
