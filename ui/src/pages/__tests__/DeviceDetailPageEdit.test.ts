import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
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

  it('does not say it where a device is added', () => {
    const create = mount(DeviceForm, { props: { isEdit: false } })

    expect(create.text()).not.toContain(notice)
  })

  it('sends a changed name with the record it was opened on, and no settings', async () => {
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { name: 'Kitchen plug', updated_at: 'before' }]])
    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
  })

  it('takes a second save after a refused one', async () => {
    vi.mocked(updateDevice).mockRejectedValue(new Error('the device changed meanwhile'))
    const page = await openDialog()

    await save(page)

    const button = page.dialog().get('button[type="submit"]')
    expect(button.attributes('disabled')).toBeUndefined()
    // Once, in the page's panel and not a second time under the form.
    expect(page.dialog().text().split('the device changed meanwhile')).toHaveLength(2)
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
    const page = await openDialog()
    expect(page.wrapper.text()).toContain('12.5 W')
    const lastSeen = () => page.wrapper.findAll('.row').find((r) => r.text().startsWith('Last Seen'))!.text()
    const seenByTheStatusRead = lastSeen()
    // The reads of the changed device have not answered yet.
    vi.mocked(getDeviceStatus).mockReturnValue(new Promise(() => {}))
    vi.mocked(getDeviceEnergy).mockReturnValue(new Promise(() => {}))

    await page.dialog().get(`#${field}`).setValue(value)
    await save(page)

    expect(getDeviceStatus).toHaveBeenCalledTimes(2)
    expect(getDeviceEnergy).toHaveBeenCalledTimes(2)
    expect(getDeviceCapabilities).toHaveBeenCalledTimes(2)
    expect(detectConfigDrift).toHaveBeenCalledTimes(2)
    expect(page.wrapper.find('[data-testid="status-pending"]').exists()).toBe(true)
    expect(page.wrapper.text()).not.toContain('12.5 W')
    expect(lastSeen()).not.toBe(seenByTheStatusRead)
  })

  it('does not ask the device again after a changed name', async () => {
    const page = await openDialog()

    await page.dialog().get('#name').setValue('Kitchen plug')
    await save(page)

    expect(getDevice).toHaveBeenCalledTimes(2)
    expect(getDeviceStatus).toHaveBeenCalledTimes(1)
  })
})
