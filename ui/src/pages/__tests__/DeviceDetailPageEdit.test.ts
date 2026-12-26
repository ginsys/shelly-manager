import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import DeviceDetailPage from '../DeviceDetailPage.vue'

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
import { notice, dismissNotice } from '../../composables/useNotice'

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

async function openDialog() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(RouterView, { global: { plugins: [router], stubs: { RouterLink: true } } })
  await flushPromises()
  const opener = () => wrapper.findAll('button').find((b) => b.text().startsWith('✏️'))!
  await opener().trigger('click')
  const dialog = () => wrapper.get('.modal-dialog')
  return { wrapper, dialog, opener }
}

type Page = Awaited<ReturnType<typeof openDialog>>

async function save({ dialog }: Page) {
  await dialog().get('form').trigger('submit')
  await flushPromises()
}

// A mounted page keeps a refresh timer, which must not call into a later test.
enableAutoUnmount(afterEach)

// ginsys/shelly-manager#1063: only the name is the manager's own, so it is all the page changes.
describe('DeviceDetailPage rename dialog', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    // The notice is the app's one; a test must see only its own.
    dismissNotice()
    // The page logs each failed live read; these tests fail them on purpose.
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.mocked(getDevice).mockImplementation(async () => ({ ...device }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(detectConfigDrift).mockRejectedValue(new Error('none'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
  })

  it('has the name and no other field', async () => {
    const { dialog } = await openDialog()

    const fields = dialog().findAll('input, textarea, select')
    expect(fields.map((f) => (f.element as HTMLInputElement).value)).toEqual(['Hall plug'])
  })

  it('is called Rename, and says which name it changes', async () => {
    const { dialog, opener } = await openDialog()

    expect(opener().text()).toBe('✏️ Rename')
    expect(dialog().get('h3').text()).toBe('Rename Device')
    expect(dialog().get('button[type="submit"]').text()).toBe('Rename')
    expect(dialog().text()).toContain(
      "This is the name in Shelly Manager. It does not change the device's own name, its hostname or its MQTT ID."
    )
  })

  it('sends a changed name with the record it was opened on, and nothing else', async () => {
    const page = await openDialog()

    await page.dialog().get('input').setValue('Kitchen plug')
    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { name: 'Kitchen plug', updated_at: 'before' }]])
    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
  })

  it('sends the name and nothing else also when it was not changed', async () => {
    const page = await openDialog()

    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { name: 'Hall plug', updated_at: 'before' }]])
  })

  it.each(['', '   '])('sends nothing for the name "%s"', async (name) => {
    const page = await openDialog()

    await page.dialog().get('input').setValue(name)
    await save(page)

    expect(updateDevice).not.toHaveBeenCalled()
    expect(page.dialog().text()).toContain('Enter a name.')
    expect(page.dialog().get('button[type="submit"]').attributes('disabled')).toBeUndefined()
  })

  it('takes a second save after a refused one', async () => {
    vi.mocked(updateDevice).mockRejectedValueOnce(new Error('the device changed meanwhile'))
    const page = await openDialog()

    await page.dialog().get('input').setValue('Kitchen plug')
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

  it('keeps the button of a reopened dialog off while its own save is open', async () => {
    let refuseFirst!: (reason: Error) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((_resolve, reject) => { refuseFirst = reject }))
      .mockReturnValue(new Promise(() => {}))
    const page = await openDialog()
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.opener().trigger('click')
    await save(page)

    refuseFirst(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(page.dialog().get('button[type="submit"]').attributes('disabled')).toBeDefined()
  })

  it('leaves a reopened dialog open when the earlier save succeeds', async () => {
    let succeed!: () => void
    vi.mocked(updateDevice).mockReturnValueOnce(new Promise((resolve) => { succeed = () => resolve({} as never) }))
    const page = await openDialog()
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.opener().trigger('click')
    await page.dialog().get('input').setValue('Typed again')

    succeed()
    await flushPromises()

    expect((page.dialog().get('input').element as HTMLInputElement).value).toBe('Typed again')
  })

  it('keeps the refusal of the earlier save out of a reopened dialog', async () => {
    let refuse!: (reason: Error) => void
    vi.mocked(updateDevice).mockReturnValueOnce(new Promise((_resolve, reject) => { refuse = reject }))
    const page = await openDialog()
    await save(page)
    await page.dialog().get('.secondary-button').trigger('click')
    await page.opener().trigger('click')

    refuse(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(page.dialog().text()).not.toContain('the device changed meanwhile')
    expect(notice.value?.message).toContain('the device changed meanwhile')
    dismissNotice()
  })

  it('sends nothing on Cancel', async () => {
    const page = await openDialog()

    await page.dialog().get('input').setValue('Kitchen plug')
    await page.dialog().get('.secondary-button').trigger('click')

    expect(page.wrapper.find('.modal-dialog').exists()).toBe(false)
    expect(updateDevice).not.toHaveBeenCalled()
  })

  it('does not ask the device again after a changed name', async () => {
    const page = await openDialog()

    await page.dialog().get('input').setValue('Kitchen plug')
    await save(page)

    expect(getDevice).toHaveBeenCalledTimes(2)
    expect(getDeviceStatus).toHaveBeenCalledTimes(1)
  })
})
