import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import MainLayout from '@/layouts/MainLayout.vue'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import * as configNewApi from '@/api/configNew'
import { getStoredDeviceConfig, getTypedReading, readDeviceSettings } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import { TemplateSaveError } from '@/api/templates'
import { afterApply, readSettingsOf } from '@/components/devices/settingsReads'
import { notice, dismissNotice } from '@/composables/useNotice'
import { forgetReads, write } from './deviceTabs'

vi.mock('@/api/deviceConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/deviceConfig')>()),
  getStoredDeviceConfig: vi.fn(),
  getTypedReading: vi.fn(),
  readDeviceSettings: vi.fn(),
}))
vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getConfigSchema: vi.fn(),
}))
vi.mock('@/api/configNew', () => ({
  getDeviceTemplatesNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  setDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
  applyDeviceConfigNew: vi.fn(),
  deleteDeviceOverridesNew: vi.fn(),
}))

// ginsys/shelly-manager#1067: "Save and send to device" and what the page says came of a send. Every device,
// address and password here is made up, and nothing leaves the test.
const api = vi.mocked(configNewApi)
enableAutoUnmount(afterEach)

const field = (type: string, more: Record<string, unknown> = {}) => ({ type, 'x-applicable': true, ...more })
const schema = {
  type: 'object',
  'x-device-type': 'SHSW-25',
  'x-apply-supported': true,
  properties: {
    wifi: { type: 'object', title: 'Wi-Fi', properties: {
      ssid: field('string', { title: 'Network name' }),
      password: field('string', { format: 'password', title: 'Password' }),
    } },
    mqtt: { type: 'object', title: 'MQTT', properties: {
      enable: field('boolean', { title: 'Enabled' }),
      server: field('string', { title: 'Server' }),
      port: field('integer', { title: 'Port' }),
      user: field('string', { title: 'User' }),
      id: field('string', { title: 'Client id' }),
    } },
  },
} as unknown as ConfigSchema

const SAVED = { mqtt: { enable: true, server: 'broker.example' } }
const PATHS = ['wifi.ssid', 'wifi.password', 'mqtt.enable', 'mqtt.server', 'mqtt.port', 'mqtt.user', 'mqtt.id']
const line = (path: string, more: Record<string, unknown> = {}) => ({ path, state: 'same', set: 'x', device: 'x', ...more })
const READ_AT = '2026-12-01T10:00:00Z'

let saved: Record<string, any>
let pending: boolean
let comparison: Record<string, unknown>

const ok = { success: true, applied_count: 2, failed_count: 0 }
const refusal = (status: number, message: string) =>
  Object.assign(new Error('Request failed'), { isAxiosError: true, response: { status, data: { error: { message } } } })

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  forgetReads()
  dismissNotice()
  saved = JSON.parse(JSON.stringify(SAVED))
  pending = false
  comparison = { read_at: READ_AT, differs: 0, lines: PATHS.map((path) => line(path)) }
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(null)
  vi.mocked(getTypedReading).mockResolvedValue({ configuration: {}, since_before: null } as never)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  api.getDeviceTemplatesNew.mockResolvedValue({ templates: [], template_ids: [] } as never)
  api.getDeviceOverridesNew.mockImplementation(async () => ({ overrides: JSON.parse(JSON.stringify(saved)) }) as never)
  api.getDesiredConfigNew.mockImplementation(async () =>
    ({ config: {}, sources: {}, inherited: {}, inherited_sources: {}, comparison }) as never)
  api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: !pending, pending_changes: pending }) as never)
  api.setDeviceOverridesNew.mockImplementation(async (_id, body) => {
    saved = JSON.parse(JSON.stringify(body))
    pending = true
    return { overrides: saved } as never
  })
  api.applyDeviceConfigNew.mockResolvedValue(ok as never)
})
afterEach(() => {
  vi.restoreAllMocks()
})

