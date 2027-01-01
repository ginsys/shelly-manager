import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import type { ConfigSchema } from '@/api/typedConfig'

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '1' } }),
  useRouter: () => ({ push: vi.fn() }),
}))

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return {
    ...actual,
    getTemplate: vi.fn(),
    updateTemplate: vi.fn(),
    deleteTemplate: vi.fn(),
    getTemplateFit: vi.fn(),
    assignTemplateToDevice: vi.fn(),
    listDeviceTypes: vi.fn(),
  }
})

vi.mock('@/api/passwords', () => ({ getPasswordsToEnter: vi.fn() }))

import { getPasswordsToEnter } from '@/api/passwords'
import { getConfigSchema } from '@/api/typedConfig'
import {
  deleteTemplate,
  getTemplate,
  updateTemplate,
  TemplateSaveError,
  assignTemplateToDevice,
  getTemplateFit,
  listDeviceTypes,
} from '@/api/templates'
import { dismissNotice, notice } from '@/composables/useNotice'
import TemplateDetailPage from '../TemplateDetailPage.vue'

const schema: ConfigSchema = {
  type: 'object',
  'x-apply-supported': true,
  properties: {
    power_metering: {
      type: 'object',
      title: 'Power Metering',
      properties: {
        max_power: { type: 'integer', minimum: 0, default: 2500, 'x-applicable': true },
      },
    },
  },
}

const stored = {
  id: 1, name: 'plugs', description: '', scope: 'global', created_at: '', updated_at: '', config: {},
}

