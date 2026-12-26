import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import DevicesPage from '../DevicesPage.vue'
import { listDevices, createDevice, updateDevice, deleteDevice, controlDevice } from '@/api/devices'
import { notice, dismissNotice } from '@/composables/useNotice'
import type { Device } from '@/api/types'

vi.mock('@/api/devices', () => ({
  listDevices: vi.fn(),
  createDevice: vi.fn(),
  updateDevice: vi.fn(),
  deleteDevice: vi.fn(),
  controlDevice: vi.fn(),
  isAbortError: () => false
}))

function device(id: number, name: string): Device {
  return {
    id,
    name,
    ip: `10.0.0.${id}`,
    mac: `AA:BB:CC:DD:EE:0${id}`,
    type: 'SHSW-1',
    firmware: '1.0.0',
    status: 'online',
    last_seen: '2026-11-18T20:00:00Z',
    updated_at: 'before'
  }
}

const answer = (items: Device[]) =>
  ({ items, meta: { pagination: { total_pages: 1, has_next: false } } }) as any

const quiet = (name: string, props: Record<string, unknown> = {}) =>
  defineComponent({ name, props, setup: () => () => null })
const RouterLinkStub = defineComponent({
  name: 'RouterLink',
  setup(_, { slots }) {
    return () => h('span', slots.default?.())
  }
})

function memoryStorage() {
  const data = new Map<string, string>()
  return {
    getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
    setItem: (k: string, v: string) => void data.set(k, String(v)),
    removeItem: (k: string) => void data.delete(k),
    clear: () => data.clear()
  }
}

let mounted: VueWrapper | null = null

async function mountPage() {
  vi.mocked(listDevices).mockResolvedValue(answer([device(1, 'Alpha'), device(2, 'Bravo')]))
  mounted = mount(DevicesPage, {
    global: {
      stubs: {
        BulkOperationsDialog: quiet('BulkOperationsDialog', { isOpen: Boolean, selectedDevices: Array }),
        SortIcon: quiet('SortIcon', { field: String, sort: Object }),
        RouterLink: RouterLinkStub
      }
    }
  })
  await flushPromises()
  return mounted
}

