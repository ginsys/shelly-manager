import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import DeviceDetailPage from '../DevicePage.vue'

vi.mock('@/api/devices', () => ({
  getDevice: vi.fn(),
  getDeviceStatus: vi.fn(),
  getDeviceEnergy: vi.fn(),
  controlDevice: vi.fn(),
  updateDevice: vi.fn(),
  isAbortError: vi.fn(() => false),
  updateDeviceAuth: vi.fn(),
}))
vi.mock('@/api/deviceConfig', () => ({ readDeviceSettings: vi.fn() }))
// The server has no comparison for these tests: they look at other parts of the page.
vi.mock('@/api/configNew', () => ({ getDesiredConfigNew: () => Promise.resolve({}) }))
vi.mock('@/api/typedConfig', () => ({ getDeviceCapabilities: vi.fn() }))

import { getDevice, getDeviceStatus, getDeviceEnergy, updateDevice } from '../../api/devices'
import { getDeviceCapabilities } from '../../api/typedConfig'
import { readDeviceSettings } from '../../api/deviceConfig'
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

// The page is made anew for another device, as the layout makes it.
const Layout = defineComponent({
  setup() {
    const route = useRoute()
    return () => h(RouterView, { key: route.path })
  },
})

async function openPage() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: DeviceDetailPage }],
  })
  router.push('/devices/7')
  await router.isReady()
  const wrapper = mount(Layout, { global: { plugins: [router], stubs: { RouterLink: true } }, attachTo: document.body })
  await flushPromises()
  const input = () => wrapper.get<HTMLInputElement>('[data-testid="this-device"] input')
  const button = (text: string) =>
    wrapper.get('[data-testid="this-device"]').findAll('button').find((b) => b.text() === text)
  return { wrapper, router, input, button }
}

type Page = Awaited<ReturnType<typeof openPage>>

async function save({ wrapper }: Page) {
  await wrapper.get('[data-testid="this-device"] form').trigger('submit')
  await flushPromises()
}

const fieldError = ({ wrapper }: Page) => wrapper.get('[data-testid="this-device"]').text()

// A mounted page keeps a refresh timer, which must not call into a later test.
enableAutoUnmount(afterEach)

