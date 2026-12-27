import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import ConfigEditor from '../ConfigEditor.vue'
import type { ConfigSchema } from '@/api/typedConfig'

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

import { getConfigSchema } from '@/api/typedConfig'

// A cut-down device-type schema in the shape GET /config/schema?device_id= returns.
const schema: ConfigSchema = {
  type: 'object',
  'x-device-type': 'SHPLG-S',
  'x-apply-supported': true,
  properties: {
    system: {
      type: 'object',
      title: 'System',
      properties: {
        device: {
          type: 'object',
          title: 'Device',
          properties: {
            name: { type: 'string', maxLength: 64, 'x-applicable': true },
            eco_mode: { type: 'boolean', default: false, 'x-applicable': true },
          },
        },
      },
    },
    power_metering: {
      type: 'object',
      title: 'Power Metering',
      properties: {
        max_power: { type: 'integer', minimum: 0, maximum: 3500, default: 2500, 'x-applicable': true },
      },
    },
    relay: {
      type: 'object',
      title: 'Relay',
      properties: {
        default_state: { type: 'string', enum: ['off', 'on', 'last'], default: 'off', 'x-applicable': false },
      },
    },
  },
}

function mountEditor(modelValue: Record<string, any>, extra: Record<string, any> = {}) {
  return mount(ConfigEditor, {
    props: { modelValue, deviceId: 7, ...extra },
  })
}

function lastModel(wrapper: ReturnType<typeof mountEditor>) {
  const events = wrapper.emitted('update:modelValue') || []
  return events[events.length - 1]?.[0]
}

function lastValid(wrapper: ReturnType<typeof mountEditor>) {
  const events = wrapper.emitted('update:valid') || []
  return events[events.length - 1]?.[0]
}

async function openSection(wrapper: ReturnType<typeof mountEditor>, section: string) {
  const header = wrapper.find(`[data-section="${section}"] .section-header`)
  if (!wrapper.find(`[data-section="${section}"] .section-content`).exists()) {
    await header.trigger('click')
  }
}

// The words a person reads in a closed select, and picking one of its choices by those words.
function shownChoice(wrapper: ReturnType<typeof mountEditor>, selector: string): string | undefined {
  const select = wrapper.find(selector).element as HTMLSelectElement
  return select.options[select.selectedIndex]?.text.trim()
}

async function choose(wrapper: ReturnType<typeof mountEditor>, selector: string, words: string) {
  const options = wrapper.find(selector).findAll('option')
  const option = options.find(o => o.text() === words)
  if (!option) throw new Error(`no choice ${words} in ${options.map(o => o.text()).join(', ')}`)
  await wrapper.find(selector).setValue((option.element as HTMLOptionElement).value)
}