// ginsys/shelly-manager#614: a failed device action shows an error panel, never a browser dialog.
describe('DevicesPage shows a failed device action as an error panel', () => {
  let alertSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.stubGlobal('localStorage', memoryStorage())
    alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    vi.spyOn(window, 'confirm').mockReturnValue(true)
  })

  afterEach(() => {
    mounted?.unmount()
    mounted = null
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('on a failed control', async () => {
    vi.mocked(controlDevice).mockRejectedValue(new Error('device is asleep'))
    const wrapper = await mountPage()

    await wrapper.get('button[title="Turn On"]').trigger('click')
    await flushPromises()

    const panel = wrapper.get('[data-testid="devices-action-error"]')
    expect(panel.text()).toContain('device is asleep')
    expect(panel.text()).toContain('Control device')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  it('on a failed delete', async () => {
    vi.mocked(deleteDevice).mockRejectedValue(new Error('device is locked'))
    const wrapper = await mountPage()

    await wrapper.get('button[title="Delete"]').trigger('click')
    await flushPromises()

    const panel = wrapper.get('[data-testid="devices-action-error"]')
    expect(panel.text()).toContain('device is locked')
    expect(panel.text()).toContain('Delete device')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  it('and removes it with its dismiss button', async () => {
    vi.mocked(controlDevice).mockRejectedValue(new Error('device is asleep'))
    const wrapper = await mountPage()
    await wrapper.get('button[title="Turn On"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="devices-action-error"] .dismiss-button').trigger('click')

    expect(wrapper.find('[data-testid="devices-action-error"]').exists()).toBe(false)
  })
})

// ginsys/shelly-manager#1063: only the name is the manager's own, so it is all the list changes.
describe('DevicesPage rename dialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    vi.stubGlobal('localStorage', memoryStorage())
    dismissNotice()
  })

  afterEach(() => {
    mounted?.unmount()
    mounted = null
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  async function openDialog() {
    const wrapper = await mountPage()
    const opener = wrapper.findAll('button').find((b) => b.text() === '✏️')!
    await opener.trigger('click')
    const dialog = () => wrapper.get('.dialog-card')
    const save = async () => {
      await dialog().get('form').trigger('submit')
      await flushPromises()
    }
    return { wrapper, opener, dialog, save }
  }

  it('has the name and no other field', async () => {
    const { dialog } = await openDialog()

    const fields = dialog().findAll('input, textarea, select')
    expect(fields.map((f) => (f.element as HTMLInputElement).value)).toEqual(['Alpha'])
  })

  it('is called Rename, and says which name it changes', async () => {
    const { opener, dialog } = await openDialog()

    expect(opener.attributes('title')).toBe('Rename')
    expect(dialog().get('h2').text()).toBe('Rename Device')
    expect(dialog().get('button[type="submit"]').text()).toBe('Rename')
    expect(dialog().text()).toContain(
      "This is the name in Shelly Manager. It does not change the device's own name, its hostname or its MQTT ID."
    )
  })

  it('sends the name with updated_at and nothing else, then closes and reloads the list', async () => {
    const { wrapper, save } = await openDialog()

    await save()

    expect(vi.mocked(updateDevice).mock.calls).toEqual([[1, { name: 'Alpha', updated_at: 'before' }]])
    expect(wrapper.find('.dialog-card').exists()).toBe(false)
    expect(listDevices).toHaveBeenCalledTimes(2)
  })

  it('sends nothing for a blank name', async () => {
    const { dialog, save } = await openDialog()

    await dialog().get('input').setValue('  ')
    await save()

    expect(updateDevice).not.toHaveBeenCalled()
    expect(dialog().text()).toContain('Enter a name.')
  })

  it('shows a refused save in the dialog and gives the button back', async () => {
    vi.mocked(updateDevice).mockRejectedValueOnce(new Error('the device changed meanwhile'))
    const { wrapper, dialog, save } = await openDialog()

    await dialog().get('input').setValue('Kitchen')
    await save()

    expect(dialog().text()).toContain('the device changed meanwhile')
    expect(dialog().get('button[type="submit"]').attributes('disabled')).toBeUndefined()
    await save()
    expect(wrapper.find('.dialog-card').exists()).toBe(false)
  })

  // The rows stay reachable by keyboard behind the dialog.
  it('takes the name of the device whose Rename was pressed last', async () => {
    const { wrapper, dialog, save } = await openDialog()

    await wrapper.findAll('button').filter((b) => b.text() === '✏️')[1].trigger('click')
    expect((dialog().get('input').element as HTMLInputElement).value).toBe('Bravo')
    await save()

    expect(vi.mocked(updateDevice).mock.calls).toEqual([[2, { name: 'Bravo', updated_at: 'before' }]])
  })

  // The first dialog's save stays open while a second dialog is opened.
  async function replaced() {
    let succeed!: () => void
    let fail!: (reason: Error) => void
    vi.mocked(updateDevice)
      .mockReturnValueOnce(new Promise((resolve, reject) => { succeed = () => resolve({} as Device); fail = reject }))
      .mockReturnValue(new Promise(() => {}))
    const page = await openDialog()
    await page.save()
    await page.dialog().get('.secondary-button').trigger('click')
    await page.opener.trigger('click')
    return { ...page, succeed, fail }
  }

  it('leaves a new dialog open when an earlier save succeeds', async () => {
    const { wrapper, dialog, succeed } = await replaced()
    await dialog().get('input').setValue('Typed again')

    succeed()
    await flushPromises()

    expect((dialog().get('input').element as HTMLInputElement).value).toBe('Typed again')
    expect(wrapper.find('.dialog-card').exists()).toBe(true)
    expect(listDevices).toHaveBeenCalledTimes(2)
  })

  it('keeps the refusal of an earlier save out of a new dialog', async () => {
    const { dialog, save, fail } = await replaced()
    await save()

    fail(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(dialog().text()).not.toContain('the device changed meanwhile')
    expect(dialog().get('button[type="submit"]').attributes('disabled')).toBeDefined()
    expect(notice.value?.message).toContain('the device changed meanwhile')
    dismissNotice()
  })

  it('shows a save that fails after its dialog was cancelled on the page panel', async () => {
    let fail!: (reason: Error) => void
    vi.mocked(updateDevice).mockReturnValue(new Promise((_resolve, reject) => { fail = reject }))
    const { wrapper, dialog, save } = await openDialog()

    await save()
    await dialog().get('.secondary-button').trigger('click')
    fail(new Error('the device changed meanwhile'))
    await flushPromises()

    expect(wrapper.get('[data-testid="devices-action-error"]').text()).toContain('the device changed meanwhile')
  })
})

// ginsys/shelly-manager#648: a failure the page panel cannot show goes to the app notice.
describe('DevicesPage failures that the page panel cannot show', () => {
  // A request that stays open until the test fails it.
  function hold(fn: (...a: any[]) => any) {
    let fail: (e: Error) => void = () => {}
    vi.mocked(fn).mockImplementation(
      () =>
        new Promise((_resolve, reject) => {
          fail = reject
        }) as any
    )
    return (e: Error) => fail(e)
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.stubGlobal('localStorage', memoryStorage())
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    dismissNotice()
  })

  afterEach(() => {
    mounted?.unmount()
    mounted = null
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows a delete that fails while the add-device dialog is open in the notice', async () => {
    const failDelete = hold(deleteDevice)
    const wrapper = await mountPage()

    await wrapper.get('button[title="Delete"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="add-device-btn"]').trigger('click')
    expect(wrapper.find('.modal-overlay').exists()).toBe(true)

    failDelete(new Error('device is locked'))
    await flushPromises()

    expect(notice.value?.message).toContain('device is locked')
    expect(notice.value?.context?.action).toBe('Delete device')
    expect(wrapper.find('[data-testid="devices-action-error"]').exists()).toBe(false)
  })

  it('shows a delete that fails while the search dialog is open in the notice', async () => {
    const failDelete = hold(deleteDevice)
    const wrapper = await mountPage()

    await wrapper.get('button[title="Delete"]').trigger('click')
    await flushPromises()
    await wrapper.findAll('button').find((b) => b.text().includes('Search for devices'))!.trigger('click')
    expect(wrapper.find('[data-testid="search-dialog"]').exists()).toBe(true)

    failDelete(new Error('device is locked'))
    await flushPromises()

    expect(notice.value?.message).toContain('device is locked')
    expect(wrapper.find('[data-testid="devices-action-error"]').exists()).toBe(false)
  })

  it('shows a delete that fails after the page was left in the notice', async () => {
    const failDelete = hold(deleteDevice)
    const wrapper = await mountPage()

    await wrapper.get('button[title="Delete"]').trigger('click')
    await flushPromises()
    wrapper.unmount()
    mounted = null

    failDelete(new Error('device is locked'))
    await flushPromises()

    expect(notice.value?.message).toContain('device is locked')
    expect(notice.value?.context?.action).toBe('Delete device')
  })

  it('shows a save that fails after the page was left in the notice', async () => {
    const failCreate = hold(createDevice)
    const wrapper = await mountPage()
    await wrapper.get('[data-testid="add-device-btn"]').trigger('click')
    wrapper.findComponent({ name: 'DeviceForm' }).vm.$emit('submit', { name: 'New' })
    await flushPromises()
    wrapper.unmount()
    mounted = null

    failCreate(new Error('name already used'))
    await flushPromises()

    expect(notice.value?.message).toContain('name already used')
    expect(notice.value?.context?.action).toBe('Save device')
  })

  it('shows a save that fails after its dialog was cancelled on the page panel', async () => {
    const failCreate = hold(createDevice)
    const wrapper = await mountPage()
    await wrapper.get('[data-testid="add-device-btn"]').trigger('click')
    wrapper.findComponent({ name: 'DeviceForm' }).vm.$emit('submit', { name: 'New' })
    await flushPromises()
    wrapper.findComponent({ name: 'DeviceForm' }).vm.$emit('cancel')
    await flushPromises()

    failCreate(new Error('name already used'))
    await flushPromises()

    expect(wrapper.get('[data-testid="devices-action-error"]').text()).toContain('name already used')
    expect(notice.value).toBeNull()
  })

  it('keeps a save that fails while its dialog is open in the dialog', async () => {
    const failCreate = hold(createDevice)
    const wrapper = await mountPage()
    await wrapper.get('[data-testid="add-device-btn"]').trigger('click')
    wrapper.findComponent({ name: 'DeviceForm' }).vm.$emit('submit', { name: 'New' })
    await flushPromises()

    failCreate(new Error('name already used'))
    await flushPromises()

    expect(wrapper.get('.error-message').text()).toContain('name already used')
    expect(notice.value).toBeNull()
    expect(wrapper.find('[data-testid="devices-action-error"]').exists()).toBe(false)
  })
})