async function mountTab() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      // As the app mounts it: the layout makes the page anew when the device changes.
      { path: '/devices/:id', component: DeviceSettingsTab, meta: { devicePage: true } },
      { path: '/elsewhere/:id', component: { template: '<p />' } },
    ],
  })
  router.push('/devices/7')
  await router.isReady()
  // The test setup replaces document.body.appendChild, so `attachTo: document.body` would attach nothing.
  const host = document.createElement('div')
  document.body.append(host)
  const wrapper = mount(MainLayout, {
    global: { plugins: [router], stubs: { RouterLink: true } },
    attachTo: host,
  })
  await flushPromises()
  return { wrapper, router }
}

type Page = VueWrapper<any>
async function type(wrapper: Page, path: string, value: string) {
  const toggle = wrapper.get(`[data-group="${path.split('.')[0]}"] button.toggle`)
  if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
  await wrapper.get(`tr[data-path="${path}"] [data-cell="set"]`).get('input, select').setValue(value)
  await flushPromises()
}
const at = (wrapper: Page, id: string) => wrapper.find(`[data-testid="${id}"]`)
async function press(wrapper: Page, id = 'save-and-send') {
  await wrapper.get(`[data-testid="${id}"]`).trigger('click')
  await flushPromises()
}
const end = (wrapper: Page) => at(wrapper, 'apply-result')

// A request that stays open until the test answers it.
function holdApply() {
  let answer: (result: unknown) => void = () => {}
  api.applyDeviceConfigNew.mockImplementation(() => new Promise((resolve) => { answer = resolve }) as never)
  return (result: unknown) => answer(result)
}
function holdSave() {
  let release: () => void = () => {}
  api.setDeviceOverridesNew.mockImplementation((_id, body) => new Promise((resolve) => {
    release = () => {
      saved = JSON.parse(JSON.stringify(body))
      pending = true
      resolve({ overrides: saved } as never)
    }
  }) as never)
  return () => release()
}

// One open change, and the button pressed.
async function saveAndSend() {
  const mounted = await mountTab()
  await type(mounted.wrapper, 'mqtt.server', 'other.example')
  await press(mounted.wrapper)
  return mounted
}

