import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceDetailPage from '../DeviceDetailPage.vue'
import DeviceForm from '../../components/devices/DeviceForm.vue'

vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: vi.fn(() => false),
  updateDeviceAuth: vi.fn(),
}))
vi.mock('@/api/deviceConfig', () => ({ detectConfigDrift: vi.fn(), readDeviceSettings: vi.fn() }))
vi.mock('@/api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy, updateDevice } from '../../api/devices'
import { detectConfigDrift } from '../../api/deviceConfig'
import { getDeviceCapabilities } from '../../api/typedConfig'

const device = {
  id: 7,
  ip: '192.0.2.25',
  mac: '020000ABCD01',
  type: 'Smart Plug',
  name: 'Hall plug',
  firmware: '',
  status: 'online',
  last_seen: '',
  updated_at: 'before',
  settings: '{"model":"SHPLG-S","auth_user":"example-user"}',
}

const notice = 'This changes the entry in Shelly Manager. Nothing is sent to the device.'

async function openDialog() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } } })
  await flushPromises()
  await wrapper.get('button[title="Edit Device"]').trigger('click')
  const dialog = () => wrapper.get('.modal-dialog')
  return { wrapper, dialog }
}

type Page = Awaited<ReturnType<typeof openDialog>>

async function save({ dialog }: Page) {
  await dialog().get('form').trigger('submit')
  await flushPromises()
}

// A mounted page keeps a refresh timer, which must not call into a later test.
enableAutoUnmount(afterEach)

