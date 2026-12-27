import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import DeviceConfigPage from '../DeviceSettingsTab.vue'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import * as configNewApi from '@/api/configNew'
import { notice, dismissNotice } from '@/composables/useNotice'

vi.mock('@/api/configNew', () => ({
  getDeviceTemplatesNew: vi.fn(),
  setDeviceTemplatesNew: vi.fn(),
  addDeviceTemplateNew: vi.fn(),
  removeDeviceTemplateNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  setDeviceOverridesNew: vi.fn(),
  patchDeviceOverridesNew: vi.fn(),
  deleteDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
  applyDeviceConfigNew: vi.fn(),
}))

const api = vi.mocked(configNewApi)

// Every read answers with data that names its device, so a test can tell whose data is on screen.
function answerReads() {
  api.getDeviceTemplatesNew.mockImplementation(async () => ({ templates: [], template_ids: [] }) as any)
  api.getDeviceOverridesNew.mockImplementation(async (id: any) => ({ overrides: { owner: `device-${id}` } }) as any)
  api.getDesiredConfigNew.mockImplementation(async (id: any) => ({ config: { owner: `device-${id}` }, sources: {} }) as any)
  api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: true, pending_changes: false }) as any)
}

async function mountAt(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id/config', component: DeviceConfigPage }],
  })
  router.push(path)
  await router.isReady()
  const wrapper = mount(DeviceConfigPage, {
    global: {
      plugins: [router],
      stubs: { ConfigEditor: true, ConfigView: true, RouterLink: true },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

function buttonWithText(wrapper: ReturnType<typeof mount>, text: string) {
  const found = wrapper.findAll('button').find((b) => b.text().trim() === text)
  if (!found) throw new Error(`no button with text "${text}"`)
  return found
}

// The app mounts one page at a time: a page an earlier test left behind would read its device again.
enableAutoUnmount(afterEach)

describe('DeviceConfigPage follows the route (ginsys/shelly-manager#400)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    dismissNotice()
    answerReads()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('saves overrides to the device in the address bar after the route changes', async () => {
    api.setDeviceOverridesNew.mockResolvedValue({ overrides: {} } as any)
    const { wrapper, router } = await mountAt('/devices/7/config')
    const store = useDeviceConfigNewStore()
    expect(store.overrides).toEqual({ owner: 'device-7' })

    await router.push('/devices/8/config')
    await flushPromises()

    // The page loaded the new device and dropped the old one.
    expect(api.getDeviceOverridesNew).toHaveBeenLastCalledWith('8')
    expect(store.overrides).toEqual({ owner: 'device-8' })

    await buttonWithText(wrapper, 'Show form').trigger('click')
    wrapper.findComponent({ name: 'ConfigEditor' }).vm.$emit('update:modelValue', { owner: 'typed' })
    await flushPromises()
    await wrapper.get('[data-testid="save-overrides"]').trigger('click')
    await flushPromises()

    expect(api.setDeviceOverridesNew).toHaveBeenCalledTimes(1)
    expect(api.setDeviceOverridesNew.mock.calls[0][0]).toBe('8')
  })

  it('applies to the device in the address bar after the route changes', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: false, pending_changes: true }) as any)
    api.applyDeviceConfigNew.mockResolvedValue({ success: true, applied_count: 1, failed_count: 0 } as any)
    const { wrapper, router } = await mountAt('/devices/7/config')

    await router.push('/devices/8/config')
    await flushPromises()
    await buttonWithText(wrapper, 'Send to device').trigger('click')
    await flushPromises()

    expect(api.applyDeviceConfigNew).toHaveBeenCalledTimes(1)
    expect(api.applyDeviceConfigNew.mock.calls[0][0]).toBe('8')
  })

  it('shows an unconfirmed apply as its own state, neither success nor failure', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    api.getConfigStatusNew.mockImplementation(async () => ({ config_applied: false, pending_changes: true }) as any)
    // A Wi-Fi network change that the device stopped answering after: the API says success=false
    // because nothing was verified, and unconfirmed=true because nothing failed either.
    api.applyDeviceConfigNew.mockResolvedValue({
      success: false,
      unconfirmed: true,
      applied_count: 0,
      failed_count: 0,
    } as any)
    const { wrapper } = await mountAt('/devices/7/config')

    await buttonWithText(wrapper, 'Send to device').trigger('click')
    await flushPromises()

    const result = wrapper.get('[data-testid="apply-result"]')
    expect(result.attributes('data-kind')).toBe('unconfirmed')
    const message = result.text()
    expect(message).toContain('Not known whether the device took it')
    expect(message).toContain('may have changed network')
    expect(message).not.toContain('Sent to the device')
    expect(message).not.toContain('errors')
  })

  it('ignores a late answer for the device it left', async () => {
    let releaseOld: (value: any) => void = () => {}
    api.getDeviceOverridesNew.mockImplementation((id: any) => {
      if (String(id) === '7') {
        return new Promise((resolve) => {
          releaseOld = resolve
        }) as any
      }
      return Promise.resolve({ overrides: { owner: `device-${id}` } }) as any
    })
    const { router } = await mountAt('/devices/7/config')
    const store = useDeviceConfigNewStore()

    await router.push('/devices/8/config')
    await flushPromises()
    expect(store.overrides).toEqual({ owner: 'device-8' })

    releaseOld({ overrides: { owner: 'device-7' } })
    await flushPromises()

    expect(store.overrides).toEqual({ owner: 'device-8' })
    expect(store.loading).toBe(false)
  })

  it('reports an apply as done when the route changes while the apply request is open', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    let releaseApply: (value: any) => void = () => {}
    api.applyDeviceConfigNew.mockImplementation(
      () =>
        new Promise((resolve) => {
          releaseApply = resolve
        }) as any,
    )
    api.getConfigStatusNew.mockImplementation(async (id: any) => ({
      config_applied: String(id) === '8',
      pending_changes: String(id) === '7',
      owner: `device-${id}`,
    }) as any)
    const { wrapper, router } = await mountAt('/devices/7/config')
    const store = useDeviceConfigNewStore()

    await buttonWithText(wrapper, 'Send to device').trigger('click')
    await flushPromises() // the apply request of device 7 is still open

    await router.push('/devices/8/config')
    await flushPromises()
    releaseApply({ success: true, applied_count: 1, failed_count: 0 })
    await flushPromises()

    // The send changed device 7, so what it came to is still said, in the app notice with its device:
    // the page now shows device 8, whose foot and status stay its own.
    expect(notice.value?.message).toContain('Sent to the device')
    expect(notice.value?.context?.resourceId).toBe('7')
    expect(wrapper.find('[data-testid="apply-result"]').exists()).toBe(false)
    expect((store.status as any)?.owner).toBe('device-8')
  })

  it('does not load the status of the old device when its apply ends after the route changed', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    let releaseApply: (value: any) => void = () => {}
    api.applyDeviceConfigNew.mockImplementation(
      () =>
        new Promise((resolve) => {
          releaseApply = resolve
        }) as any,
    )
    api.getConfigStatusNew.mockImplementation(async (id: any) => ({
      config_applied: false,
      pending_changes: String(id) === '7',
      owner: `device-${id}`,
    }) as any)
    const { wrapper, router } = await mountAt('/devices/7/config')
    const store = useDeviceConfigNewStore()

    await buttonWithText(wrapper, 'Send to device').trigger('click')
    await flushPromises() // the apply request of device 7 is still open

    await router.push('/devices/8/config')
    await flushPromises()
    releaseApply({ success: true, applied_count: 1, failed_count: 0 })
    await flushPromises()

    const statusReads = api.getConfigStatusNew.mock.calls.map((c) => String(c[0]))
    expect(statusReads.filter((id) => id === '7')).toHaveLength(1) // the read at mount only
    expect((store.status as any)?.owner).toBe('device-8')
    expect(store.loading).toBe(false)
  })

  it('keeps the add-template dialog of the new device when the old add ends late', async () => {
    let releaseOld: (value: any) => void = () => {}
    let oldTemplateReads = 0
    api.addDeviceTemplateNew.mockResolvedValue([] as any)
    api.getDeviceTemplatesNew.mockImplementation((id: any) => {
      if (String(id) === '7' && ++oldTemplateReads === 2) {
        return new Promise((resolve) => {
          releaseOld = resolve
        }) as any
      }
      return Promise.resolve({ templates: [], template_ids: [] }) as any
    })
    const { wrapper, router } = await mountAt('/devices/7/config')
    const vm = wrapper.vm as any

    vm.newTemplateId = 5
    void vm.handleAddTemplate()
    await flushPromises() // the add is done, the refresh of device 7 is still open

    await router.push('/devices/8/config')
    await flushPromises()
    vm.showAddTemplate = true
    vm.newTemplateId = 9

    releaseOld({ templates: [], template_ids: [] })
    await flushPromises()

    expect(vm.showAddTemplate).toBe(true)
    expect(vm.newTemplateId).toBe(9)
  })

  it('keeps the edits after the route returns to the first device and its old refresh ends', async () => {
    let releaseFirst: (value: any) => void = () => {}
    let reads = 0
    api.getDeviceOverridesNew.mockImplementation((id: any) => {
      if (String(id) === '7' && ++reads === 1) {
        return new Promise((resolve) => {
          releaseFirst = resolve
        }) as any
      }
      return Promise.resolve({ overrides: { owner: `device-${id}` } }) as any
    })
    const { wrapper, router } = await mountAt('/devices/7/config')

    await router.push('/devices/8/config')
    await flushPromises()
    await router.push('/devices/7/config')
    await flushPromises()
    ;(wrapper.vm as any).overridesData = { draft: true }

    releaseFirst({ overrides: { owner: 'device-7' } })
    await flushPromises()

    expect((wrapper.vm as any).overridesData).toEqual({ draft: true })
  })

  it('keeps the edits of the new device when the old refresh fails late', async () => {
    let rejectOld: (reason: any) => void = () => {}
    api.getDeviceOverridesNew.mockImplementation((id: any) => {
      if (String(id) === '7') {
        return new Promise((_resolve, reject) => {
          rejectOld = reject
        }) as any
      }
      return Promise.resolve({ overrides: { owner: `device-${id}` } }) as any
    })
    const { wrapper, router } = await mountAt('/devices/7/config')

    await router.push('/devices/8/config')
    await flushPromises()
    ;(wrapper.vm as any).overridesData = { draft: true }

    rejectOld(new Error('device 7 is gone'))
    await flushPromises()

    expect((wrapper.vm as any).overridesData).toEqual({ draft: true })
  })

  it('leaves the editor closed and empty for the new device', async () => {
    const { wrapper, router } = await mountAt('/devices/7/config')
    await buttonWithText(wrapper, 'Show form').trigger('click')
    expect(wrapper.findComponent({ name: 'ConfigEditor' }).exists()).toBe(true)

    await router.push('/devices/8/config')
    await flushPromises()

    expect(wrapper.findComponent({ name: 'ConfigEditor' }).exists()).toBe(false)
  })
})