function mountPage() {
  return mount(TemplateDetailPage, { global: { stubs: { 'router-link': true } } })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

const toolbarButton = (wrapper: ReturnType<typeof mountPage>, label: string) =>
  wrapper.findAll('.toolbar .btn').find(b => b.text() === label)!

const refusal = () => new TemplateSaveError('Validation failed',
  [{ path: 'relay.auto_of', message: 'Unknown key "auto_of"' }])

describe('TemplateDetailPage template form', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
    vi.mocked(getTemplate).mockReset()
    vi.mocked(getTemplate).mockResolvedValue(stored as any)
    vi.mocked(updateTemplate).mockReset()
    vi.mocked(deleteTemplate).mockReset()
    vi.mocked(getTemplateFit).mockReset()
    vi.mocked(getTemplateFit).mockResolvedValue([])
    vi.mocked(assignTemplateToDevice).mockReset()
  })

  // A save refreshes the page. The device list stays mounted, so an assign still running updates the
  // list on screen, and the list is read again for the saved template.
  it('keeps the device list through a save that runs beside an assign', async () => {
    let assigned = false
    vi.mocked(getTemplateFit).mockImplementation(async () => [{
      id: 2, name: 'Hall switch', model: 'SHSW-1', assigned, other_model: false, unknown_generation: false,
      blocked: [], already_refused: [],
    }])
    const assign = deferred<any>()
    vi.mocked(assignTemplateToDevice).mockReturnValue(assign.promise)
    vi.mocked(updateTemplate).mockResolvedValue({ template: stored, affected_devices: 0 } as any)
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.find('input[type="checkbox"]').setValue(true)
    await wrapper.find('form').trigger('submit')

    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(getTemplateFit).toHaveBeenCalledTimes(2)
    assigned = true
    assign.resolve(undefined)
    await flushPromises()

    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-uses"]').text()).toContain('Hall switch')
    wrapper.unmount()
  })

  it('shows the error of a refused save while that edit stays open', async () => {
    vi.mocked(updateTemplate).mockRejectedValue(refusal())
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="template-save-errors"]').text()).toContain('Unknown key "auto_of"')
  })

  // Copy copies the config on screen: in edit mode that is the body being edited.
  it('Copy copies the edited body in edit mode and the saved one otherwise', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    vi.mocked(getTemplate).mockResolvedValue({ ...stored, config: { power_metering: { max_power: 100 } } } as any)
    const wrapper = mountPage()
    await flushPromises()
    const copy = () => wrapper.findAll('.header-row .btn').find(b => b.text() === 'Copy')!.trigger('click')
    await copy()
    expect(JSON.parse(writeText.mock.calls[0][0])).toEqual({ power_metering: { max_power: 100 } })
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    if (!wrapper.find('[data-section="power_metering"] .section-content').exists()) {
      await wrapper.find('[data-section="power_metering"] .section-header').trigger('click')
    }
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('1400')
    await copy()
    expect(JSON.parse(writeText.mock.calls[1][0])).toEqual({ power_metering: { max_power: 1400 } })
  })

  const editDisabled = (wrapper: ReturnType<typeof mountPage>) =>
    toolbarButton(wrapper, 'Edit').attributes('disabled') !== undefined

  async function startSaveThenCancel(wrapper: ReturnType<typeof mountPage>) {
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await toolbarButton(wrapper, 'Cancel').trigger('click')
  }

  // Save, then Cancel before the answer: the answer belongs to the cancelled edit. Edit stays off
  // until the save has settled, so no new edit can be open when the answer arrives.
  it('a save refusal that arrives after the edit was cancelled leaves no field list behind', async () => {
    const pending = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await startSaveThenCancel(wrapper)
    expect(editDisabled(wrapper)).toBe(true)
    pending.reject(refusal())
    await flushPromises()
    expect(editDisabled(wrapper)).toBe(false)
    expect(wrapper.find('[data-testid="template-save-errors"]').exists()).toBe(false)
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="template-save-errors"]').exists()).toBe(false)
  })

  it('a save that finishes after the edit was cancelled leaves the page out of edit mode', async () => {
    const pending = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await startSaveThenCancel(wrapper)
    pending.resolve({ template: stored })
    await flushPromises()
    expect(wrapper.find('[data-testid="save-template"]').exists()).toBe(false)
    expect(editDisabled(wrapper)).toBe(false)
  })

  // Saved 200 over a stored 100, then Cancel. While the refresh after the save is pending, Edit
  // must not start: it would copy 100, the refresh would then show 200, and an unchanged Save would
  // send 100 and undo the saved change.
  it('an edit cannot start while the refresh after a cancelled save is pending', async () => {
    const stored100 = { ...stored, config: { power_metering: { max_power: 100 } } }
    const stored200 = { ...stored, config: { power_metering: { max_power: 200 } } }
    const refresh = deferred<any>()
    vi.mocked(getTemplate).mockResolvedValueOnce(stored100 as any).mockReturnValueOnce(refresh.promise)
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(save.promise).mockResolvedValue({ template: stored200 } as any)
    const wrapper = mountPage()
    await startSaveThenCancel(wrapper)
    save.resolve({ template: stored200 })
    await flushPromises()
    // The refresh GET is pending. Try Edit anyway.
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    refresh.resolve(stored200)
    await flushPromises()
    const edit = wrapper.findAll('.toolbar .btn').find(b => b.text() === 'Edit')
    if (edit) await edit.trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    const second = vi.mocked(updateTemplate).mock.calls[1]
    expect(second[1]).not.toHaveProperty('config')
  })

  // The refresh failed, so the page holds the template as it was before the save and shows an
  // error instead of it. An edit would start from that old copy and its Save would undo the saved
  // change, so Edit stays off while the error shows.
  it('Edit stays off when the refresh after a save fails', async () => {
    vi.mocked(getTemplate).mockResolvedValueOnce(stored as any).mockRejectedValueOnce(new Error('refresh down'))
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(save.promise)
    const wrapper = mountPage()
    await startSaveThenCancel(wrapper)
    expect(editDisabled(wrapper)).toBe(true)
    save.resolve({ template: stored })
    await flushPromises()
    expect(wrapper.text()).toContain('refresh down')
    expect(editDisabled(wrapper)).toBe(true)
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="save-template"]').exists()).toBe(false)
  })

  // Two Save clicks: the first failing must not release Edit while the second still runs.
  it('a second Save click while a save is pending sends nothing', async () => {
    const first = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(first.promise)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    expect(vi.mocked(updateTemplate)).toHaveBeenCalledTimes(1)
    first.reject(refusal())
    await flushPromises()
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
  })

  it('a save that succeeds in the same edit leaves edit mode and shows the refreshed template', async () => {
    const renamed = { ...stored, name: 'renamed' }
    vi.mocked(getTemplate).mockResolvedValueOnce(stored as any).mockResolvedValueOnce(renamed as any)
    vi.mocked(updateTemplate).mockResolvedValueOnce({ template: renamed, affected_devices: 3 } as any)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="save-template"]').exists()).toBe(false)
    expect(wrapper.find('.title').text()).toBe('renamed')
    expect(editDisabled(wrapper)).toBe(false)
  })

  it('Delete is off while a save is pending and does nothing', async () => {
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(save.promise)
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    const del = wrapper.find('.btn.danger')
    expect(del.attributes('disabled')).toBeDefined()
    await del.trigger('click')
    expect(confirmSpy).not.toHaveBeenCalled()
    expect(vi.mocked(deleteTemplate)).not.toHaveBeenCalled()
    save.reject(refusal())
    await flushPromises()
    expect(wrapper.find('.btn.danger').attributes('disabled')).toBeUndefined()
    confirmSpy.mockRestore()
  })

  it('Edit comes back when the save itself fails', async () => {
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(save.promise)
    const alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    const wrapper = mountPage()
    await startSaveThenCancel(wrapper)
    save.reject(new Error('server down'))
    await flushPromises()
    expect(editDisabled(wrapper)).toBe(false)
    alertSpy.mockRestore()
  })
})

