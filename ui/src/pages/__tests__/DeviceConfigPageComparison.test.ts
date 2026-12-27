import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import DeviceConfigPage from '../DeviceSettingsTab.vue'
import DeviceSettingsTable from '@/components/config/DeviceSettingsTable.vue'
import * as configNewApi from '@/api/configNew'
import * as deviceConfigApi from '@/api/deviceConfig'
import { forgetReads, write } from './deviceTabs'

vi.mock('@/api/deviceConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/deviceConfig')>()),
  getStoredDeviceConfig: vi.fn(),
  getTypedReading: vi.fn(),
  readDeviceSettings: vi.fn(),
}))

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
    global: {
      plugins: [router],
      stubs: {
        RouterLink: true,
        DeviceSettingsTable: {
          name: 'DeviceSettingsTable',
          props: (DeviceSettingsTable as unknown as { props: Record<string, unknown> }).props,
          template: '<div />',
          methods: { reloadSchema() {} },
        },
      },
    },
  })
  await flushPromises()
  // Save waits for the table's answer about the schema, which the stub never gives by itself.
  wrapper.getComponent({ name: 'DeviceSettingsTable' }).vm.$emit('schema', null)
  return wrapper
}

// By the button's words, or by its name where it shows a sign only.
function press(wrapper: Awaited<ReturnType<typeof mountPage>>, text: string) {
  const found = wrapper.findAll('button').find((b) => b.text().trim() === text || b.attributes('aria-label') === text)
  if (!found) throw new Error(`no button with text "${text}"`)
  return found.trigger('click')
}

// What the table is given, which is all it shows.
const given = (wrapper: Awaited<ReturnType<typeof mountPage>>) => wrapper.getComponent(DeviceSettingsTable).props()

// The server's answer is another one after every change, so the table is current only if the page asks again.
describe('the comparison is read again after a change (ginsys/shelly-manager#1067)', () => {
  let answer = 'before'

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    forgetReads()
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
    ['a save', ['type', 'Save only']],
    ['a template change', ['Remove template House']],
    ['clearing the overrides', ['reset', 'Save only']],
    ['an apply', ['Send to device']],
  ])('after %s', async (_, buttons) => {
    const wrapper = await mountPage()
    expect(given(wrapper).comparison?.read_at).toBe('before')

    for (const text of buttons) {
      // A save takes a change, which the stubbed table gives.
      if (text === 'type') await write(wrapper, { owner: 'typed' })
      else if (text === 'reset') wrapper.getComponent({ name: 'DeviceSettingsTable' }).vm.$emit('resetAll')
      else await press(wrapper, text)
      await flushPromises()
    }
    await flushPromises()

    expect(given(wrapper).comparison?.read_at).toBe('after')
  })

  it('gives up the old verdict where the page cannot be loaded again after a change', async () => {
    const wrapper = await mountPage()
    api.getDesiredConfigNew.mockRejectedValue(new Error('down'))

    await press(wrapper, 'Remove template House')
    await flushPromises()

    expect(given(wrapper).comparison).toBeNull()
  })

  it('asks again when a read of the device ends, and offers no apply until that answer is there', async () => {
    const wrapper = await mountPage()
    // "Read again" loads the page too, so more than one answer can be open.
    const open: (() => void)[] = []
    const arrive = () => open.splice(0).forEach((answerIt) => answerIt())
    api.getDesiredConfigNew.mockImplementation(() => new Promise((resolve) => {
      open.push(() => resolve({ config: {}, sources: {}, comparison: { read_at: 'read', differs: 0, lines: [] } } as any))
    }))
    const apply = () => wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.element.disabled

    wrapper.getComponent(DeviceSettingsTable).vm.$emit('read')
    await flushPromises()
    expect(deviceConfigApi.readDeviceSettings).toHaveBeenCalledWith('7')
    // "Read again" loads the page too, and its button waits for that load.
    expect([apply(), given(wrapper).readBusy, given(wrapper).readOff]).toEqual([true, true, true])

    arrive()
    await flushPromises()
    expect([apply(), given(wrapper).readBusy, given(wrapper).readOff]).toEqual([false, false, false])
    expect(given(wrapper).comparison?.read_at).toBe('read')
  })

  it('lists what only the reading holds no longer than that reading is there', async () => {
    const stored = (sync_status: string) => ({ device_id: 7, sync_status, last_synced: '2026-12-25T09:00:00Z', config: {} }) as any
    vi.mocked(deviceConfigApi.getStoredDeviceConfig).mockResolvedValue(stored('synced'))
    vi.mocked(deviceConfigApi.readDeviceSettings).mockResolvedValue(stored('synced'))
    vi.mocked(deviceConfigApi.getTypedReading).mockResolvedValue({ configuration: { raw: { uptime: 4 } }, since_before: null } as any)
    const wrapper = await mountPage()
    expect(given(wrapper).extra).toEqual({ uptime: 4 })

    // A rollback leaves a row that no read stored.
    vi.mocked(deviceConfigApi.getStoredDeviceConfig).mockResolvedValue(stored('pending'))
    await (wrapper.vm as unknown as { reloadReading: () => unknown }).reloadReading()
    await flushPromises()

    expect(given(wrapper).extra).toBeNull()

    // The same where the row can no longer be fetched at all.
    vi.mocked(deviceConfigApi.getStoredDeviceConfig).mockResolvedValue(stored('synced'))
    const reload = () => (wrapper.vm as unknown as { reloadReading: () => unknown }).reloadReading()
    await reload()
    await flushPromises()
    expect(given(wrapper).extra).toEqual({ uptime: 4 })
    vi.mocked(deviceConfigApi.getStoredDeviceConfig).mockRejectedValue(new Error('down'))
    await reload()
    await flushPromises()

    expect(given(wrapper).extra).toBeNull()
  })
})