describe('Save and send to device (ginsys/shelly-manager#1067)', () => {
  it('offers Discard, Save only and Save and send, the last as the main one', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    const buttons = at(wrapper, 'change-bar').findAll('button')
    expect(buttons.map((b) => b.text())).toEqual(['Discard', 'Save only', 'Save and send to device'])
    expect(buttons.map((b) => b.classes().includes('primary'))).toEqual([false, false, true])
    // Each is reached by Tab, in this order.
    expect(buttons.map((b) => (b.element as HTMLButtonElement).tabIndex)).toEqual([0, 0, 0])
  })

  it('sends only after the save has ended, and asks nothing', async () => {
    const confirm = vi.spyOn(window, 'confirm')
    const release = holdSave()
    const { wrapper } = await saveAndSend()
    expect(api.applyDeviceConfigNew).not.toHaveBeenCalled()

    release()
    await flushPromises()

    expect(api.applyDeviceConfigNew).toHaveBeenCalledTimes(1)
    expect(confirm).not.toHaveBeenCalled()
    expect(end(wrapper).text()).toContain('Saved here and sent to the device. What the device shows matches.')
    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalled()
  })

  it('says that it is saved and on its way, with the send off', async () => {
    pending = true
    holdApply()
    const { wrapper } = await saveAndSend()

    expect(at(wrapper, 'sending').text()).toBe('Saved here. Sending to the device...')
    expect(at(wrapper, 'send-to-device').attributes('disabled')).toBeDefined()
    expect(at(wrapper, 'apply-off-why').exists()).toBe(false)
  })

  it('sends nothing where the server refused the save', async () => {
    api.setDeviceOverridesNew.mockRejectedValue(new TemplateSaveError('Validation failed', [{ path: 'mqtt.server', message: 'no such host' }]))
    const { wrapper } = await saveAndSend()

    expect(api.applyDeviceConfigNew).not.toHaveBeenCalled()
    expect(at(wrapper, 'override-save-errors').text()).toContain('no such host')
    expect(at(wrapper, 'save-and-send').attributes('disabled')).toBeUndefined()
  })

  it('sends nothing where the saved overrides changed meanwhile', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    saved = { mqtt: { server: 'elsewhere.example' } }

    await press(wrapper)

    expect(api.setDeviceOverridesNew).not.toHaveBeenCalled()
    expect(api.applyDeviceConfigNew).not.toHaveBeenCalled()
    expect(at(wrapper, 'overrides-stale').exists()).toBe(true)
  })

  it.each([
    ['a refusal before anything is written', refusal(422, 'Apply is not supported for this device.'),
      'failed', 'Saved here. Not sent to the device: Apply is not supported for this device.'],
    ['a refusal that proves nothing', refusal(409, 'Another send is running'),
      'unconfirmed', 'Saved here. Not known whether the device took it: Another send is running.'],
    ['no answer', Object.assign(new Error('timeout of 130000ms exceeded'), { isAxiosError: true }),
      'unconfirmed', 'Saved here. Not known whether the device took it: no answer came back.'],
  ])('says what came of %s', async (_name, error, kind, text) => {
    api.applyDeviceConfigNew.mockRejectedValue(error)
    const { wrapper } = await saveAndSend()

    expect(end(wrapper).attributes('data-kind')).toBe(kind)
    expect(end(wrapper).text()).toContain(text)
    expect(end(wrapper).text()).not.toContain('sent to the device.')
  })

  // "Did not answer" says that nothing was sent: the device is not asked again and its reading is not old.
  it('does not read a silent device, and keeps its reading as it was', async () => {
    api.applyDeviceConfigNew.mockRejectedValue(Object.assign(new Error('Request failed'), { isAxiosError: true,
      response: { status: 504, data: { error: { message: 'The device did not answer. Nothing was sent to it.',
        details: 'no_answer' } } } }))
    afterApply.value.set(7, { note: 'Read before an earlier send.' })
    const { wrapper } = await saveAndSend()

    expect(end(wrapper).text()).toContain('Saved here. Not sent to the device: the device did not answer.')
    expect(vi.mocked(readDeviceSettings)).not.toHaveBeenCalled()
    expect(afterApply.value.get(7)?.note).toBe('Read before an earlier send.')
  })

  it('reads the device, and marks its reading as old, after a send that may have written', async () => {
    api.applyDeviceConfigNew.mockRejectedValue(refusal(504, 'The device did not finish in time.'))
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}))
    await saveAndSend()

    expect(vi.mocked(readDeviceSettings)).toHaveBeenCalledTimes(1)
    expect(afterApply.value.get(7)?.note).toBe('Read before the last send, reading again...')
  })

  it('shows what the device did not take, and the warnings of the server', async () => {
    api.applyDeviceConfigNew.mockResolvedValue({
      success: false, applied_count: 1, failed_count: 1,
      failures: ['mqtt: the device refused it'], warnings: ['Device reboot required to take effect'],
      requires_reboot: true,
    } as never)
    const { wrapper } = await saveAndSend()

    expect(end(wrapper).text()).toContain('Saved here. The device did not confirm all of it:')
    expect(end(wrapper).findAll('li').map((li) => li.text())).toEqual(['mqtt: the device refused it'])
    expect(at(wrapper, 'send-warning').text()).toBe('Device reboot required to take effect')
  })

  it('keeps the end through a refresh, and drops it on Dismiss', async () => {
    const { wrapper } = await saveAndSend()

    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
    await flushPromises()
    expect(end(wrapper).exists()).toBe(true)

    await press(wrapper, 'apply-result-dismiss')
    expect(end(wrapper).exists()).toBe(false)
    // What was sent is not said to be "not on the device yet" again.
    expect(at(wrapper, 'saved-here').exists()).toBe(false)
  })

  // A value saved elsewhere is not a change the person made: what came of the send still stands.
  it('keeps the end where a refresh brings another saved value', async () => {
    const { wrapper } = await saveAndSend()
    saved = { mqtt: { enable: true, server: 'third.example' } }

    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
    await flushPromises()

    const server = wrapper.get<HTMLInputElement>('tr[data-path="mqtt.server"] [data-cell="set"] input')
    expect(server.element.value).toBe('third.example')
    expect(end(wrapper).exists()).toBe(true)
  })

  it('drops the end on the next change', async () => {
    const { wrapper } = await saveAndSend()

    await type(wrapper, 'mqtt.server', 'third.example')

    expect(end(wrapper).exists()).toBe(false)
  })

  it('announces the end once', async () => {
    const { wrapper } = await saveAndSend()

    const said = wrapper.findAll('[role="status"]').filter((node) => node.text().includes('Saved here'))
    expect(said).toHaveLength(1)
  })

  it('takes the focus to the foot when pressed', async () => {
    holdApply()
    const { wrapper } = await saveAndSend()

    expect(document.activeElement).toBe(wrapper.get('section.foot').element)
  })

  it('makes one save and one send of two quick presses', async () => {
    pending = true
    holdApply()
    const release = holdSave()
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    const button = wrapper.get<HTMLButtonElement>('[data-testid="save-and-send"]').element

    button.click()
    button.click()
    await flushPromises()
    release()
    await flushPromises()

    expect(api.setDeviceOverridesNew).toHaveBeenCalledTimes(1)
    expect(api.applyDeviceConfigNew).toHaveBeenCalledTimes(1)
    // The second press must not end the first one: the send is still on its way, so nothing says why it would be off.
    expect(at(wrapper, 'sending').exists()).toBe(true)
    expect(at(wrapper, 'apply-off-why').exists()).toBe(false)
  })

  it('is off while the device is read, and says why', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}))

    void readSettingsOf('7')
    await flushPromises()

    expect(at(wrapper, 'save-and-send').attributes('disabled')).toBeDefined()
    expect(at(wrapper, 'send-off-why').text()).toBe('Off until the read of the device is done.')
    expect(at(wrapper, 'save-overrides').attributes('disabled')).toBeUndefined()
  })

  it('does not send where a read of the device started during the save', async () => {
    const release = holdSave()
    const { wrapper } = await saveAndSend()
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}))
    void readSettingsOf('7')

    release()
    await flushPromises()

    expect(api.applyDeviceConfigNew).not.toHaveBeenCalled()
    expect(end(wrapper).text()).toContain('Saved here. Not sent: the device is being read.')
    expect(at(wrapper, 'saved-here').exists()).toBe(false)
  })

  it('sends to the device it was pressed for, and names it, after a move to another device', async () => {
    const release = holdSave()
    const { wrapper, router } = await saveAndSend()

    await router.push('/devices/8')
    await flushPromises()
    release()
    await flushPromises()

    expect(api.applyDeviceConfigNew.mock.calls.map((call) => call[0])).toEqual(['7'])
    expect(notice.value?.context?.resourceId).toBe('7')
    expect(notice.value?.message).toContain('Saved here and sent to the device.')
    expect(end(wrapper).exists()).toBe(false)
    expect(at(wrapper, 'sending').exists()).toBe(false)
  })

  it('does not put the other device into its loading state for a send that starts after the move', async () => {
    holdApply()
    const release = holdSave()
    const { wrapper, router } = await saveAndSend()
    await router.push('/devices/8')
    await flushPromises()

    release()
    await flushPromises()

    expect(api.applyDeviceConfigNew).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).not.toContain('Loading...')
  })

  it('shows the saved value, and then the outcome, after a visit to another device and back', async () => {
    const answer = holdApply()
    const release = holdSave()
    const { wrapper, router } = await saveAndSend()
    await router.push('/devices/8')
    await flushPromises()
    await router.push('/devices/7')
    await flushPromises()

    release()
    await flushPromises()

    const toggle = wrapper.get('[data-group="mqtt"] button.toggle')
    if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
    expect(wrapper.get<HTMLInputElement>('tr[data-path="mqtt.server"] input').element.value).toBe('other.example')

    pending = false
    answer(ok)
    await flushPromises()

    expect(at(wrapper, 'send-to-device').exists()).toBe(false)
    expect(at(wrapper, 'app-notice').text()).toContain('Saved here and sent to the device.')
  })

  it('shows the saved value where the person left before the save was written', async () => {
    holdApply()
    const { wrapper, router } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    // The read that checks for a change elsewhere stays open, so the write starts after the move.
    let check: () => void = () => {}
    api.getDeviceOverridesNew.mockImplementationOnce(() => new Promise((resolve) => {
      check = () => resolve({ overrides: JSON.parse(JSON.stringify(saved)) } as never)
    }) as never)
    await press(wrapper)
    await router.push('/devices/8')
    await flushPromises()
    await router.push('/devices/7')
    await flushPromises()

    check()
    await flushPromises()

    const toggle = wrapper.get('[data-group="mqtt"] button.toggle')
    if (toggle.attributes('aria-expanded') === 'false') await toggle.trigger('click')
    expect(wrapper.get<HTMLInputElement>('tr[data-path="mqtt.server"] input').element.value).toBe('other.example')
  })

  it('reads nothing for a page that was left, also where the next one has the same id', async () => {
    const release = holdSave()
    const { router } = await saveAndSend()
    await router.push('/elsewhere/7')
    await flushPromises()
    const reads = api.getConfigStatusNew.mock.calls.length

    release()
    await flushPromises()

    expect(api.getConfigStatusNew).toHaveBeenCalledTimes(reads)
  })

  it('drops an end that arrived over open changes at the next edit', async () => {
    const answer = holdApply()
    const { wrapper } = await saveAndSend()
    await type(wrapper, 'mqtt.server', 'third.example')
    answer(ok)
    await flushPromises()
    expect(end(wrapper).exists()).toBe(true)

    await type(wrapper, 'mqtt.server', 'fourth.example')

    expect(end(wrapper).exists()).toBe(false)
  })

  it('drops an end at an edit that undoes the last open change', async () => {
    const answer = holdApply()
    const { wrapper } = await saveAndSend()
    await type(wrapper, 'mqtt.server', 'third.example')
    answer(ok)
    await flushPromises()
    expect(end(wrapper).exists()).toBe(true)

    await type(wrapper, 'mqtt.server', 'other.example')

    expect(end(wrapper).exists()).toBe(false)
  })

  it('shows no typed password at its end', async () => {
    api.applyDeviceConfigNew.mockRejectedValue(refusal(400, 'Invalid configuration'))
    saved = { ...SAVED, wifi: { password: '********' } }
    comparison = { read_at: READ_AT, differs: 0, lines: [line('wifi.password', { state: 'not_checked', secret: true, set: '********', device: undefined })] }
    const { wrapper } = await mountTab()
    await type(wrapper, 'wifi.password', 'hunter2-made-up')

    await press(wrapper)

    expect(end(wrapper).exists()).toBe(true)
    expect(wrapper.html().replace(/ value="[^"]*"/g, '')).not.toContain('hunter2')
    expect(notice.value?.message ?? '').not.toContain('hunter2')
  })
})