describe('ConfigEditor', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
    vi.mocked(getConfigSchema).mockResolvedValue(schema)
  })

  it('asks for the schema of the device', async () => {
    mountEditor({})
    await flushPromises()
    expect(getConfigSchema).toHaveBeenCalledWith(undefined, 7, undefined)
  })

  it('gives the light section a lamp icon, not the fallback', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue({
      type: 'object',
      'x-device-type': 'SHDM-1',
      'x-apply-supported': true,
      properties: {
        light: {
          type: 'object',
          title: 'Light Settings',
          properties: { lights: { type: 'array', title: 'Lights', items: { type: 'object', properties: {} } } },
        },
      },
    } as ConfigSchema)
    const wrapper = mountEditor({})
    await flushPromises()
    const header = wrapper.find('[data-section="light"] .section-header')
    expect(header.find('.section-title').text()).toBe('Light Settings')
    expect(header.find('.section-icon').text()).toBe('💡')
  })

  it('says in plain text that a section apply never writes is not applied', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    await openSection(wrapper, 'relay')
    await openSection(wrapper, 'power_metering')
    expect(wrapper.find('[data-section="relay"] [data-testid="section-not-applied"]').text())
      .toContain('Not applied to the device')
    expect(wrapper.find('[data-section="power_metering"] [data-testid="section-not-applied"]').exists())
      .toBe(false)
  })

  it('reloads the schema when the template scope or model changes', async () => {
    const wrapper = mount(ConfigEditor, { props: { modelValue: {}, scope: 'global' } })
    await flushPromises()
    expect(getConfigSchema).toHaveBeenLastCalledWith(undefined, undefined, 'global')
    await wrapper.setProps({ scope: undefined, deviceType: 'SHPLG-S' })
    await flushPromises()
    expect(getConfigSchema).toHaveBeenLastCalledWith('SHPLG-S', undefined, undefined)
  })

  it('renders a nested object as fields, not a JSON box', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    await openSection(wrapper, 'system')
    expect(wrapper.find('fieldset[data-path="system.device"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="system.device.name"] input[type="text"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="system.device.eco_mode"] select').exists()).toBe(true)
    expect(wrapper.find('[data-section="system"] textarea').exists()).toBe(false)
  })

  it('shows the inherited value and its source', async () => {
    const wrapper = mountEditor({}, {
      inherited: { system: { device: { name: 'tv-office' } } },
      sources: { 'system.device.name': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'system')
    expect(wrapper.find('[data-path="system.device.name"] .field-inherited').text()).toBe('Inherited: tv-office from Global')
  })

  it('reset on a field that a template and a saved override both set shows the template value', async () => {
    // The page passes the template layers alone, so the override under the field hides nothing.
    const wrapper = mountEditor({ power_metering: { max_power: 2000 } }, {
      inherited: { power_metering: { max_power: 1800 } },
      sources: { 'power_metering.max_power': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    const field = '[data-path="power_metering.max_power"]'
    expect(wrapper.find(`${field} .field-inherited`).exists()).toBe(false)
    await wrapper.find(`${field} [data-action="reset"]`).trigger('click')
    expect(lastModel(wrapper)).toEqual({})
    await wrapper.setProps({ modelValue: lastModel(wrapper) })
    expect(wrapper.find(`${field} .field-inherited`).text()).toBe('Inherited: 1800 from Global')
  })

  it('setting the field to the template value, under a saved override, leaves no override', async () => {
    const wrapper = mountEditor({ power_metering: { max_power: 2000 } }, {
      inherited: { power_metering: { max_power: 1800 } },
      sources: { 'power_metering.max_power': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('1800')
    expect(lastModel(wrapper)).toEqual({})
  })

  // Kept, the last whole number typed would be saved. Only a line's box says the number is not finished.
  it('takes a number that is not finished as none, as before lines had boxes', async () => {
    const wrapper = mountEditor({ power_metering: { max_power: 2000 } })
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    const input = wrapper.find('[data-path="power_metering.max_power"] input')
    Object.defineProperty(input.element, 'validity', { value: { badInput: true }, configurable: true })
    await input.setValue('')
    expect(lastModel(wrapper)).toEqual({})
  })

  it('reset on the last saved override keeps checking the section against what it inherits', async () => {
    // A template turns authentication on and gives no password; the saved override holds one, as the
    // mask. Reset leaves {}, and saving {} would delete the password with authentication still on.
    const authSchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        auth: {
          type: 'object',
          title: 'Auth',
          properties: {
            enable: { type: 'boolean', 'x-applicable': true },
            user: { type: 'string', 'x-applicable': true },
            pass: { type: 'string', 'x-applicable': true },
          },
          if: { properties: { enable: { const: true } } },
          then: { required: ['user', 'pass'] },
        },
      },
    }
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    const wrapper = mountEditor({ auth: { pass: '********' } }, {
      held: { auth: { pass: '********' } },
      inherited: { auth: { enable: true, user: 'admin' } },
      sources: { 'auth.enable': 'Global', 'auth.user': 'Global' },
    })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(true)
    await openSection(wrapper, 'auth')
    await wrapper.find('[data-path="auth.pass"] [data-action="reset"]').trigger('click')
    expect(lastModel(wrapper)).toEqual({})
    await wrapper.setProps({ modelValue: lastModel(wrapper) })
    expect(lastValid(wrapper)).toBe(false)
    expect(wrapper.find('[data-path="auth.pass"]').text()).toContain('Required')

    // A new password makes it valid again.
    await wrapper.find('[data-path="auth.pass"] input').setValue('new-secret')
    expect(lastModel(wrapper)).toEqual({ auth: { pass: 'new-secret' } })
    await wrapper.setProps({ modelValue: lastModel(wrapper) })
    expect(lastValid(wrapper)).toBe(true)
  })

  it('a section nobody touched is not checked when the template leaves it incomplete', async () => {
    const authSchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        auth: {
          type: 'object',
          title: 'Auth',
          properties: {
            enable: { type: 'boolean', 'x-applicable': true },
            pass: { type: 'string', 'x-applicable': true },
          },
          if: { properties: { enable: { const: true } } },
          then: { required: ['pass'] },
        },
      },
    }
    vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
    const wrapper = mountEditor({}, { inherited: { auth: { enable: true } } })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(true)
  })

  it('a network switch the server omits shows as not set, and an override of false is kept', async () => {
    // The server no longer sends `enable: false` for a Network field nobody set. The form must show
    // the missing key as not set, and an explicit false must stay in the override body.
    const networkSchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        network: {
          type: 'object',
          title: 'Network',
          properties: {
            wifi: {
              type: 'object',
              title: 'Wifi',
              properties: {
                sta: {
                  type: 'object',
                  title: 'Sta',
                  properties: {
                    enable: { type: 'boolean', 'x-applicable': true },
                    ssid: { type: 'string', 'x-applicable': true },
                  },
                },
              },
            },
          },
        },
      },
    }
    vi.mocked(getConfigSchema).mockResolvedValue(networkSchema)
    const path = '[data-path="network.wifi.sta.enable"] select'

    const wrapper = mountEditor({}, { inherited: { network: { wifi: { sta: { ssid: 'home' } } } } })
    await flushPromises()
    await openSection(wrapper, 'network')
    expect(shownChoice(wrapper, path)).toBe('Not set')

    // An inherited true is shown as such, and choosing No is an override of false.
    const inheritedOn = mountEditor({}, { inherited: { network: { wifi: { sta: { enable: true } } } } })
    await flushPromises()
    await openSection(inheritedOn, 'network')
    expect(shownChoice(inheritedOn, path)).toBe('Inherited (Yes)')
    await choose(inheritedOn, path, 'No')
    expect(lastModel(inheritedOn)).toEqual({ network: { wifi: { sta: { enable: false } } } })
  })

  describe('a yes/no field', () => {
    const field = '[data-path="system.device.eco_mode"]'
    const box = `${field} select`

    async function mountEco(modelValue: Record<string, any> = {}, extra: Record<string, any> = {}) {
      const wrapper = mountEditor(modelValue, extra)
      await flushPromises()
      await openSection(wrapper, 'system')
      return wrapper
    }
    const inheritedYes = { inherited: { system: { device: { eco_mode: true } } } }

    it('shows an unset value as not set, which is not No', async () => {
      const wrapper = await mountEco()
      expect(shownChoice(wrapper, box)).toBe('Not set')
      expect(wrapper.find(box).findAll('option').map(o => o.text())).toEqual(['Not set', 'Yes', 'No'])
    })

    it('saves false with one choice of No on an unset value', async () => {
      const wrapper = await mountEco()
      await choose(wrapper, box, 'No')
      expect(lastModel(wrapper)).toEqual({ system: { device: { eco_mode: false } } })
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
      expect(shownChoice(wrapper, box)).toBe('No')
    })

    it('saves true with one choice of Yes on an unset value', async () => {
      const wrapper = await mountEco()
      await choose(wrapper, box, 'Yes')
      expect(lastModel(wrapper)).toEqual({ system: { device: { eco_mode: true } } })
    })

    it('says Yes for an inherited true', async () => {
      const wrapper = await mountEco({}, inheritedYes)
      expect(shownChoice(wrapper, box)).toBe('Inherited (Yes)')
      expect(wrapper.find(`${field} .field-inherited`).text()).toBe('Inherited: Yes')
    })

    it('removes the override when the first choice is picked', async () => {
      const wrapper = await mountEco({ system: { device: { eco_mode: false } } }, inheritedYes)
      expect(shownChoice(wrapper, box)).toBe('No')
      await choose(wrapper, box, 'Inherited (Yes)')
      expect(lastModel(wrapper)).toEqual({})
    })

    it('leaves no override when the inherited value is picked, and shows it as inherited', async () => {
      const wrapper = await mountEco({}, inheritedYes)
      await choose(wrapper, box, 'Yes')
      expect(lastModel(wrapper)).toEqual({})
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
      expect(shownChoice(wrapper, box)).toBe('Inherited (Yes)')
    })

    it('goes back to not set on Reset', async () => {
      const wrapper = await mountEco({ system: { device: { eco_mode: true } } })
      await wrapper.find(`${field} [data-action="reset"]`).trigger('click')
      expect(lastModel(wrapper)).toEqual({})
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
      expect(shownChoice(wrapper, box)).toBe('Not set')
    })

    it('words the default as No and sets it', async () => {
      const wrapper = await mountEco()
      const useDefault = wrapper.find(`${field} [data-action="use-default"]`)
      expect(useDefault.text()).toBe('Use default (No)')
      await useDefault.trigger('click')
      expect(lastModel(wrapper)).toEqual({ system: { device: { eco_mode: false } } })
    })

    it('keeps showing the value of a field apply cannot write, disabled', async () => {
      vi.mocked(getConfigSchema).mockResolvedValue({
        type: 'object',
        'x-device-type': 'SHPLG-S',
        'x-apply-supported': true,
        properties: {
          led: {
            type: 'object',
            title: 'LED',
            properties: { night_mode: { type: 'boolean', 'x-applicable': false } },
          },
        },
      } as ConfigSchema)
      const wrapper = mountEditor({ led: { night_mode: true } })
      await flushPromises()
      const night = '[data-path="led.night_mode"] select'
      expect(wrapper.find(night).attributes('disabled')).toBeDefined()
      expect(shownChoice(wrapper, night)).toBe('Yes')
    })
  })

  it('puts only the changed field into the override body', async () => {
    const wrapper = mountEditor({}, { inherited: { system: { device: { name: 'tv-office' } } } })
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('2000')
    expect(lastModel(wrapper)).toEqual({ power_metering: { max_power: 2000 } })
  })

  it('reset removes the key and its empty section from the override body', async () => {
    const wrapper = mountEditor({ power_metering: { max_power: 2000 }, system: { device: { name: 'x' } } })
    await flushPromises()
    await wrapper.find('[data-path="power_metering.max_power"] [data-action="reset"]').trigger('click')
    expect(lastModel(wrapper)).toEqual({ system: { device: { name: 'x' } } })
  })

  it('use default sets the schema default', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] [data-action="use-default"]').trigger('click')
    expect(lastModel(wrapper)).toEqual({ power_metering: { max_power: 2500 } })
  })

  it('an out-of-range number is an error and makes the editor invalid', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    expect(lastValid(wrapper)).toBe(true)
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('9000')
    expect(wrapper.find('[data-path="power_metering.max_power"] .field-error').text()).toBe('Must be at most 3500')
    expect(lastValid(wrapper)).toBe(false)
  })

  it('a bad time server, MQTT server or CoIoT peer is an error under the field before Save', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue({
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        system: {
          type: 'object',
          title: 'System',
          properties: {
            sntp: {
              type: 'object',
              title: 'Time Server',
              properties: { server: { type: 'string', format: 'hostname', 'x-applicable': true } },
            },
          },
        },
        mqtt: {
          type: 'object',
          title: 'MQTT',
          properties: { server: { type: 'string', format: 'endpoint', 'x-applicable': true } },
        },
        coiot: {
          type: 'object',
          title: 'CoIoT',
          properties: { peer: { type: 'string', format: 'hostport', 'x-applicable': true } },
        },
      },
    } as ConfigSchema)
    const wrapper = mountEditor({})
    await flushPromises()
    const cases = [
      { section: 'system', path: 'system.sntp.server', bad: 'not a host!', message: 'Must be a host name or an IPv4 address', good: 'time.google.com' },
      {
        section: 'mqtt',
        path: 'mqtt.server',
        bad: '192.168.1.300',
        message: 'Must be a host name or an IP address, optionally followed by :port (an IPv6 address takes its port in the Port field)',
        good: 'broker.local:1883',
      },
      {
        section: 'coiot',
        path: 'coiot.peer',
        bad: '192.168.1.5:99999',
        message: 'Must be host:port, with a host name or IPv4 address and a port from 1 to 65535',
        good: '192.168.1.5:5683',
      },
    ]
    for (const c of cases) {
      await openSection(wrapper, c.section)
      const input = wrapper.find(`[data-path="${c.path}"] input`)
      await input.setValue(c.bad)
      expect(wrapper.find(`[data-path="${c.path}"] .field-error`).text(), c.path).toBe(c.message)
      expect(lastValid(wrapper), c.path).toBe(false)
      await input.setValue(c.good)
      expect(wrapper.find(`[data-path="${c.path}"] .field-error`).exists(), c.path).toBe(false)
      expect(lastValid(wrapper), c.path).toBe(true)
    }
  })

  it('setting a field back to its inherited value leaves no override', async () => {
    const wrapper = mountEditor({}, {
      inherited: { power_metering: { max_power: 1800 } },
      sources: { 'power_metering.max_power': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'power_metering')
    const input = wrapper.find('[data-path="power_metering.max_power"] input')
    await input.setValue('2000')
    expect(lastModel(wrapper)).toEqual({ power_metering: { max_power: 2000 } })
    await input.setValue('1800')
    expect(lastModel(wrapper)).toEqual({})
  })

  it('typing through the inherited value keeps the typed text in the box', async () => {
    const wrapper = mountEditor({}, {
      inherited: { system: { device: { name: 'plug' } }, power_metering: { max_power: 18 } },
      sources: { 'system.device.name': 'Global', 'power_metering.max_power': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'system')
    await openSection(wrapper, 'power_metering')
    const name = wrapper.find('[data-path="system.device.name"] input')
    // A keystroke fires input only; setValue would also fire change, which ends the draft.
    const typeInto = async (input: typeof name, text: string) => {
      ;(input.element as HTMLInputElement).value = text
      await input.trigger('input')
    }
    await typeInto(name, 'plug')
    expect(lastModel(wrapper)).toEqual({})
    expect((name.element as HTMLInputElement).value).toBe('plug')
    await typeInto(name, 'plug2')
    expect(lastModel(wrapper)).toEqual({ system: { device: { name: 'plug2' } } })
    const power = wrapper.find('[data-path="power_metering.max_power"] input')
    await typeInto(power, '18')
    expect(lastModel(wrapper)).toEqual({ system: { device: { name: 'plug2' } } })
    expect((power.element as HTMLInputElement).value).toBe('18')
    await typeInto(power, '180')
    expect(lastModel(wrapper)).toEqual({ system: { device: { name: 'plug2' } }, power_metering: { max_power: 180 } })
  })

  it('a model changed from outside replaces the typed text in the box', async () => {
    const wrapper = mountEditor({}, {
      inherited: { system: { device: { name: 'plug' } }, power_metering: { max_power: 18 } },
      sources: { 'system.device.name': 'Global', 'power_metering.max_power': 'Global' },
    })
    await flushPromises()
    await openSection(wrapper, 'system')
    await openSection(wrapper, 'power_metering')
    const name = wrapper.find('[data-path="system.device.name"] input')
    const power = wrapper.find('[data-path="power_metering.max_power"] input')
    ;(name.element as HTMLInputElement).value = 'plug2'
    await name.trigger('input')
    ;(power.element as HTMLInputElement).value = '180'
    await power.trigger('input')
    await wrapper.setProps({ modelValue: { system: { device: { name: 'server' } }, power_metering: { max_power: 2500 } } })
    expect((name.element as HTMLInputElement).value).toBe('server')
    expect((power.element as HTMLInputElement).value).toBe('2500')
  })

  it('is not valid while the schema request is pending', async () => {
    vi.mocked(getConfigSchema).mockReturnValue(new Promise(() => {}))
    const wrapper = mountEditor({ power_metering: { max_power: 70000 } })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)
  })

  it('a late schema response does not replace the schema of the current selection', async () => {
    const globalSchema: ConfigSchema = {
      type: 'object',
      'x-apply-supported': true,
      properties: { mqtt: { type: 'object', title: 'MQTT', properties: { server: { type: 'string', 'x-applicable': true } } } },
    }
    let resolvePlug!: (value: ConfigSchema) => void
    let resolveGlobal!: (value: ConfigSchema) => void
    vi.mocked(getConfigSchema)
      .mockReturnValueOnce(new Promise<ConfigSchema>((resolve) => { resolvePlug = resolve }))
      .mockReturnValueOnce(new Promise<ConfigSchema>((resolve) => { resolveGlobal = resolve }))
    const wrapper = mountEditor({}, { deviceId: undefined, deviceType: 'SHPLG-S' })
    await wrapper.setProps({ deviceType: undefined, scope: 'global' })
    // The global answer arrives first, the plug answer last.
    resolveGlobal(globalSchema)
    await flushPromises()
    resolvePlug(schema)
    await flushPromises()
    expect(wrapper.find('[data-section="mqtt"]').exists()).toBe(true)
    expect(wrapper.find('[data-section="relay"]').exists()).toBe(false)
  })

  it('a late failed schema response does not end the loading state of the current selection', async () => {
    let rejectPlug!: (reason: Error) => void
    vi.mocked(getConfigSchema)
      .mockReturnValueOnce(new Promise<ConfigSchema>((_, reject) => { rejectPlug = reject }))
      .mockReturnValueOnce(new Promise<ConfigSchema>(() => {}))
    const wrapper = mountEditor({}, { deviceId: undefined, deviceType: 'SHPLG-S' })
    await wrapper.setProps({ deviceType: undefined, scope: 'global' })
    rejectPlug(new Error('plug gone'))
    await flushPromises()
    // The current request is still pending: nothing is checked yet, and no error shows.
    expect(lastValid(wrapper)).toBe(false)
    expect(wrapper.find('.no-schema').exists()).toBe(false)
  })

  it('is valid again, and says so, when the schema request fails', async () => {
    vi.mocked(getConfigSchema).mockRejectedValue(new Error('boom'))
    const wrapper = mountEditor({})
    await flushPromises()
    expect(lastValid(wrapper)).toBe(true)
    expect(wrapper.find('.no-schema').text()).toContain('Changes are not validated here')
  })

  it('a corrected JSON error no longer blocks save', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    await wrapper.findAll('.mode-btn')[1].trigger('click')
    const box = wrapper.find('textarea')
    await box.setValue('{')
    expect(lastValid(wrapper)).toBe(false)
    await wrapper.findAll('.mode-btn')[0].trigger('click')
    await openSection(wrapper, 'power_metering')
    await wrapper.find('[data-path="power_metering.max_power"] input').setValue('2000')
    expect(lastModel(wrapper)).toEqual({ power_metering: { max_power: 2000 } })
    expect(lastValid(wrapper)).toBe(true)
  })

  it('a section that is not an object makes the editor invalid', async () => {
    const wrapper = mountEditor({})
    await flushPromises()
    await wrapper.findAll('.mode-btn')[1].trigger('click')
    await wrapper.find('textarea').setValue('{"power_metering":"invalid"}')
    expect(lastValid(wrapper)).toBe(false)
  })

  // The required-field guard reads what the page loaded, never what the editor saw. A template
  // turns authentication on and gives no password; the saved override holds one as the mask, so
  // saving {} would delete it. No edit in the JSON view may make {} valid.
  describe('the required-field guard does not depend on editor memory', () => {
    const authSchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        auth: {
          type: 'object',
          title: 'Auth',
          properties: {
            enable: { type: 'boolean', 'x-applicable': true },
            user: { type: 'string', 'x-applicable': true },
            pass: { type: 'string', 'x-applicable': true },
          },
          if: { properties: { enable: { const: true } } },
          then: { required: ['user', 'pass'] },
        },
      },
    }
    const saved = { auth: { pass: '********' } }
    const inherited = { auth: { enable: true, user: 'admin' } }

    // The editor as the page uses it: the page owns the saved body (`held`) and echoes every
    // update back as the model, the way v-model does.
    async function mountSaved() {
      vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
      const wrapper = mountEditor(saved, { inherited, held: saved })
      await flushPromises()
      expect(lastValid(wrapper)).toBe(true)
      return wrapper
    }
    async function echo(wrapper: ReturnType<typeof mountEditor>) {
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
    }
    async function typeJson(wrapper: ReturnType<typeof mountEditor>, text: string) {
      await wrapper.find('textarea').setValue(text)
      await echo(wrapper)
    }
    async function openJson(wrapper: ReturnType<typeof mountEditor>) {
      await wrapper.findAll('.mode-btn')[1].trigger('click')
    }

    it.each(['null', '0', 'false', '""'])('a whole body of %s, then {}, keeps Save off', async (text) => {
      const wrapper = await mountSaved()
      await openJson(wrapper)
      await typeJson(wrapper, text)
      await typeJson(wrapper, '{}')
      expect(lastValid(wrapper)).toBe(false)
    })

    it.each(['null', '5', '[]', '"x"'])('the auth section set to %s, then {}, keeps Save off', async (value) => {
      const wrapper = await mountSaved()
      await openJson(wrapper)
      await typeJson(wrapper, `{"auth":${value}}`)
      await typeJson(wrapper, '{}')
      expect(lastValid(wrapper)).toBe(false)
    })

    it('Reset of the saved password keeps Save off', async () => {
      const wrapper = await mountSaved()
      await openSection(wrapper, 'auth')
      await wrapper.find('[data-path="auth.pass"] [data-action="reset"]').trigger('click')
      await echo(wrapper)
      expect(lastModel(wrapper)).toEqual({})
      expect(lastValid(wrapper)).toBe(false)
    })

    it('a new password after the whole body was cleared makes Save valid again', async () => {
      const wrapper = await mountSaved()
      await openJson(wrapper)
      await typeJson(wrapper, 'null')
      await typeJson(wrapper, '{"auth":{"pass":"new-secret"}}')
      expect(lastValid(wrapper)).toBe(true)
    })

    it('a new saved body from the page starts the guard again', async () => {
      const wrapper = await mountSaved()
      await openJson(wrapper)
      await typeJson(wrapper, '{}')
      expect(lastValid(wrapper)).toBe(false)
      // The page saved and reloaded: the stored override no longer holds a password.
      await wrapper.setProps({ held: {}, modelValue: {} })
      expect(lastValid(wrapper)).toBe(true)
    })

    // A reload that brings a password the editor had not seen: the page gives the new saved body, so
    // Reset of that password is guarded, with no earlier mount snapshot to go stale.
    it('a reload that brings a saved password guards its Reset', async () => {
      vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
      const wrapper = mountEditor({}, { inherited, held: {} })
      await flushPromises()
      expect(lastValid(wrapper)).toBe(true)
      await wrapper.setProps({ held: saved, modelValue: saved })
      await openSection(wrapper, 'auth')
      await wrapper.find('[data-path="auth.pass"] [data-action="reset"]').trigger('click')
      await echo(wrapper)
      expect(lastModel(wrapper)).toEqual({})
      expect(lastValid(wrapper)).toBe(false)
    })

    it('without held nothing is remembered, so no reload can leave a stale memory', async () => {
      vi.mocked(getConfigSchema).mockResolvedValue(authSchema)
      const wrapper = mountEditor(saved, { inherited })
      await flushPromises()
      await openSection(wrapper, 'auth')
      await wrapper.find('[data-path="auth.pass"] [data-action="reset"]').trigger('click')
      await echo(wrapper)
      expect(lastValid(wrapper)).toBe(true)
    })
  })

  // A list of relays is one fieldset per relay, each addressed by its id, so an override carries only
  // the relays and fields the user changed.
  describe('a list of relays', () => {
    const relaySchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHSW-25',
      'x-apply-supported': true,
      properties: {
        relay: {
          type: 'object',
          title: 'Relay',
          properties: {
            relays: {
              type: 'array',
              title: 'Relays',
              items: {
                type: 'object',
                properties: {
                  id: { type: 'integer', 'x-applicable': true },
                  name: { type: 'string', maxLength: 64, 'x-applicable': true },
                  auto_on: { type: 'integer', minimum: 0, maximum: 100, 'x-applicable': true },
                  schedule_rules: { type: 'array', items: { type: 'string' }, 'x-applicable': true },
                  schedule: { type: 'boolean', 'x-applicable': true },
                },
              },
            },
          },
        },
      },
    }
    const inherited = { relay: { relays: [{ id: 0, name: 'Lamp', schedule_rules: ['0800-0123456-on'] }, { id: 1 }] } }

    async function mountRelays(modelValue: Record<string, any> = {}, extra: Record<string, any> = {}) {
      vi.mocked(getConfigSchema).mockResolvedValue(relaySchema)
      const wrapper = mountEditor(modelValue, { inherited, ...extra })
      await flushPromises()
      await openSection(wrapper, 'relay')
      return wrapper
    }
    const relay = (id: number, field: string) => `[data-path="relay.relays.${id}.${field}"]`

    it('shows one fieldset per relay, never a JSON box', async () => {
      const wrapper = await mountRelays()
      expect(wrapper.findAll('fieldset.item-list > fieldset legend').map(l => l.text())).toEqual(['Item 0: Lamp', 'Item 1'])
      expect(wrapper.find(relay(0, 'name')).exists()).toBe(true)
      expect(wrapper.find(relay(1, 'name')).exists()).toBe(true)
      expect(wrapper.find('[data-path="relay.relays"] > textarea').exists()).toBe(false)
    })

    it('editing one relay field puts that relay alone, by id, into the override body', async () => {
      const wrapper = await mountRelays()
      await wrapper.find(`${relay(1, 'name')} input`).setValue('Fan')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 1, name: 'Fan' }] } })
    })

    it('reset removes that field and the relay and list it leaves empty', async () => {
      const wrapper = await mountRelays({ relay: { relays: [{ id: 0, name: 'Lamp 2' }, { id: 1, name: 'Fan' }] } })
      await wrapper.find(`${relay(1, 'name')} [data-action="reset"]`).trigger('click')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 0, name: 'Lamp 2' }] } })
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
      await wrapper.find(`${relay(0, 'name')} [data-action="reset"]`).trigger('click')
      expect(lastModel(wrapper)).toEqual({})
    })

    it('setting a relay field back to its inherited value leaves no override', async () => {
      const wrapper = await mountRelays()
      const input = wrapper.find(`${relay(0, 'name')} input`)
      await input.setValue('Lamp 2')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 0, name: 'Lamp 2' }] } })
      await input.setValue('Lamp')
      expect(lastModel(wrapper)).toEqual({})
    })

    it('a yes/no field of one relay saves No for that relay alone', async () => {
      const wrapper = await mountRelays()
      const box = `${relay(1, 'schedule')} select`
      expect(shownChoice(wrapper, box)).toBe('Not set')
      await choose(wrapper, box, 'No')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 1, schedule: false }] } })
    })

    it('an out-of-range value is an error under that relay and blocks save', async () => {
      const wrapper = await mountRelays()
      await wrapper.find(`${relay(1, 'auto_on')} input`).setValue('500')
      expect(wrapper.find(`${relay(1, 'auto_on')} .field-error`).text()).toBe('Must be at most 100')
      expect(wrapper.find(`${relay(0, 'auto_on')} .field-error`).exists()).toBe(false)
      expect(lastValid(wrapper)).toBe(false)
    })

    it('a list of text values is one entry per line, and an override is a list', async () => {
      const wrapper = await mountRelays()
      const box = wrapper.find(`${relay(1, 'schedule_rules')} textarea`)
      await box.setValue('0800-0123456-on\n2200-0123456-off\n')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 1, schedule_rules: ['0800-0123456-on', '2200-0123456-off'] }] } })
      // The inherited list reads as its entries, not as JSON.
      expect(wrapper.find(`${relay(0, 'schedule_rules')} .field-inherited`).text()).toBe('Inherited: 0800-0123456-on')
    })

    it('offers no field for the id of a relay, so Reset cannot take it away', async () => {
      const wrapper = await mountRelays({ relay: { relays: [{ id: 1, name: 'Fan' }] } })
      expect(wrapper.find(relay(1, 'name')).exists()).toBe(true)
      expect(wrapper.find(relay(1, 'id')).exists()).toBe(false)
    })

    it('typing the inherited entry keeps the text, so the next entry can follow', async () => {
      const wrapper = await mountRelays()
      const box = wrapper.find(`${relay(0, 'schedule_rules')} textarea`)
      // A keystroke fires input only; setValue would also fire change, which ends the draft.
      const typeInto = async (text: string) => {
        ;(box.element as HTMLTextAreaElement).value = text
        await box.trigger('input')
      }
      await typeInto('0800-0123456-on\n')
      expect(lastModel(wrapper)).toEqual({})
      expect((box.element as HTMLTextAreaElement).value).toBe('0800-0123456-on\n')
      await typeInto('0800-0123456-on\n2200-0123456-off')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 0, schedule_rules: ['0800-0123456-on', '2200-0123456-off'] }] } })
    })

    it('an empty list can be saved over an inherited list, apart from Reset', async () => {
      const wrapper = await mountRelays()
      await wrapper.find(`${relay(0, 'schedule_rules')} [data-action="empty-list"]`).trigger('click')
      expect(lastModel(wrapper)).toEqual({ relay: { relays: [{ id: 0, schedule_rules: [] }] } })
      await wrapper.setProps({ modelValue: lastModel(wrapper) })
      expect(wrapper.find(`${relay(0, 'schedule_rules')} [data-action="empty-list"]`).exists()).toBe(false)
      expect(wrapper.find(`${relay(1, 'schedule_rules')} [data-action="empty-list"]`).exists()).toBe(false)
    })

    it('names an error inside a list the form cannot split on the box that holds it', async () => {
      const wrapper = await mountRelays({ relay: { relays: [{ id: 1, auto_on: -1 }] } }, {
        inherited: { relay: { relays: [{ id: 1 }, { id: 1 }] } },
      })
      expect(wrapper.find('[data-path="relay.relays"] .field-error').text()).toBe('Must be at least 0')
      expect(lastValid(wrapper)).toBe(false)
    })

    it('reads the source of an item by its position in the inherited list, not by its id', async () => {
      const wrapper = await mountRelays({}, {
        inherited: { relay: { relays: [{ id: 1, name: 'Fan' }, { id: 3, name: 'Lamp' }] } },
        sources: { 'relay.relays.0.name': 'Global', 'relay.relays.1.name': 'Group' },
      })
      expect(wrapper.find(relay(1, 'name')).text()).toContain('Inherited: Fan from Global')
      expect(wrapper.find(relay(3, 'name')).text()).toContain('Inherited: Lamp from Group')
    })

    it('a list whose items share an id stays one JSON box', async () => {
      const wrapper = await mountRelays({}, { inherited: { relay: { relays: [{ id: 1 }, { id: 1 }] } } })
      expect(wrapper.find('[data-path="relay.relays"] textarea').exists()).toBe(true)
      expect(wrapper.find('fieldset.item-list').exists()).toBe(false)
    })

    it('says the count is not editable when no relay is known', async () => {
      const wrapper = await mountRelays({}, { inherited: {} })
      expect(wrapper.find('[data-note="no-items"]').exists()).toBe(true)
    })

    it('shows a server refusal, keyed by relay id, under that relay and never changes valid', async () => {
      const wrapper = await mountRelays({ relay: { relays: [{ id: 1, name: 'x'.repeat(10) }] } }, {
        serverErrors: { 'relay.relays.1.name': 'name is refused' },
      })
      expect(wrapper.find(`${relay(1, 'name')} .field-error`).text()).toBe('name is refused')
      expect(wrapper.find(`${relay(0, 'name')} .field-error`).exists()).toBe(false)
      expect(lastValid(wrapper)).toBe(true)
    })
  })

  // A list whose items have no id (actions, tariffs) is one JSON box: the server merges a list by id only for
  // items that carry one, and a first item cannot be added to a fieldset list.
  describe('a list whose items have no id', () => {
    const noIdSchema: ConfigSchema = {
      type: 'object',
      'x-device-type': 'SHPLG-S',
      'x-apply-supported': true,
      properties: {
        actions: {
          type: 'array',
          title: 'Actions',
          items: {
            type: 'object',
            properties: {
              name: { type: 'string', enum: ['btn_on_url', 'out_on_url'], 'x-applicable': true },
              index: { type: 'integer', minimum: 0, 'x-applicable': true },
              secret_urls: { type: 'array', items: { type: 'string' }, 'x-applicable': true },
            },
          },
        },
        power_metering: {
          type: 'object',
          title: 'Power Metering',
          properties: {
            tariffs: {
              type: 'array',
              title: 'Tariffs',
              items: {
                type: 'object',
                properties: { name: { type: 'string', 'x-applicable': false }, rate: { type: 'number', 'x-applicable': false } },
              },
            },
          },
        },
      },
    }

    async function mountNoId(inherited: Record<string, any>) {
      vi.mocked(getConfigSchema).mockResolvedValue(noIdSchema)
      const wrapper = mountEditor({}, { inherited })
      await flushPromises()
      await openSection(wrapper, 'actions')
      await openSection(wrapper, 'power_metering')
      return wrapper
    }

    it('shows actions with nothing stored as a JSON box a first action can be written in', async () => {
      const wrapper = await mountNoId({})
      expect(wrapper.find('[data-path="actions"] textarea').exists()).toBe(true)
      expect(wrapper.find('[data-note="no-items"]').exists()).toBe(false)
    })

    it('shows two inherited actions as a JSON box, and no edit puts an id in', async () => {
      const wrapper = await mountNoId({ actions: [
        { name: 'btn_on_url', index: 0, secret_urls: ['[REDACTED]'] },
        { name: 'out_on_url', index: 0, secret_urls: ['[REDACTED]'] },
      ] })
      expect(wrapper.find('[data-path="actions"] textarea').exists()).toBe(true)
      expect(wrapper.find('fieldset.item-list').exists()).toBe(false)
      await wrapper.find('[data-path="actions"] textarea').setValue('[{"name":"btn_on_url","index":0,"secret_urls":[]}]')
      expect(JSON.stringify(lastModel(wrapper) ?? {})).not.toContain('"id"')
    })

    it('shows tariffs without an id as a JSON box', async () => {
      const wrapper = await mountNoId({ power_metering: { tariffs: [{ name: 'day', rate: 0.3 }, { name: 'night', rate: 0.2 }] } })
      expect(wrapper.find('[data-path="power_metering.tariffs"] textarea').exists()).toBe(true)
      expect(wrapper.find('fieldset.item-list').exists()).toBe(false)
    })
  })

  // ginsys/shelly-manager#1067: the JSON view shows a password in the clear.
  it('keeps the JSON view off while the page asks for the form only', async () => {
    const wrapper = mountEditor({ wifi: { password: 'typed-elsewhere' } })
    await flushPromises()
    const json = () => wrapper.findAll('button').find((b) => b.text() === 'JSON View')!
    await json().trigger('click')

    await wrapper.setProps({ formOnly: true })

    expect(wrapper.find('textarea.code-textarea').exists()).toBe(false)
    expect(json().attributes('disabled')).toBeDefined()
  })

  it('a field apply cannot write is read-only but its override can be reset', async () => {
    const wrapper = mountEditor({ relay: { default_state: 'on' } })
    await flushPromises()
    const field = wrapper.find('[data-path="relay.default_state"]')
    expect(field.find('select').attributes('disabled')).toBeDefined()
    expect(field.find('.field-note').text()).toContain('Apply cannot write this field')
    expect(field.find('[data-action="use-default"]').exists()).toBe(false)
    await field.find('[data-action="reset"]').trigger('click')
    expect(lastModel(wrapper)).toEqual({})
  })

  // ginsys/shelly-manager#858: text in the JSON view that does not parse yet is the page's to keep, because the
  // page removes and re-creates the editor while it loads. The editor hands the text up and takes it back.
  describe('an unparsed JSON draft', () => {
    const lastDraft = (wrapper: ReturnType<typeof mountEditor>) => {
      const events = wrapper.emitted('update:draft') || []
      return events[events.length - 1]?.[0]
    }

    it('opens the JSON view with the draft, shows why it does not parse, and keeps the editor invalid', async () => {
      const wrapper = mountEditor({ power_metering: { max_power: 2000 } }, { draft: '{"mqtt": {' })
      await flushPromises()
      expect(wrapper.find('textarea').exists()).toBe(true)
      expect((wrapper.find('textarea').element as HTMLTextAreaElement).value).toBe('{"mqtt": {')
      expect(wrapper.find('.json-error').exists()).toBe(true)
      expect(lastValid(wrapper)).toBe(false)
    })

    // ginsys/shelly-manager#1067: the parser's own message quotes the text, which can hold a password.
    it('says where the text does not parse without quoting it', async () => {
      const wrapper = mountEditor({})
      await flushPromises()
      await wrapper.findAll('.mode-btn')[1].trigger('click')
      await wrapper.find('textarea').setValue('{"mqtt": {"password": hunter2-made-up}}')

      expect(wrapper.get('.json-error').text()).toMatch(/Not valid JSON( \(line \d+, column \d+\))?\./)
      expect(wrapper.get('.json-error').text()).not.toContain('hunter2')
    })

    it('hands the text up when it is typed and does not parse', async () => {
      const wrapper = mountEditor({})
      await flushPromises()
      await wrapper.findAll('.mode-btn')[1].trigger('click')
      await wrapper.find('textarea').setValue('{"mqtt": {')
      expect(lastDraft(wrapper)).toBe('{"mqtt": {')
    })

    it('drops the draft when the text parses', async () => {
      const wrapper = mountEditor({}, { draft: '{"mqtt": {' })
      await flushPromises()
      await wrapper.find('textarea').setValue('{"power_metering": {"max_power": 1000}}')
      expect(lastDraft(wrapper)).toBeNull()
      expect(lastModel(wrapper)).toEqual({ power_metering: { max_power: 1000 } })
      expect(lastValid(wrapper)).toBe(true)
    })

    it('drops the draft when a form edit rewrites the text', async () => {
      const wrapper = mountEditor({}, { draft: '{"mqtt": {' })
      await flushPromises()
      await wrapper.findAll('.mode-btn')[0].trigger('click')
      await openSection(wrapper, 'power_metering')
      await wrapper.find('[data-path="power_metering.max_power"] input').setValue('2000')
      expect(lastDraft(wrapper)).toBeNull()
      expect(lastValid(wrapper)).toBe(true)
    })

    it('ignores a draft that parses: the body path owns it', async () => {
      const wrapper = mountEditor({ power_metering: { max_power: 2000 } }, { draft: '{"mqtt": {}}' })
      await flushPromises()
      expect(wrapper.find('textarea').exists()).toBe(false)
      expect(lastValid(wrapper)).toBe(true)
    })

    it('opens in Form view when no draft is given, as before', async () => {
      const wrapper = mountEditor({})
      await flushPromises()
      expect(wrapper.find('textarea').exists()).toBe(false)
      expect(wrapper.emitted('update:draft')).toBeUndefined()
    })
  })
})
