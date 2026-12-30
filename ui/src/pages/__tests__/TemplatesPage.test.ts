import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { defineComponent, h } from 'vue'
import type { ConfigSchema } from '@/api/typedConfig'

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

vi.mock('@/api/templates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/templates')>()
  return {
    ...actual,
    listTemplates: vi.fn(),
    listDeviceTypes: vi.fn(),
    createTemplate: vi.fn(),
    updateTemplate: vi.fn(),
    deleteTemplate: vi.fn(),
  }
})

import { getConfigSchema } from '@/api/typedConfig'
import {
  createTemplate,
  deleteTemplate,
  listDeviceTypes,
  listTemplates,
  updateTemplate,
  TemplateSaveError,
} from '@/api/templates'
import { dismissNotice, notice } from '@/composables/useNotice'
import TemplatesPage from '../TemplatesPage.vue'
import { useTemplatesStore } from '@/stores/templates'

// A cut-down template schema, in the shape GET /config/schema returns.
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

function mountPage() {
  return mount(TemplatesPage, { global: { stubs: { 'router-link': true } } })
}

async function openCreate(wrapper: ReturnType<typeof mountPage>) {
  await wrapper.find('.toolbar .btn.primary').trigger('click')
  await flushPromises()
}

async function openSection(wrapper: ReturnType<typeof mountPage>, section: string) {
  if (!wrapper.find(`[data-section="${section}"] .section-content`).exists()) {
    await wrapper.find(`[data-section="${section}"] .section-header`).trigger('click')
  }
}