describe('what a send writes beside the changes (ginsys/shelly-manager#1067)', () => {
  const differing = () => {
    comparison = { read_at: READ_AT, differs: PATHS.length, lines: PATHS.map((path) => line(path, { state: 'differs', device: 'y' })) }
  }
  const also = (wrapper: Page) => at(wrapper, 'also-sent').text()

  it('names at most five settings that differ on the device, and counts the rest', async () => {
    differing()
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    expect(also(wrapper)).toContain(`By the reading of ${new Date(READ_AT).toLocaleString()}, also sent, because it differs on the device now: `)
    expect(also(wrapper).split(' › ')).toHaveLength(6)
    expect(also(wrapper)).toContain(', and 1 more.')
    expect(also(wrapper)).not.toContain('MQTT › Server')
  })

  it('warns where a setting that goes along is how the device joins the network', async () => {
    comparison = { read_at: READ_AT, differs: 1, lines: [line('wifi.ssid', { state: 'differs', device: 'y' })] }
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    expect(at(wrapper, 'network-warning').text()).toContain('This changes how the device joins your network.')

    await press(wrapper, 'save-overrides')

    expect(at(wrapper, 'send-network-warning').text()).toContain('cuts the device off from Shelly Manager')
    expect(at(wrapper, 'send-writes').text()).toBe('Writes everything set here that the device has.')
  })

  it.each([
    ['says nothing of a saved Wi-Fi password the device already took', false, false],
    ['warns of a saved Wi-Fi password while something saved here was not sent', true, true],
  ])('%s', async (_name, unsent, warned) => {
    pending = unsent
    saved = { ...SAVED, wifi: { password: '********' } }
    comparison = { read_at: READ_AT, differs: 0, lines: [line('wifi.password', { state: 'not_checked', secret: true, set: '********', device: undefined }), line('mqtt.server')] }
    const { wrapper } = await mountTab()

    await type(wrapper, 'mqtt.server', 'other.example')

    expect(at(wrapper, 'network-warning').exists()).toBe(warned)
    if (warned) expect(at(wrapper, 'network-warning').text()).toContain('Wi-Fi settings set here are sent too.')
  })

  it('warns of an unsent Wi-Fi password that neither the schema nor the reading names', async () => {
    pending = true
    saved = { ...SAVED, wifi: { password: '********' } }
    comparison = { read_at: READ_AT, differs: 0, lines: [line('mqtt.server')] }
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('no schema'))

    const { wrapper } = await mountTab()

    expect(at(wrapper, 'send-network-warning').text()).toContain('Wi-Fi settings set here are sent too.')
  })

  it('says that an inherited setting without a comparison line is written too', async () => {
    // Every path has its line but the inherited one, so no other setting can be the uncompared one.
    api.getDesiredConfigNew.mockResolvedValue({
      config: {}, sources: {}, inherited: { mqtt: { user: 'house' } }, inherited_sources: {},
      comparison: { read_at: READ_AT, differs: 0, lines: PATHS.filter((path) => path !== 'mqtt.user').map((path) => line(path)) },
    } as never)
    const { wrapper } = await mountTab()

    await type(wrapper, 'mqtt.server', 'other.example')

    expect(also(wrapper)).toContain('Settings that could not be compared are written too.')
  })

  it('says that it is not known where the device was not read', async () => {
    comparison = { read_at: '', differs: 0, lines: [], reason: 'The device has not been read.' }
    saved = { wifi: { ssid: 'Cellar' } }
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    expect(also(wrapper)).toBe('What else differs on the device is not known. Everything set here that the device has is sent.')
    expect(at(wrapper, 'network-warning').text()).toContain('Wi-Fi settings set here are sent too.')
  })

  it('says that it is not known while the device is read', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    vi.mocked(readDeviceSettings).mockReturnValue(new Promise(() => {}))

    await press(wrapper, 'settings-read')

    expect(also(wrapper)).toBe('What else differs on the device is not known. Everything set here that the device has is sent.')
  })

  it('says that it is not known where the read after a send failed', async () => {
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('offline'))
    await press(wrapper)

    await type(wrapper, 'mqtt.server', 'third.example')

    expect(also(wrapper)).toContain('What else differs on the device is not known.')
  })

  it('says that a saved setting without a comparison line is written too', async () => {
    comparison = { read_at: READ_AT, differs: 0, lines: [line('mqtt.port', { state: 'not_set', set: undefined })] }
    const { wrapper } = await mountTab()
    await write(wrapper, { mqtt: { ...SAVED.mqtt, port: 8883 } })

    expect(also(wrapper)).toContain('Settings that could not be compared are written too.')
  })

  it('does not say that nothing is set here while a value is saved', async () => {
    comparison = { read_at: READ_AT, differs: 0, lines: [line('mqtt.port', { state: 'not_set', set: undefined })] }
    const { wrapper } = await mountTab()

    expect(at(wrapper, 'settings-summary').text()).not.toContain('Nothing is set here.')
  })
})