// ginsys/shelly-manager#1063: the dialog edits what the device list edits, and never the record's JSON.
describe('DeviceDetailPage edit dialog', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    // The page logs each failed live read; these tests fail them on purpose.
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(detectConfigDrift).mockRejectedValue(new Error('none'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  it('has the fields of the device list and no notes field', async () => {
    const { dialog } = await openDialog()

    expect(dialog().text()).not.toContain('Notes')
    expect(dialog().find('textarea').exists()).toBe(false)
    expect(dialog().findAll('label').map((l) => dialog().find(`#${l.attributes('for')}`).exists())).toEqual([true, true, true, true])
  })

  it('says that only the entry in Shelly Manager changes', async () => {
    const { dialog } = await openDialog()

    expect(dialog().text()).toContain(notice)
  })

  // The device list edits with the same form, so the form itself says it.
  it('says it in the form when it edits, and not where a device is added', () => {
    expect(mount(DeviceForm, { props: { isEdit: true } }).text()).toContain(notice)
    expect(mount(DeviceForm, { props: { isEdit: false } }).text()).not.toContain(notice)
  })

  it('sends a changed name with the record it was opened on, and no settings', async () => {
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { name: 'Kitchen plug', updated_at: 'before' }]])
    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
  })

  it('takes a second save after a refused one', async () => {
    vi.mocked(updateDevice).mockRejectedValueOnce(new Error('the device changed meanwhile'))
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await save(page)

    const button = page.dialog().get('button[type="submit"]')
    expect(button.attributes('disabled')).toBeUndefined()
    // Once, in the page's panel and not a second time under the form.
    expect(page.dialog().text().split('the device changed meanwhile')).toHaveLength(2)

    await save(page)

    const sent = ['7', { name: 'Kitchen plug', updated_at: 'before' }]
    expect(vi.mocked(updateDevice).mock.calls).toEqual([sent, sent])
    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
  })

  it('ignores the record of an earlier save that answers after a later one', async () => {
    let answerFirst!: (saved: typeof device) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((resolve) => { answerFirst = resolve }))
      .mockResolvedValue({ ...device, ip: '192.0.2.27' })
    const page = await openDialog()
    vi.mocked(getDevice).mockRejectedValue(new Error('offline'))
    await page.dialog().get('#ip').setValue('192.0.2.26')
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.wrapper.get('button[title="Edit Device"]').trigger('click')
    await page.dialog().get('#ip').setValue('192.0.2.27')
    await save(page)

    answerFirst({ ...device, ip: '192.0.2.26' })
    await flushPromises()

    expect(page.wrapper.text()).toContain('192.0.2.27')
    expect(page.wrapper.text()).not.toContain('192.0.2.26')
  })

  it('keeps the button of a reopened dialog off while its own save is open', async () => {
    let refuseFirst!: (reason: Error) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((_resolve, reject) => { refuseFirst = reject }))
      .mockReturnValue(new Promise(() => {}))
    const page = await openDialog()
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.wrapper.get('button[title="Edit Device"]').trigger('click')
    await save(page)

    refuseFirst(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(page.dialog().get('button[type="submit"]').attributes('disabled')).toBeDefined()
  })

  it('shows the record of an earlier save when the later one is refused', async () => {
    let answerFirst!: (saved: typeof device) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((resolve) => { answerFirst = resolve }))
      .mockRejectedValue(new Error('the device changed meanwhile'))
    const page = await openDialog()
    vi.mocked(getDevice).mockRejectedValue(new Error('offline'))
    await page.dialog().get('#ip').setValue('192.0.2.26')
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.wrapper.get('button[title="Edit Device"]').trigger('click')
    await save(page)

    answerFirst({ ...device, ip: '192.0.2.26' })
    await flushPromises()

    expect(page.wrapper.text()).toContain('192.0.2.26')
  })

  it('sends nothing on Cancel', async () => {
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await page.dialog().get('.secondary-button').trigger('click')

    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
    expect(updateDevice).not.toHaveBeenCalled()
  })

  it.each([
    ['ip', '192.0.2.26'],
    ['type', 'Dimmer'],
    ['mac', '020000ABCD02'],
  ])('reads the device again after a changed %s and drops the old answers', async (field, value) => {
    vi.mocked(getDeviceStatus).mockResolvedValueOnce({ online: true, uptime: 60 } as never)
    vi.mocked(getDeviceEnergy).mockResolvedValueOnce({ power: 12.5 } as never)
    vi.mocked(getDeviceCapabilities).mockResolvedValueOnce({ capabilities: ['relay'] } as never)
    const page = await openDialog()
    expect(page.wrapper.text()).toContain('12.5 W')
    expect(page.wrapper.text()).toContain('Relay Control')
    const lastSeen = () => page.wrapper.findAll('.row').find((r) => r.text().startsWith('Last Seen'))!.text()
    const seenByTheStatusRead = lastSeen()
    // The reads of the changed device have not answered yet.
    vi.mocked(getDeviceStatus).mockReturnValue(new Promise(() => {}))
    vi.mocked(getDeviceEnergy).mockReturnValue(new Promise(() => {}))
    vi.mocked(getDeviceCapabilities).mockReturnValue(new Promise(() => {}))
    // The stored device cannot be read again either.
    vi.mocked(getDevice).mockRejectedValue(new Error('offline'))
    vi.mocked(updateDevice).mockResolvedValue({ ...device, [field]: value, updated_at: 'after' })

    await page.dialog().get(`#${field}`).setValue(value)
    await save(page)

    expect(getDeviceStatus).toHaveBeenCalledTimes(2)
    expect(getDeviceEnergy).toHaveBeenCalledTimes(2)
    expect(getDeviceCapabilities).toHaveBeenCalledTimes(2)
    expect(detectConfigDrift).toHaveBeenCalledTimes(2)
    expect(page.wrapper.find('[data-testid="status-pending"]').exists()).toBe(true)
    expect(page.wrapper.text()).not.toContain('12.5 W')
    expect(lastSeen()).not.toBe(seenByTheStatusRead)
    expect(page.wrapper.text()).not.toContain('Relay Control')
    expect(page.wrapper.findAll('.row').some((r) => r.text().includes(value))).toBe(true)

    // A second edit is made on the record the save returned, so the server takes it.
    await page.wrapper.get('button[title="Edit Device"]').trigger('click')
    await save(page)
    expect(vi.mocked(updateDevice).mock.lastCall).toEqual(['7', { updated_at: 'after' }])
  })

  it('does not ask the device again after a changed name', async () => {
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await save(page)

    expect(getDevice).toHaveBeenCalledTimes(2)
    expect(getDeviceStatus).toHaveBeenCalledTimes(1)
  })
})