describe('TemplatesPage template form', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
    vi.mocked(listTemplates).mockReset()
    vi.mocked(listTemplates).mockResolvedValue([])
    vi.mocked(listDeviceTypes).mockReset()
    vi.mocked(listDeviceTypes).mockResolvedValue([
      { device_type: 'SHPLG-S', name: 'Shelly Plug S', generation: 1 },
      { device_type: 'SHSW-1', name: 'Shelly 1', generation: 1 },
    ])
    vi.mocked(createTemplate).mockReset()
    vi.mocked(updateTemplate).mockReset()
  })

  it('a new global template gets the template schema and starts empty', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    expect(getConfigSchema).toHaveBeenCalledWith(undefined, undefined, 'global')
    await openSection(wrapper, 'power_metering')
    // Empty start: the field holds no value, and the default is offered.
    expect((wrapper.find('[data-path="power_metering.max_power"] input').element as HTMLInputElement).value).toBe('')
    expect(wrapper.find('[data-path="power_metering.max_power"] [data-action="use-default"]').exists()).toBe(true)
  })

  it('saves only the fields set in the form', async () => {
    vi.mocked(createTemplate).mockResolvedValue({
      id: 1, name: 'plugs', scope: 'global', config: {}, created_at: '', updated_at: '',
    })
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('plugs')
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] [data-action="use-default"]').trigger('click')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(createTemplate).toHaveBeenCalledWith({
      name: 'plugs',
      description: '',
      scope: 'global',
      device_type: undefined,
      config: { power_metering: { max_power: 2500 } },
    })
  })

  it('the create dialog offers the device types the server lists, by name and code', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    const options = wrapper.findAll('[data-testid="template-device-type"] option').map((o) => o.text())
    expect(options).toEqual(['Select a model','Shelly Plug S (SHPLG-S)', 'Shelly 1 (SHSW-1)'])
  })

  it('creates a device_type template with the chosen code', async () => {
    vi.mocked(createTemplate).mockResolvedValue({
      id: 1, name: 'plugs', scope: 'device_type', device_type: 'SHSW-1', config: {}, created_at: '', updated_at: '',
    })
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('plugs')
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    await wrapper.find('[data-testid="template-device-type"]').setValue('SHSW-1')
    await flushPromises()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(createTemplate).toHaveBeenCalledWith(expect.objectContaining({ scope: 'device_type', device_type: 'SHSW-1' }))
  })

  it('a failed device type list keeps Save off and offers a retry, with no free text', async () => {
    vi.mocked(listDeviceTypes).mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    await flushPromises()
    expect(wrapper.find('[data-testid="device-types-error"]').text()).toContain('boom')
    expect(wrapper.find('select[data-testid="template-device-type"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('input[data-testid="template-device-type"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="retry-device-types"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="device-types-error"]').exists()).toBe(false)
    expect(wrapper.find('select[data-testid="template-device-type"]').attributes('disabled')).toBeUndefined()
  })

  it('a reload clears the earlier list, so a type chosen from it cannot be saved after the reload fails', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await flushPromises()
    await wrapper.find('.modal-actions button').trigger('click') // Cancel

    let rejectList: (e: Error) => void = () => {}
    vi.mocked(listDeviceTypes).mockReturnValueOnce(new Promise((_, reject) => { rejectList = reject }))
    await openCreate(wrapper)
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    // While the request is pending the earlier options are gone: only the placeholder is left.
    expect(wrapper.findAll('[data-testid="template-device-type"] option')).toHaveLength(1)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()

    rejectList(new Error('boom'))
    await flushPromises()
    expect(wrapper.find('[data-testid="device-types-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()
  })

  it('the answer of a closed dialog does not touch the list of the dialog that is open', async () => {
    let rejectA: (e: Error) => void = () => {}
    vi.mocked(listDeviceTypes).mockReturnValueOnce(new Promise((_, reject) => { rejectA = reject }))
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper) // request A stays pending
    await wrapper.find('.modal-actions button').trigger('click') // Cancel
    await openCreate(wrapper) // request B succeeds with the default list
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="template-device-type"] option')).toHaveLength(3)

    rejectA(new Error('late'))
    await flushPromises()
    expect(wrapper.findAll('[data-testid="template-device-type"] option')).toHaveLength(3)
    expect(wrapper.find('[data-testid="device-types-error"]').exists()).toBe(false)
  })

  it('a device_type template loads the schema of its model once the type is chosen', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="template-scope"]').setValue('device_type')
    expect(wrapper.find('[data-testid="template-needs-type"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()

    vi.mocked(getConfigSchema).mockClear()
    const input = wrapper.find('[data-testid="template-device-type"]')
    await input.setValue('SHPLG-S') // setValue fires input, then change
    await flushPromises()
    expect(getConfigSchema).toHaveBeenCalledTimes(1)
    expect(getConfigSchema).toHaveBeenCalledWith('SHPLG-S', undefined, undefined)
    expect(wrapper.find('[data-testid="template-needs-type"]').exists()).toBe(false)
  })

  it('an invalid field blocks save', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('-1')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()
  })

  // The server returns a saved password as has_auth_password and leaves the value out. The auth
  // section requires a password once it is enabled, so a name-only edit must not be blocked by
  // the value it cannot see, and must not send the config back without that value.
  const authSchema: ConfigSchema = {
    type: 'object',
    'x-apply-supported': true,
    properties: {
      auth: {
        type: 'object',
        title: 'Authentication',
        if: { properties: { enable: { const: true } } },
        then: { required: ['user', 'pass'] },
        properties: {
          enable: { type: 'boolean', 'x-applicable': true },
          user: { type: 'string', 'x-applicable': true },
          pass: { type: 'string', format: 'password', 'x-applicable': true },
        },
      },
      power_metering: schema.properties!.power_metering,
    },
  }
  const savedAuthTemplate = {
    id: 7, name: 'locked', description: '', scope: 'global', created_at: '', updated_at: '',
    config: { auth: { enable: true, user: 'admin' } }, has_auth_password: true,
  }

  async function openSavedTemplate(wrapper: ReturnType<typeof mountPage>) {
    await flushPromises()
    await wrapper.findAll('.action-btn').find(b => b.text() === 'Edit')!.trigger('click')
    await flushPromises()
  }

  it('a name-only edit of a template with a saved password saves and keeps the config out', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    vi.mocked(listTemplates).mockResolvedValue([savedAuthTemplate] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: savedAuthTemplate } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('.modal .form-input[type="text"]').setValue('renamed')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(updateTemplate).toHaveBeenCalledTimes(1)
    const sent = vi.mocked(updateTemplate).mock.calls[0][1] as Record<string, unknown>
    expect(sent.name).toBe('renamed')
    expect('config' in sent).toBe(false)
  })

  // The server keeps a password the body leaves out, so the edit saves without entering it again.
  it('a config edit that leaves out the saved password still saves', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    vi.mocked(listTemplates).mockResolvedValue([savedAuthTemplate] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: savedAuthTemplate } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('1400')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    const sent = vi.mocked(updateTemplate).mock.calls[0][1] as { config: { auth?: { pass?: string } } }
    expect(sent.config.auth?.pass).toBeUndefined()
  })

  // The server's refusal of a doubled action tells the reader to type this.
  it('sends the null typed for the addresses of an action', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue({
      type: 'object',
      'x-apply-supported': true,
      properties: {
        actions: {
          type: 'array',
          title: 'Actions',
          'x-applicable': true,
          items: {
            type: 'object',
            properties: {
              name: { type: 'string' },
              index: { type: 'integer' },
              secret_urls: { type: 'array', items: { type: 'string' } },
            },
          },
        },
      },
    })
    const saved = {
      ...savedAuthTemplate,
      config: { actions: [{ name: 'out_on_url', index: 0, secret_urls: ['********'] }] },
      has_auth_password: false,
    }
    vi.mocked(listTemplates).mockResolvedValue([saved] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: saved } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    await openSection(wrapper, 'actions')
    await wrapper.find('[data-path="actions"] textarea')
      .setValue('[{"name":"out_on_url","index":0,"secret_urls":null}]')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    const sent = vi.mocked(updateTemplate).mock.calls[0][1]
    expect(JSON.stringify(sent)).toContain('"secret_urls":null')
  })

  it('Clear stored password sends an empty string for that password', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    vi.mocked(listTemplates).mockResolvedValue([{ ...savedAuthTemplate, stored_secrets: ['auth.pass'] }] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: savedAuthTemplate } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    await openSection(wrapper, 'auth')
    await wrapper.find('[data-path="auth.pass"] [data-action="clear-secret"]').trigger('click')
    expect(wrapper.find('[data-path="auth.pass"] [data-note="clears-secret"]').exists()).toBe(true)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    const sent = vi.mocked(updateTemplate).mock.calls[0][1] as { config: { auth: { pass: string } } }
    expect(sent.config.auth.pass).toBe('')
  })

  // The network passwords are pointers like the other secrets: "" clears one on the server, so the
  // form offers Clear for them too.
  it('offers a Clear action for a saved network password', async () => {
    const networkSchema: ConfigSchema = {
      type: 'object',
      'x-apply-supported': true,
      properties: {
        network: {
          type: 'object',
          title: 'Network',
          properties: {
            wifi: {
              type: 'object',
              properties: {
                sta: {
                  type: 'object',
                  properties: { pass: { type: 'string', format: 'password', 'x-applicable': true } },
                },
              },
            },
          },
        },
        mqtt: {
          type: 'object',
          title: 'MQTT',
          properties: { pass: { type: 'string', format: 'password', 'x-applicable': true } },
        },
      },
    }
    const saved = {
      id: 10, name: 'net', description: '', scope: 'global', created_at: '', updated_at: '',
      config: {}, stored_secrets: ['network.wifi.sta.pass', 'mqtt.pass'],
    }
    vi.mocked(getConfigSchema).mockResolvedValue(networkSchema)
    vi.mocked(listTemplates).mockResolvedValue([saved] as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    await openSection(wrapper, 'network')
    await openSection(wrapper, 'mqtt')
    expect(wrapper.find('[data-path="mqtt.pass"] [data-action="clear-secret"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="network.wifi.sta.pass"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="network.wifi.sta.pass"] [data-action="clear-secret"]').exists()).toBe(true)
  })

  // The wifi password is not a required field of any schema. Setting another field and saving keeps
  // it, because the server keeps a password the body leaves out.
  it('a config edit that leaves out a saved password the schema does not require still saves', async () => {
    const wifiSchema: ConfigSchema = {
      type: 'object',
      'x-apply-supported': true,
      properties: {
        wifi: {
          type: 'object',
          title: 'WiFi',
          properties: {
            enable: { type: 'boolean', 'x-applicable': true },
            ssid: { type: 'string', 'x-applicable': true },
            password: { type: 'string', 'x-applicable': true },
          },
        },
        power_metering: schema.properties!.power_metering,
      },
    }
    const saved = {
      id: 9, name: 'office', description: '', scope: 'global', created_at: '', updated_at: '',
      config: { wifi: { enable: true, ssid: 'office' } }, has_wifi_password: true,
    }
    vi.mocked(getConfigSchema).mockResolvedValue(wifiSchema)
    vi.mocked(listTemplates).mockResolvedValue([saved] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: saved } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('1400')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
  })

  // A template is one layer of the configuration: another layer can give the field the body leaves
  // out, and the server accepts such a body.
  it('a partial template body is valid: a field another layer can give is not required', async () => {
    const partial = {
      id: 8, name: 'partial', description: '', scope: 'global', created_at: '', updated_at: '',
      config: { auth: { enable: true } }, has_auth_password: false,
    }
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    vi.mocked(listTemplates).mockResolvedValue([partial] as any)
    vi.mocked(updateTemplate).mockResolvedValue({ template: partial } as any)
    const wrapper = mountPage()
    await openSavedTemplate(wrapper)
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('1400')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    const sent = vi.mocked(updateTemplate).mock.calls[0][1] as { config?: Record<string, any> }
    expect(sent.config?.auth).toEqual({ enable: true })
    expect(sent.config?.power_metering).toEqual({ max_power: 1400 })
  })

  // A save answers after the dialog it came from was closed. The answer belongs to the closed
  // dialog, so it must not show an error in, or close, the next one. While a save runs no dialog
  // opens (Create and row Edit are off), so the next dialog opens once the save has settled:
  // Save, Cancel, answer, Create.
  const plainTemplate = (id: number, name: string) => ({
    id, name, description: '', scope: 'global', created_at: '', updated_at: '', config: {},
  })

  function deferred<T>() {
    let resolve!: (value: T) => void
    let reject!: (reason: unknown) => void
    const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
    return { promise, resolve, reject }
  }

  async function clickEdit(wrapper: ReturnType<typeof mountPage>, index: number) {
    await wrapper.findAll('.action-btn').filter(b => b.text() === 'Edit')[index].trigger('click')
    await flushPromises()
  }

  async function cancelDialog(wrapper: ReturnType<typeof mountPage>) {
    await wrapper.find('.modal-actions .btn:not(.primary)').trigger('click')
    await flushPromises()
  }

  const refusal = () => new TemplateSaveError('Validation failed',
    [{ path: 'relay.auto_of', message: 'Unknown key "auto_of"' }])

  it('an update error that arrives after the dialog closed does not show in the next dialog', async () => {
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    const pending = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await clickEdit(wrapper, 0)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await cancelDialog(wrapper)
    pending.reject(refusal())
    await flushPromises()
    await openCreate(wrapper)
    expect(wrapper.find('[data-testid="template-save-errors"]').exists()).toBe(false)
    expect(wrapper.find('.modal').exists()).toBe(true)
  })

  it('an update that finishes after the dialog closed does not close the next dialog', async () => {
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    const pending = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await clickEdit(wrapper, 0)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await cancelDialog(wrapper)
    pending.resolve({ template: plainTemplate(1, 'A') })
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('draft')
    await flushPromises()
    expect(wrapper.find('.modal').exists()).toBe(true)
    expect((wrapper.find('.modal .form-input[type="text"]').element as HTMLInputElement).value).toBe('draft')
  })

  it('a create error that arrives after the dialog closed does not show in the next dialog', async () => {
    const pending = deferred<any>()
    vi.mocked(createTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('first')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await cancelDialog(wrapper)
    pending.reject(refusal())
    await flushPromises()
    await openCreate(wrapper)
    expect(wrapper.find('[data-testid="template-save-errors"]').exists()).toBe(false)
    expect(wrapper.find('.modal').exists()).toBe(true)
  })

  // ginsys/shelly-manager#701: the store no longer shows a failed save, so a dialog closed while the save
  // runs must not lose its failure.
  it.each([
    ['an update', 'update'],
    ['a create', 'create'],
  ])('%s that fails after the dialog closed shows in the page panel', async (_name, kind) => {
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    const pending = deferred<any>()
    if (kind === 'update') vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    else vi.mocked(createTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    if (kind === 'update') await clickEdit(wrapper, 0)
    else {
      await openCreate(wrapper)
      await wrapper.find('.modal .form-input[type="text"]').setValue('first')
    }
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await cancelDialog(wrapper)
    pending.reject(new Error('server down'))
    await flushPromises()

    const panel = wrapper.find('[data-testid="template-action-error"]')
    expect(panel.exists()).toBe(true)
    expect(panel.text()).toContain('server down')
    expect(panel.text()).toContain('Save template')
  })

  it('a refresh that fails after a save was closed is shown once, as the list error', async () => {
    vi.mocked(listTemplates).mockResolvedValueOnce([plainTemplate(1, 'A')] as any)
      .mockRejectedValueOnce(new Error('list down'))
    const pending = deferred<any>()
    vi.mocked(updateTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await clickEdit(wrapper, 0)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await cancelDialog(wrapper)
    pending.resolve({ template: plainTemplate(1, 'A') })
    await flushPromises()

    expect(wrapper.text().split('list down').length - 1).toBe(1)
    expect(wrapper.find('[data-testid="template-action-error"]').exists()).toBe(false)
  })

  // A save that worked must never be reported as a failed save: only the refresh after it failed.
  it('a refresh that fails after a save, with the page left, says "Load templates" and not "Save template"', async () => {
    dismissNotice()
    vi.mocked(listTemplates).mockResolvedValueOnce([] as any).mockRejectedValueOnce(new Error('list down'))
    const pending = deferred<any>()
    vi.mocked(createTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('first')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    wrapper.unmount()
    pending.resolve(plainTemplate(2, 'first'))
    await flushPromises()
    expect(notice.value?.message).toContain('list down')
    expect(notice.value?.context?.action).toBe('Load templates')
  })

  it('a second Save click while a save is pending sends nothing', async () => {
    const pending = deferred<any>()
    vi.mocked(createTemplate).mockReturnValueOnce(pending.promise)
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('.modal .form-input[type="text"]').setValue('once')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    pending.reject(refusal())
    await flushPromises()
    expect(vi.mocked(createTemplate)).toHaveBeenCalledTimes(1)
    // The save has settled, so Save works again.
    expect(wrapper.find('[data-testid="save-template"]').attributes('disabled')).toBeUndefined()
  })

  it('an error shows in the dialog it came from while that dialog stays open', async () => {
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    vi.mocked(updateTemplate).mockRejectedValue(refusal())
    const wrapper = mountPage()
    await flushPromises()
    await clickEdit(wrapper, 0)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="template-save-errors"]').text()).toContain('Unknown key "auto_of"')
  })

  it('shows each field the server refused', async () => {
    vi.mocked(createTemplate).mockRejectedValue(
      new TemplateSaveError('Validation failed', [{ path: 'roller', message: 'SHPLG-S has no roller settings' }]),
    )
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="template-save-errors"]').text()).toContain('roller: SHPLG-S has no roller settings')
    expect(wrapper.find('.modal').exists()).toBe(true)
  })

  // ginsys/shelly-manager#614: a failure that is not a field list shows once, where the user acted, and
  // opens no alert().
  it('a save that fails for another reason shows its message in the open dialog and raises no alert', async () => {
    const alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    vi.mocked(createTemplate).mockRejectedValue(new Error('server down'))
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(alertSpy).not.toHaveBeenCalled()
    expect(wrapper.find('.modal').exists()).toBe(true)
    expect(wrapper.find('.modal [data-testid="template-dialog-error"]').text()).toBe('server down')
    alertSpy.mockRestore()
  })

  it('a delete that fails shows its message once and raises no alert', async () => {
    const alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    vi.mocked(deleteTemplate).mockReset()
    vi.mocked(deleteTemplate).mockRejectedValue(new Error('Template is assigned to devices'))
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.find('.action-btn.danger').trigger('click')
    await flushPromises()
    expect(alertSpy).not.toHaveBeenCalled()
    expect(wrapper.text().split('Template is assigned to devices').length - 1).toBe(1)
    expect(wrapper.find('[data-testid="template-action-error"]').exists()).toBe(true)
    // the list stays while the failure shows, and the list-load error stays empty (ginsys/shelly-manager#701)
    expect(wrapper.find('.action-btn.danger').exists()).toBe(true)
    alertSpy.mockRestore()
    confirmSpy.mockRestore()
  })

  // The page is gone when the answer arrives, so the notice shows what the dialog and the card cannot.
  it('a delete that fails after the page was left shows in the app notice', async () => {
    dismissNotice()
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(listTemplates).mockResolvedValue([plainTemplate(1, 'A')] as any)
    let fail: (e: Error) => void = () => {}
    vi.mocked(deleteTemplate).mockReset()
    vi.mocked(deleteTemplate).mockImplementation(() => new Promise((_r, reject) => { fail = reject }) as any)
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.find('.action-btn.danger').trigger('click')
    wrapper.unmount()
    fail(new Error('Template is assigned to devices'))
    await flushPromises()
    expect(notice.value?.message).toContain('Template is assigned to devices')
    confirmSpy.mockRestore()
  })

  it('a save that fails after the page was left shows in the app notice', async () => {
    dismissNotice()
    let fail: (e: Error) => void = () => {}
    vi.mocked(createTemplate).mockImplementation(() => new Promise((_r, reject) => { fail = reject }) as any)
    const wrapper = mountPage()
    await flushPromises()
    await openCreate(wrapper)
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    wrapper.unmount()
    fail(new Error('server down'))
    await flushPromises()
    expect(notice.value?.message).toContain('server down')
  })
})

// ginsys/shelly-manager#1203: the page says which devices can take a template, never the stored value.
describe('TemplatesPage words for which devices can take a template', () => {
  const template = (id: number, name: string, extra: Record<string, unknown>) => ({
    id, name, description: '', created_at: '', updated_at: '', config: {}, ...extra,
  })
  const listed = [
    template(1, 'everywhere', { scope: 'global' }),
    template(2, 'older', { scope: 'group' }),
    template(3, 'plugs', { scope: 'device_type', device_type: 'SHPLG-S', model_name: 'Shelly Plug S' }),
    template(4, 'relays', { scope: 'device_type', device_type: 'SHSW-1', model_name: 'Shelly 1', no_settings: true }),
  ]
  // No word boundaries: the text of neighbouring elements is joined without a space.
  const STORED_WORDS = /device_type|global|group|scope/i

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset().mockResolvedValue(schema)
    vi.mocked(listTemplates).mockReset().mockResolvedValue(listed as any)
    vi.mocked(listDeviceTypes).mockReset().mockResolvedValue([{ device_type: 'SHPLG-S', name: 'Shelly Plug S', generation: 1 }])
    vi.mocked(updateTemplate).mockReset()
  })

  // The global test setup replaces every <a> with a plain object, so the stub for the router link renders a span.
  const LinkStub = defineComponent({ setup: (_p, { slots }) => () => h('span', { class: 'name' }, slots.default?.()) })

  async function mounted() {
    const wrapper = mount(TemplatesPage, { global: { stubs: { RouterLink: LinkStub } } })
    await flushPromises()
    return wrapper
  }

  const names = (wrapper: Awaited<ReturnType<typeof mounted>>) =>
    wrapper.findAll('tbody tr td:first-child .name').map((a) => a.text()).sort()
  const filter = (wrapper: Awaited<ReturnType<typeof mounted>>) => wrapper.get('[data-testid="model-filter"]')
  const options = (wrapper: Awaited<ReturnType<typeof mounted>>) =>
    filter(wrapper).findAll('option').map((o) => o.text())

  it('lists a stored group template under For all models', async () => {
    const wrapper = await mounted()
    await filter(wrapper).setValue('*')
    expect(names(wrapper)).toEqual(['everywhere', 'older'])
    // The list is filtered in the page: the server is not asked again.
    expect(listTemplates).toHaveBeenCalledTimes(1)
  })

  it('offers one filter entry per listed model, by name', async () => {
    const second = template(5, 'spares', { scope: 'device_type', device_type: 'SHPLG-S', model_name: 'Shelly Plug S' })
    vi.mocked(listTemplates).mockResolvedValue([...listed, second] as any)
    const wrapper = await mounted()
    expect(options(wrapper)).toEqual(['All templates', 'For all models', 'For Shelly 1', 'For Shelly Plug S'])
    await filter(wrapper).setValue('SHPLG-S')
    expect(names(wrapper)).toEqual(['plugs', 'spares'])
  })

  it('offers only its two fixed entries where no template is for one model', async () => {
    vi.mocked(listTemplates).mockResolvedValue(listed.slice(0, 2) as any)
    expect(options(await mounted())).toEqual(['All templates', 'For all models'])
  })

  it('shows the code of a model that has no name', async () => {
    vi.mocked(listTemplates).mockResolvedValue([template(5, 'new', { scope: 'device_type', device_type: 'SHXX-9' })] as any)
    expect(options(await mounted())).toEqual(['All templates', 'For all models', 'For SHXX-9'])
  })

  it('reads a chosen model that no listed template has as All templates', async () => {
    const wrapper = await mounted()
    await filter(wrapper).setValue('SHPLG-S')
    vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    vi.mocked(deleteTemplate).mockReset().mockResolvedValue(undefined)
    await wrapper.find('.action-btn.danger').trigger('click')
    await flushPromises()
    const shownEntry = () => (filter(wrapper).element as HTMLSelectElement).selectedOptions[0]?.textContent?.trim()
    expect(shownEntry()).toBe('All templates')
    expect(names(wrapper)).toEqual(['everywhere', 'older', 'relays'])
    // The model comes back with a refresh: the filter does not switch itself on again.
    await useTemplatesStore().fetchTemplates()
    await flushPromises()
    expect(shownEntry()).toBe('All templates')
    expect(names(wrapper)).toEqual(['everywhere', 'older', 'plugs', 'relays'])
  })

  it('names the model beside the name only where Fits cannot', async () => {
    const wrapper = await mounted()
    const cell = (name: string) =>
      wrapper.findAll('tbody tr td:first-child').find((td) => td.find('.name').text() === name)!.text()
    expect(cell('relays')).toContain('Only Shelly 1')
    expect(cell('plugs')).toBe('plugs')
  })

  it('asks which devices can take it, and for the model only after One model', async () => {
    const wrapper = await mounted()
    await openCreate(wrapper)
    const question = wrapper.get('#template-scope')
    expect(wrapper.get('label[for="template-scope"]').text()).toBe('Which devices can take it?')
    expect(question.findAll('option').map((o) => o.text())).toEqual(['All models', 'One model'])
    expect(wrapper.get('[data-testid="scope-hint"]').text())
      .toBe('You choose the devices yourself after the save. This choice cannot be changed later.')
    expect(wrapper.find('#template-model').exists()).toBe(false)
    await question.setValue('device_type')
    expect(wrapper.get('label[for="template-model"]').text()).toBe('Model *')
    expect(wrapper.find('select#template-model').exists()).toBe(true)
  })

  it('shows a stored group template as All models and saves it without a scope', async () => {
    vi.mocked(updateTemplate).mockResolvedValue({ template: listed[1] } as any)
    const wrapper = await mounted()
    await wrapper.findAll('.action-btn').filter((b) => b.text() === 'Edit')[1].trigger('click')
    await flushPromises()
    const question = wrapper.get('#template-scope').element as HTMLSelectElement
    expect(question.selectedOptions[0].textContent?.trim()).toBe('All models')
    expect(question.disabled).toBe(true)
    expect(wrapper.find('[data-testid="scope-hint"]').exists()).toBe(false)
    await wrapper.find('.modal .form-input[type="text"]').setValue('renamed')
    await wrapper.find('[data-testid="save-template"]').trigger('click')
    await flushPromises()
    expect(updateTemplate).toHaveBeenCalledWith(2, { name: 'renamed', description: '' })
  })

  it('names the model of a saved one-model template in its form', async () => {
    const wrapper = await mounted()
    await wrapper.findAll('.action-btn').filter((b) => b.text() === 'Edit')[2].trigger('click')
    await flushPromises()
    expect((wrapper.get('#template-model').element as HTMLInputElement).value).toBe('Shelly Plug S')
  })

  it('shows no stored value or the word scope on the list or in the form', async () => {
    const wrapper = await mounted()
    expect(wrapper.text()).not.toMatch(STORED_WORDS)
    await openCreate(wrapper)
    await wrapper.get('#template-scope').setValue('device_type')
    expect(wrapper.text()).not.toMatch(STORED_WORDS)
    expect(wrapper.get('[data-testid="template-needs-type"]').text()).toBe('Pick the model to get its form.')
  })
})