describe('settings the device does not have (ginsys/shelly-manager#1107)', () => {
  const leftOut = () => {
    comparison = {
      read_at: READ_AT, differs: 0, not_sent: { settings: ['Port'], firmware: '1.5.6' },
      lines: [line('mqtt.server'), line('mqtt.port', { state: 'not_checked', why: 'not_reported', set: 8883, device: undefined })],
    }
  }

  it('says before a send which are not sent, and offers no send for them alone', async () => {
    leftOut()
    const { wrapper } = await mountTab()
    await wrapper.get('[data-group="mqtt"] button.toggle').trigger('click')

    expect(at(wrapper, 'settings-not-sent').text()).toContain('is not sent: Port. Its firmware is 1.5.6')
    expect(wrapper.get('tr[data-path="mqtt.port"] [data-cell="state"]').text()).toBe('Not sent')
    expect(wrapper.get('tr[data-path="mqtt.port"] [data-cell="device"]').text()).toBe('Not on this device')
    expect(at(wrapper, 'settings-summary').text()).not.toContain('not checked')
    expect(at(wrapper, 'send-to-device').exists()).toBe(false)
  })

  it('does not promise that a send writes everything set here', async () => {
    leftOut()
    comparison = { ...comparison!, differs: 1, lines: [line('mqtt.server', { state: 'differs', device: 'y' })] }
    const { wrapper } = await mountTab()

    expect(at(wrapper, 'send-writes').text()).toBe('Writes everything set here that the device has.')
    expect(at(wrapper, 'settings-apply-will').text()).toContain('Send to device writes everything set here that the device has.')
  })

  it('does not count them as settings a send writes unseen', async () => {
    leftOut()
    saved = { mqtt: { server: 'broker.example', port: 8883 } }
    const { wrapper } = await mountTab()
    await type(wrapper, 'mqtt.server', 'other.example')

    expect(at(wrapper, 'change-bar').text()).not.toContain('could not be compared')
  })

  it('offers the send, with the network warning, where the device differs although nothing is pending', async () => {
    comparison = { read_at: READ_AT, differs: 1, lines: [line('wifi.ssid', { state: 'differs', device: 'y' })] }
    const { wrapper } = await mountTab()

    expect(at(wrapper, 'send-to-device').attributes('disabled')).toBeUndefined()
    expect(at(wrapper, 'send-writes').text()).toBe('Writes everything set here that the device has.')
    expect(at(wrapper, 'send-network-warning').text()).toContain('This changes how the device joins your network.')
    expect(at(wrapper, 'settings-apply-will').text()).toContain('Send to device writes everything set here that the device has.')
  })

  it('warns of a saved Wi-Fi password where another setting differs and nothing is pending', async () => {
    saved = { ...SAVED, wifi: { password: '********' } }
    comparison = { read_at: READ_AT, differs: 1, lines: [line('mqtt.server', { state: 'differs', device: 'y' })] }
    const { wrapper } = await mountTab()

    expect(at(wrapper, 'send-network-warning').text()).toContain('Wi-Fi settings set here are sent too.')
  })
})

describe('Send to device without an open change (ginsys/shelly-manager#1067)', () => {
  it('asks nothing, saves nothing and says what came of it', async () => {
    pending = true
    const confirm = vi.spyOn(window, 'confirm')
    const answer = holdApply()
    const { wrapper } = await mountTab()

    await press(wrapper, 'send-to-device')
    expect(at(wrapper, 'sending').text()).toBe('Sending to the device...')
    answer(ok)
    await flushPromises()

    expect(confirm).not.toHaveBeenCalled()
    expect(api.setDeviceOverridesNew).not.toHaveBeenCalled()
    expect(end(wrapper).text()).toContain('Sent to the device. What the device shows matches.')
    expect(end(wrapper).text()).not.toContain('Saved here')
  })
})