// ginsys/shelly-manager#614: every outcome shows on the page, never in a browser alert.
describe('TemplateDetailPage outcomes of its actions', () => {
  let alertSpy: ReturnType<typeof vi.spyOn>
  const panel = (wrapper: ReturnType<typeof mountPage>) => wrapper.find('[data-testid="template-action-error"]')
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
    vi.mocked(getTemplate).mockReset()
    vi.mocked(getTemplate).mockResolvedValue(stored as any)
    vi.mocked(updateTemplate).mockReset()
    vi.mocked(deleteTemplate).mockReset()
    alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    dismissNotice()
  })

  afterEach(() => {
    alertSpy.mockRestore()
    vi.restoreAllMocks()
  })

  it('shows a save that fails for another reason than a refusal in a panel', async () => {
    vi.mocked(updateTemplate).mockRejectedValue(new Error('server down'))
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()

    expect(panel(wrapper).text()).toContain('server down')
    expect(panel(wrapper).text()).toContain('Save template')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  it('removes the failure of a save once the retry succeeds', async () => {
    vi.mocked(updateTemplate).mockRejectedValueOnce(new Error('network down'))
    vi.mocked(updateTemplate).mockResolvedValueOnce({ affected_devices: 0 } as any)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(panel(wrapper).exists()).toBe(true)

    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()

    expect(panel(wrapper).exists()).toBe(false)
  })

  it('removes the failure of a copy once the retry succeeds', async () => {
    const writeText = vi.fn().mockRejectedValueOnce(new Error('NotAllowedError')).mockResolvedValueOnce(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const wrapper = mountPage()
    await flushPromises()
    const copy = () => wrapper.findAll('.header-row .btn').find(b => b.text() === 'Copy')!.trigger('click')
    await copy()
    await flushPromises()
    expect(panel(wrapper).exists()).toBe(true)

    await copy()
    await flushPromises()

    expect(panel(wrapper).exists()).toBe(false)
  })

  it('shows a delete that fails in a panel', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(deleteTemplate).mockRejectedValue(new Error('template is in use'))
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.find('.btn.danger').trigger('click')
    await flushPromises()

    expect(panel(wrapper).text()).toContain('template is in use')
    expect(panel(wrapper).text()).toContain('Delete template')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  it('shows a copy that fails in a panel', async () => {
    const writeText = vi.fn().mockRejectedValue(new Error('NotAllowedError'))
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.findAll('.header-row .btn').find(b => b.text() === 'Copy')!.trigger('click')
    await flushPromises()

    expect(panel(wrapper).text()).toContain('Copy config')
    expect(panel(wrapper).text()).toContain('clipboard')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  // ginsys/shelly-manager#701: the save worked and the refresh after it failed on a page left meanwhile.
  it('shows a failed refresh after a save in the app notice when the page was left meanwhile', async () => {
    const refresh = deferred<any>()
    vi.mocked(updateTemplate).mockResolvedValue({ template: stored, affected_devices: 0 } as any)
    vi.mocked(getTemplate).mockResolvedValueOnce(stored as any).mockReturnValueOnce(refresh.promise)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    wrapper.unmount()
    refresh.reject(new Error('refresh down'))
    await flushPromises()

    expect(notice.value?.message).toContain('refresh down')
    expect(notice.value?.context?.action).toBe('Load template')
  })

  it('shows a refused save in the app notice when the page was left meanwhile', async () => {
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValue(save.promise)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    wrapper.unmount()
    save.reject(refusal())
    await flushPromises()

    expect(notice.value?.message).toContain('Validation failed')
  })

  // Review round 5: the form is gone after Cancel, and the page is still open, so the page panel says it.
  it('shows a refused save in the page panel when the edit was cancelled meanwhile', async () => {
    const save = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValue(save.promise)
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await toolbarButton(wrapper, 'Cancel').trigger('click')
    save.reject(refusal())
    await flushPromises()

    expect(panel(wrapper).text()).toContain('Validation failed')
    expect(panel(wrapper).text()).toContain('Save template')
    expect(wrapper.find('[data-testid="template-save-errors"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // ginsys/shelly-manager#1190
  it('says on the card of every device where a send leaves a setting out', async () => {
    vi.mocked(getTemplate).mockResolvedValue({
      ...stored,
      every_device: { fits: true, refused: [], left_out: [{ name: 'LED Indicator', models: ['Shelly 1'] }] },
    } as any)
    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.findAll('[data-testid="left-out"]').map(li => li.text()))
      .toEqual(['LED Indicator: not on Shelly 1; a send leaves it out there.'])
    wrapper.unmount()
  })

  it('keeps a refused save out of the app notice while its form is open', async () => {
    vi.mocked(updateTemplate).mockRejectedValue(refusal())
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()

    expect(notice.value).toBeNull()
    wrapper.unmount()
  })

  // ginsys/shelly-manager#1203: the page says which devices can take a template, never the stored value.
  const which = (wrapper: ReturnType<typeof mountPage>) => wrapper.get('[data-testid="which-devices"]').text()
  const oneModel = { ...stored, scope: 'device_type', device_type: 'SHPLG-S' }

  async function shown(template: Record<string, unknown>) {
    vi.mocked(getTemplate).mockResolvedValue(template as any)
    vi.mocked(getTemplateFit).mockResolvedValue([])
    const wrapper = mountPage()
    await flushPromises()
    return wrapper
  }

  it('shows a stored group template as All models and saves it without a scope', async () => {
    vi.mocked(updateTemplate).mockResolvedValue({ template: stored, affected_devices: 0 } as any)
    const wrapper = await shown({ ...stored, scope: 'group' })
    expect(which(wrapper)).toBe('Which devices can take it: All models')
    // No word boundaries: the text of neighbouring elements is joined without a space. The device list of the
    // page has its own words and is not one of the places.
    expect(wrapper.find('.content').text()).not.toMatch(/device_type|global|group|scope/i)
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(updateTemplate).toHaveBeenCalledWith(1, { name: 'plugs', description: '' })
    wrapper.unmount()
  })

  it('names the model of a one-model template', async () => {
    vi.mocked(listDeviceTypes).mockResolvedValue([{ device_type: 'SHPLG-S', name: 'Shelly Plug S', generation: 1 }])
    const wrapper = await shown(oneModel)
    expect(which(wrapper)).toBe('Which devices can take it: Shelly Plug S')
    expect(wrapper.find('.content').text()).not.toMatch(/device_type|scope/i)
    wrapper.unmount()
  })

  it('shows the code of the model when the model names cannot be read', async () => {
    vi.mocked(listDeviceTypes).mockRejectedValue(new Error('down'))
    const wrapper = await shown(oneModel)
    expect(which(wrapper)).toBe('Which devices can take it: SHPLG-S')
    wrapper.unmount()
  })
})

// ginsys/shelly-manager#1220: a template whose saved values are gone says so, and not that it has them.
describe('TemplateDetailPage with lost values', () => {
  const password = { type: 'string', format: 'password', 'x-applicable': true } as const
  const withSecrets: ConfigSchema = {
    type: 'object',
    'x-apply-supported': true,
    properties: {
      wifi: {
        type: 'object', title: 'Wi-Fi',
        properties: {
          ssid: { type: 'string', 'x-applicable': true }, password,
          ap: { type: 'object', title: 'Access point', properties: { pass: password } },
        },
      },
      mqtt: {
        type: 'object', title: 'MQTT',
        properties: { user: { type: 'string', 'x-applicable': true }, password: { ...password, 'x-no-device': true } },
      },
      network: {
        type: 'object', title: 'Network',
        properties: {
          wifi: {
            type: 'object', title: 'Wi-Fi',
            properties: {
              sta: { type: 'object', title: 'Station', properties: { pass: { ...password, 'x-applicable': false } } },
            },
          },
        },
      },
      relay: {
        type: 'object', title: 'Relay',
        properties: {
          relays: {
            type: 'array',
            items: { type: 'object', properties: { id: { type: 'integer' }, name: { type: 'string', 'x-applicable': true } } },
          },
        },
      },
      actions: {
        type: 'array', title: 'Actions',
        items: {
          type: 'object',
          properties: {
            name: { type: 'string', 'x-applicable': true },
            secret_urls: { type: 'array', items: { type: 'string' }, 'x-applicable': true },
          },
        },
      },
    },
  }
  const saved = {
    ...stored, config: { wifi: { ssid: 'House' } },
    stored_secrets: ['wifi.password'], has_wifi_password: true,
  }
  // As the server reads a template whose values are gone: a lost password is in neither config nor
  // stored_secrets, a lost text holds the mark, and an action comes without its lost addresses.
  const gone = {
    ...stored,
    config: {
      wifi: { ssid: 'House' }, mqtt: { user: 'enc:lost' },
      relay: { relays: [{ id: 0, name: 'enc:lost' }] }, actions: [{ name: 'btn_on_url', index: 0 }],
    },
    stored_secrets: [],
  }
  const lose = (...fields: string[]) => vi.mocked(getPasswordsToEnter)
    .mockResolvedValue({ places: [{ kind: 'template', id: 1, name: 'plugs', missing: [], fields }], storedReadable: false })

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
    vi.mocked(getConfigSchema).mockResolvedValue(withSecrets)
    vi.mocked(getTemplate).mockReset()
    vi.mocked(getTemplate).mockResolvedValue(gone as any)
    vi.mocked(updateTemplate).mockReset()
    vi.mocked(updateTemplate).mockResolvedValue({ template: gone, affected_devices: 0 } as any)
    vi.mocked(getTemplateFit).mockReset()
    vi.mocked(getTemplateFit).mockResolvedValue([])
    vi.mocked(getPasswordsToEnter).mockReset()
    lose('actions.0.secret_urls', 'mqtt.user', 'relay.relays.0.name', 'wifi.ap.pass', 'wifi.password')
  })

  async function editing() {
    const wrapper = mountPage()
    await flushPromises()
    await toolbarButton(wrapper, 'Edit').trigger('click')
    await flushPromises()
    for (const section of ['wifi', 'mqtt', 'relay', 'actions']) {
      if (!wrapper.find(`[data-section="${section}"] .section-content`).exists()) {
        await wrapper.find(`[data-section="${section}"] .section-header`).trigger('click')
      }
    }
    return wrapper
  }
  const at = (wrapper: ReturnType<typeof mountPage>, path: string) => wrapper.find(`[data-path="${path}"]`)
  const box = (wrapper: ReturnType<typeof mountPage>, path: string) => at(wrapper, path).find('input')
  const save = async (wrapper: ReturnType<typeof mountPage>) => {
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
  }

  it('says under Secrets that they are to enter again', async () => {
    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid="secrets-lost"]').text()).toBe('to enter again')
    expect(wrapper.text()).not.toContain('has secrets')
    wrapper.unmount()
  })

  it('shows an empty box for each, with no mask, and sends neither while nothing is typed', async () => {
    const wrapper = await editing()

    for (const path of ['wifi.password', 'wifi.ap.pass', 'mqtt.user']) {
      expect(at(wrapper, path).find('[data-note="lost"]').text()).toBe('Not saved here. Type it again.')
      expect(box(wrapper, path).element.value).toBe('')
    }
    expect(box(wrapper, 'wifi.password').attributes('placeholder')).toBe('')
    expect(at(wrapper, 'wifi.password').text()).not.toContain('••••')
    expect(at(wrapper, 'wifi.password').find('[data-action="clear-secret"]').text()).toBe('Remove this password')
    // Typed and emptied again, both are as they were: the update leaves the config out.
    for (const path of ['wifi.password', 'mqtt.user']) {
      await box(wrapper, path).setValue('x')
      await box(wrapper, path).setValue('')
    }
    await save(wrapper)

    expect(vi.mocked(updateTemplate).mock.calls[0][1]).not.toHaveProperty('config')
    // The page is read again after the save, and the list with it.
    expect(getPasswordsToEnter).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  const note = (wrapper: ReturnType<typeof mountPage>, path: string, kind = 'lost') =>
    at(wrapper, path).find(`[data-note="${kind}"]`)
  const removal = (wrapper: ReturnType<typeof mountPage>) => at(wrapper, 'wifi.password').find('[data-action="clear-secret"]')
  const sent = () => vi.mocked(updateTemplate).mock.calls[0][1].config as any

  it('removes a lost password on request', async () => {
    const wrapper = await editing()
    await removal(wrapper).trigger('click')

    expect(note(wrapper, 'wifi.password').exists()).toBe(false)
    expect(note(wrapper, 'wifi.password', 'clears-secret').text()).toBe('The stored password is removed when you save.')
    await save(wrapper)

    expect(sent()).toEqual({ ...gone.config, wifi: { ssid: 'House', password: '' } })
    wrapper.unmount()
  })

  it('shows a lost password as lost again after Reset', async () => {
    const wrapper = await editing()
    await removal(wrapper).trigger('click')
    await at(wrapper, 'wifi.password').find('[data-action="reset"]').trigger('click')

    expect(note(wrapper, 'wifi.password').text()).toBe('Not saved here. Type it again.')
    expect(box(wrapper, 'wifi.password').element.value).toBe('')
    expect(removal(wrapper).text()).toBe('Remove this password')
    await save(wrapper)

    expect(vi.mocked(updateTemplate).mock.calls[0][1]).not.toHaveProperty('config')
    wrapper.unmount()
  })

  it('shows a lost name in a list as not saved, and keeps it while nothing is typed', async () => {
    const wrapper = await editing()
    const name = 'relay.relays.0.name'

    expect(note(wrapper, name).text()).toBe('Not saved here. Type it again.')
    expect(box(wrapper, name).element.value).toBe('')
    expect(at(wrapper, 'relay.relays.0').find('legend').text()).toBe('Item 0')
    await box(wrapper, 'wifi.ssid').setValue('Shed')
    await save(wrapper)

    expect(sent().relay.relays[0].name).toBe('enc:lost')
    wrapper.unmount()
  })

  it('leaves a lost name as it was when it is typed and emptied again', async () => {
    const wrapper = await editing()
    await box(wrapper, 'relay.relays.0.name').setValue('x')
    await box(wrapper, 'relay.relays.0.name').setValue('')
    await save(wrapper)

    expect(vi.mocked(updateTemplate).mock.calls[0][1]).not.toHaveProperty('config')
    wrapper.unmount()
  })

  // A lost password holds no value, so the form must count its name as held to keep its box.
  const networkBox = async (path: string) => {
    lose(path)
    const wrapper = await editing()
    const section = wrapper.find('[data-section="network"]')
    expect(section.exists()).toBe(true)
    if (!section.find('.section-content').exists()) await section.find('.section-header').trigger('click')
    return wrapper
  }

  it('keeps the box of a lost password that no device in use can take, and offers to remove it', async () => {
    lose('mqtt.password')
    const wrapper = await editing()

    const remove = at(wrapper, 'mqtt.password').find('[data-action="clear-secret"]')
    expect(remove.text()).toBe('Remove this password')
    await remove.trigger('click')
    await save(wrapper)

    expect(sent().mqtt.password).toBe('')
    wrapper.unmount()
  })

  it('treats a lost password that apply cannot write as a saved one, and removes it', async () => {
    const path = 'network.wifi.sta.pass'
    const wrapper = await networkBox(path)

    expect(note(wrapper, path).text()).toBe('Not saved here.')
    expect(box(wrapper, path).attributes('disabled')).toBeDefined()
    await at(wrapper, path).find('[data-action="remove"]').trigger('click')
    await flushPromises()
    expect(at(wrapper, path).exists()).toBe(false)
    await save(wrapper)

    expect(sent().network.wifi.sta.pass).toBeNull()
    wrapper.unmount()
  })

  it('puts the note under a JSON box that holds something lost, and keeps its text', async () => {
    const wrapper = await editing()

    expect(note(wrapper, 'actions').text()).toBe('Not saved here. Type it again.')
    const text = at(wrapper, 'actions').find('textarea').element
    expect(text.compareDocumentPosition(note(wrapper, 'actions').element)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(JSON.parse(text.value)).toEqual(gone.config.actions)
    wrapper.unmount()
  })

  it('prints no mark before Edit, in neither view', async () => {
    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('.config-view').text()).toContain('Not saved here.')
    expect(wrapper.find('.config-view').text()).toContain('Item 0')
    expect(wrapper.text()).not.toContain('enc:lost')
    await wrapper.findAll('button').find((b) => b.text() === 'Raw JSON')!.trigger('click')

    const raw = wrapper.find('textarea.code').element as HTMLTextAreaElement
    expect(raw.value).toContain('"Not saved here."')
    expect(raw.value).not.toContain('enc:lost')
    wrapper.unmount()
  })

  it('removes a lost text that apply cannot write as it removes a saved one', async () => {
    const path = 'network.wifi.sta.ssid'
    const schema = structuredClone(withSecrets) as any
    schema.properties.network.properties.wifi.properties.sta.properties.ssid = { type: 'string', 'x-applicable': false }
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
    const after = async (ssid: string, ...lost: string[]) => {
      vi.mocked(getTemplate).mockResolvedValue({ ...saved, config: { network: { wifi: { sta: { ssid } } } } } as any)
      vi.mocked(updateTemplate).mockClear()
      lose(...lost)
      const wrapper = await editing()
      const section = wrapper.find('[data-section="network"]')
      if (!section.find('.section-content').exists()) await section.find('.section-header').trigger('click')
      await at(wrapper, path).find('[data-action="remove"]').trigger('click')
      await flushPromises()
      const shown = at(wrapper, path).exists()
      await save(wrapper)
      const body = vi.mocked(updateTemplate).mock.calls[0][1]
      wrapper.unmount()
      return { shown, body }
    }

    const saw = await after('House')
    expect(saw.shown).toBe(false)
    expect(await after('enc:lost', path)).toEqual(saw)
  })

  it('prints a text that only ends like the mark as it is', async () => {
    const ssid = 'Lamp "enc:lost'
    vi.mocked(getTemplate).mockResolvedValue({ ...saved, config: { wifi: { ssid } } } as any)
    vi.mocked(getPasswordsToEnter).mockResolvedValue({ places: [], storedReadable: false })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.findAll('button').find((b) => b.text() === 'Raw JSON')!.trigger('click')

    const raw = wrapper.find('textarea.code').element as HTMLTextAreaElement
    expect(JSON.parse(raw.value)).toEqual({ wifi: { ssid } })
    wrapper.unmount()
  })

  it('says that it could not check', async () => {
    vi.mocked(getTemplate).mockResolvedValue(saved as any)
    vi.mocked(getPasswordsToEnter).mockRejectedValue(new Error('no answer'))
    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid="lost-unknown"]').text()).toBe('Could not check which passwords are missing here.')
    expect(wrapper.text()).toContain('has secrets')
    wrapper.unmount()
  })

  it('shows nothing new where nothing of this template is lost', async () => {
    vi.mocked(getTemplate).mockResolvedValue(saved as any)
    vi.mocked(getPasswordsToEnter).mockResolvedValue({ places: [], storedReadable: false })
    const wrapper = await editing()

    expect(wrapper.text()).toContain('has secrets')
    expect(wrapper.find('[data-testid="lost-unknown"]').exists()).toBe(false)
    expect(wrapper.find('[data-note="lost"]').exists()).toBe(false)
    expect(at(wrapper, 'wifi.password').find('[data-action="clear-secret"]').text()).toBe('Clear stored password')
    wrapper.unmount()
  })
})
