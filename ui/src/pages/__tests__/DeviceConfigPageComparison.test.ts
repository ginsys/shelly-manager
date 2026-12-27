import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import DeviceConfigPage from '../DeviceSettingsTab.vue'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import * as configNewApi from '@/api/configNew'

vi.mock('@/api/configNew', () => ({
  getDeviceTemplatesNew: vi.fn(),
  removeDeviceTemplateNew: vi.fn(),
  getDeviceOverridesNew: vi.fn(),
  setDeviceOverridesNew: vi.fn(),
  deleteDeviceOverridesNew: vi.fn(),
  getDesiredConfigNew: vi.fn(),
  getConfigStatusNew: vi.fn(),
  applyDeviceConfigNew: vi.fn(),
}))

const api = vi.mocked(configNewApi)

async function mountPage() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id/config', component: DeviceConfigPage }],
  })
  router.push('/devices/7/config')
  await router.isReady()
  const wrapper = mount(DeviceConfigPage, {
    global: { plugins: [router], stubs: { ConfigEditor: true, ConfigView: true, RouterLink: true, DeviceSettingsTable: true } },
  })
  await flushPromises()
  return wrapper
}

// By the button's words, or by its title where it shows a sign only.
function press(wrapper: Awaited<ReturnType<typeof mountPage>>, text: string) {
  const found = wrapper.findAll('button').find((b) => b.text().trim() === text || b.attributes('title') === text)
  if (!found) throw new Error(`no button with text "${text}"`)
  return found.trigger('click')
}

// The server's answer is another one after every change, so the table is current only if the page asks again.
describe('the comparison is read again after a change (ginsys/shelly-manager#1067)', () => {
  let answer = 'before'

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    answer = 'before'
    api.getDeviceTemplatesNew.mockResolvedValue({ templates: [{ id: 3, name: 'House' }], template_ids: [3] } as any)
    api.getDeviceOverridesNew.mockResolvedValue({ overrides: { owner: 'x' } } as any)
    api.getDesiredConfigNew.mockImplementation(async () => ({ config: {}, sources: {}, comparison: { read_at: answer, differs: 0, lines: [] } }) as any)
    api.getConfigStatusNew.mockResolvedValue({ config_applied: false, pending_changes: true } as any)
    const changed = async (result: unknown) => {
      answer = 'after'
      return result as any
    }
    api.setDeviceOverridesNew.mockImplementation(() => changed({ overrides: {} }))
    api.removeDeviceTemplateNew.mockImplementation(() => changed([]))
    api.deleteDeviceOverridesNew.mockImplementation(() => changed(undefined))
    api.applyDeviceConfigNew.mockImplementation(() => changed({ success: true, applied_count: 1, failed_count: 0 }))
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each([
    ['a save', ['Edit', 'Save']],
    ['a template change', ['Remove']],
    ['clearing the overrides', ['Clear All']],
    ['an apply', ['Apply Config']],
  ])('after %s', async (_, buttons) => {
    const wrapper = await mountPage()
    const store = useDeviceConfigNewStore()
    expect(store.comparison?.read_at).toBe('before')

    for (const text of buttons) await press(wrapper, text)
    await flushPromises()

    expect(store.comparison?.read_at).toBe('after')
  })

  it('when the History tab reports a rollback', async () => {
    const wrapper = await mountPage()
    const store = useDeviceConfigNewStore()
    answer = 'after'

    await (wrapper.vm as unknown as { reloadReading: () => unknown }).reloadReading()
    await flushPromises()

    expect(store.comparison?.read_at).toBe('after')
  })
})