// ginsys/shelly-manager#1063, ginsys/shelly-manager#1066, ginsys/shelly-manager#1127: the name and the
// description are the manager's own, so they are all the Overview changes, in their own place.
describe('the name and the description on the device page', () => {
  const area = (page: Page) => page.wrapper.get<HTMLTextAreaElement>('[data-testid="description"]')
  const card = (page: Page) => page.wrapper.get('[data-testid="this-device"]')

  beforeEach(() => {
    vi.resetAllMocks()
    // The notice is the app's one; a test must see only its own.
    dismissNotice()
    // The global setup stubs these two; focus needs the page in the document.
    vi.mocked(document.body.appendChild).mockImplementation(((node: Node) =>
      Node.prototype.appendChild.call(document.body, node)) as never)
    vi.mocked(document.body.removeChild).mockImplementation(((node: Node) =>
      Node.prototype.removeChild.call(document.body, node)) as never)
    // The page logs each failed live read; these tests fail them on purpose.
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.mocked(getDevice).mockImplementation(async (id) => ({ ...device, id: Number(id) }))
    vi.mocked(getDeviceStatus).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceEnergy).mockRejectedValue(new Error('offline'))
    vi.mocked(getDeviceCapabilities).mockRejectedValue(new Error('none'))
    vi.mocked(updateDevice).mockImplementation(async (_id, data) => ({ ...device, ...data }) as never)
  })

  it('are the things to change on This device, named as kept in Shelly Manager', async () => {
    const page = await openPage()

    const card = page.wrapper.get('[data-testid="this-device"]')
    const fields = card.findAll('input, textarea, select')
    expect(fields.map((f) => (f.element as HTMLInputElement).value)).toEqual(['Hall plug', ''])
    expect(page.input().attributes('aria-label')).toBe('Name')
    expect(area(page).attributes('aria-label')).toBe('Description')
    expect(card.text()).toContain('in Shelly Manager')
    expect(card.findAll('button')).toHaveLength(0)
    expect(page.wrapper.text()).not.toContain('Rename')
  })

  it('sends a changed name with the record the typing started on, and nothing else', async () => {
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { name: 'Kitchen plug', updated_at: 'before' }]])
    expect(page.button('Save')).toBeUndefined()
    expect(document.activeElement).toBe(page.input().element)
  })

  it('shows the host name, or that it is not known', async () => {
    const hostname = (page: Page) => page.wrapper.get('[data-testid="hostname"]').text()
    expect(hostname(await openPage())).toBe('Not known')

    vi.mocked(getDevice).mockResolvedValue({ ...device, hostname: 'kettle-plug' })
    expect(hostname(await openPage())).toBe('kettle-plug')
  })

  it('shows markup in the host name and the description as text', async () => {
    vi.mocked(getDevice).mockResolvedValue({ ...device, hostname: '<b>host</b>', description: '<img src=x>' })
    const page = await openPage()

    expect(page.wrapper.get('[data-testid="hostname"]').text()).toBe('<b>host</b>')
    expect(area(page).element.value).toBe('<img src=x>')
    expect(card(page).find('b, img').exists()).toBe(false)
  })

  it('sends a typed description alone, and keeps it where the device cannot be read again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const page = await openPage()
    vi.mocked(getDevice).mockRejectedValue(new Error('no'))

    await area(page).setValue('Under the stairs')
    await save(page)

    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', { description: 'Under the stairs', updated_at: 'before' }]])
    expect(area(page).element.value).toBe('Under the stairs')
    expect(page.button('Save')).toBeUndefined()
  })

  it('saves a name and a description in one request', async () => {
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await area(page).setValue('Under the stairs')
    expect(card(page).findAll('button').map((b) => b.text())).toEqual(['Save', 'Cancel'])
    await save(page)

    const sent = { name: 'Kitchen plug', description: 'Under the stairs', updated_at: 'before' }
    expect(vi.mocked(updateDevice).mock.calls).toEqual([['7', sent]])
  })

  it('shows the refusal of a description and keeps both typed texts, until Cancel', async () => {
    vi.mocked(updateDevice).mockRejectedValue(new Error('The description can be at most 500 characters.'))
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await area(page).setValue('Too long')
    await save(page)

    expect(fieldError(page)).toContain('at most 500 characters')
    expect(area(page).element.value).toBe('Too long')
    await area(page).trigger('keydown.esc')
    expect([page.input().element.value, area(page).element.value]).toEqual(['Hall plug', ''])
  })

  it('sends nothing where nothing was typed', async () => {
    const page = await openPage()

    await save(page)

    expect(updateDevice).not.toHaveBeenCalled()
  })

  it.each(['', '   '])('sends nothing for the name "%s", and says why at the field', async (name) => {
    const page = await openPage()

    await page.input().setValue(name)
    await save(page)

    expect(updateDevice).not.toHaveBeenCalled()
    expect(fieldError(page)).toContain('Enter a name.')
    expect(page.button('Save')!.attributes('disabled')).toBeUndefined()
  })

  it.each([
    ['Escape', (page: Page) => page.input().trigger('keydown.esc')],
    ['Cancel', (page: Page) => page.button('Cancel')!.trigger('click')],
  ])('drops the typed name on %s, and goes back to the field', async (_way, drop) => {
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await drop(page)
    await flushPromises()

    expect(page.input().element.value).toBe('Hall plug')
    expect(page.button('Save')).toBeUndefined()
    expect(document.activeElement).toBe(page.input().element)
    expect(updateDevice).not.toHaveBeenCalled()
  })

  it('shows a refusal at the field and takes a second save', async () => {
    vi.mocked(updateDevice).mockRejectedValueOnce(new Error('the device changed meanwhile'))
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await save(page)

    expect(fieldError(page)).toContain('the device changed meanwhile')
    expect(page.input().element.value).toBe('Kitchen plug')

    await save(page)

    const sent = ['7', { name: 'Kitchen plug', updated_at: 'before' }]
    expect(vi.mocked(updateDevice).mock.calls).toEqual([sent, sent])
    expect(fieldError(page)).not.toContain('the device changed meanwhile')
  })

  // ginsys/shelly-manager#1071: a late answer touches only the edit it was opened for.
  it('leaves a newer edit as it is when the earlier save succeeds late', async () => {
    let succeed!: () => void
    vi.mocked(updateDevice).mockReturnValueOnce(new Promise((resolve) => { succeed = () => resolve({} as never) }))
    const page = await openPage()
    await page.input().setValue('Kitchen plug')
    await save(page)
    await page.button('Cancel')!.trigger('click')
    await page.input().setValue('Typed again')

    succeed()
    await flushPromises()

    expect(page.input().element.value).toBe('Typed again')
    expect(page.button('Save')).toBeDefined()
  })

  it('keeps the Save of a newer edit off while its own save is open, whatever the earlier one does', async () => {
    let refuseFirst!: (reason: Error) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((_resolve, reject) => { refuseFirst = reject }))
      .mockReturnValue(new Promise(() => {}))
    const page = await openPage()
    await page.input().setValue('Kitchen plug')
    await save(page)
    await page.button('Cancel')!.trigger('click')
    await page.input().setValue('Typed again')
    await save(page)

    refuseFirst(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(page.button('Saving...')!.attributes('disabled')).toBeDefined()
    expect(fieldError(page)).not.toContain('the device changed meanwhile')
    expect(page.wrapper.get('[data-testid="device-action-error"]').text()).toContain('the device changed meanwhile')
  })

  it('tells of a save that was refused after the page was left', async () => {
    let refuse!: (reason: Error) => void
    vi.mocked(updateDevice).mockReturnValueOnce(new Promise((_resolve, reject) => { refuse = reject }))
    const page = await openPage()
    await page.input().setValue('Kitchen plug')
    await save(page)

    await page.router.push('/devices/8')
    await flushPromises()
    refuse(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(page.input().element.value).toBe('Hall plug')
    expect(page.wrapper.text()).not.toContain('the device changed meanwhile')
    expect(notice.value?.message).toContain('the device changed meanwhile')
    dismissNotice()
  })

  it('keeps the saved name where the device cannot be read again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(updateDevice).mockResolvedValueOnce({ ...device, name: 'Kitchen plug', updated_at: 'after' })
    const page = await openPage()
    vi.mocked(getDevice).mockRejectedValue(new Error('no'))

    await page.input().setValue('Kitchen plug')
    await save(page)

    expect(page.input().element.value).toBe('Kitchen plug')
    await page.input().setValue('Cellar plug')
    await save(page)
    expect(vi.mocked(updateDevice).mock.calls[1]).toEqual(['7', { name: 'Cellar plug', updated_at: 'after' }])
  })

  it('leaves the focus on another field when a save ends late', async () => {
    let succeed!: () => void
    vi.mocked(updateDevice).mockReturnValueOnce(
      new Promise((resolve) => { succeed = () => resolve({ ...device, name: 'Kitchen plug' } as never) }))
    const page = await openPage()
    await page.input().setValue('Kitchen plug')
    await save(page)
    await page.wrapper.get('[data-testid="reaches-card"] button').trigger('click')
    const password = page.wrapper.get<HTMLInputElement>('[data-testid="device-login-password"]').element
    password.focus()
    expect(document.activeElement).toBe(password)

    succeed()
    await flushPromises()

    expect(page.button('Saving...')).toBeUndefined()
    expect(document.activeElement).toBe(password)
  })

  it('does not ask the device again after a changed name', async () => {
    const page = await openPage()

    await page.input().setValue('Kitchen plug')
    await save(page)

    // Three reads of the record on opening, the last one after the device's settings, and one after the save.
    expect(getDevice).toHaveBeenCalledTimes(4)
    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
    expect(getDeviceStatus).toHaveBeenCalledTimes(1)
  })
})
