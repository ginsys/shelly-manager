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

const i3 = { device_type: 'SHIX3-1', name: 'Shelly i3', devices: 1 }
const plug = { device_type: 'SHPLG-S', name: 'Shelly Plug S', devices: 2 }

// A cut-down template schema in the shape GET /config/schema?scope=global returns.
const template: ConfigSchema = {
  type: 'object',
  'x-apply-supported': true,
  'x-type-check': { devices: 4, unknown: 1 },
  properties: {
    mqtt: {
      type: 'object',
      title: 'MQTT Settings',
      properties: {
        server: { type: 'string', title: 'Server', 'x-applicable': true, 'x-not-on': [i3, plug] },
        port: { type: 'integer', title: 'Port', 'x-applicable': true },
      },
    },
    system: {
      type: 'object',
      title: 'System',
      properties: {
        device: {
          type: 'object',
          title: 'Device',
          'x-not-on': [plug],
          properties: { name: { type: 'string', 'x-applicable': true } },
        },
      },
    },
    roller: {
      type: 'object',
      title: 'Roller',
      'x-not-on': [plug],
      properties: { max_open_time: { type: 'integer', 'x-applicable': true } },
    },
    actions: {
      type: 'array',
      title: 'Actions',
      'x-not-on': [i3],
      items: { type: 'object', properties: { name: { type: 'string', 'x-applicable': true } } },
    },
  },
}

// The schema of one device, as the device settings form reads it: no key of the notes.
const device: ConfigSchema = {
  type: 'object',
  'x-device-type': 'SHPLG-S',
  'x-apply-supported': true,
  properties: {
    mqtt: {
      type: 'object',
      title: 'MQTT Settings',
      properties: { server: { type: 'string', title: 'Server', 'x-applicable': true } },
    },
  },
}

async function open(schema: ConfigSchema, ...sections: string[]) {
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  const wrapper = mount(ConfigEditor, { props: { modelValue: {}, scope: 'global', layer: true } })
  await flushPromises()
  for (const section of sections) {
    await wrapper.get(`[data-section="${section}"] .section-header`).trigger('click')
  }
  return wrapper
}

// The text a screen reader adds to the element: what its aria-describedby points at.
function described(wrapper: Awaited<ReturnType<typeof open>>, selector: string): string | undefined {
  const id = wrapper.get(selector).attributes('aria-describedby')
  return id === undefined ? undefined : wrapper.get(`[id="${id}"]`).text()
}

describe('ConfigEditor notes on settings a device type cannot take', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
  })

  it('writes the types beside the field, names them with the field, and leaves it fillable', async () => {
    const wrapper = await open(template, 'mqtt')
    const note = 'Not on: Shelly i3 (1 device), Shelly Plug S (2 devices)'
    expect(wrapper.get('[data-path="mqtt.server"] [data-note="not-on"]').text()).toBe(note)
    expect(described(wrapper, '[id="cfg-mqtt-server"]')).toBe(note)
    expect(wrapper.get('[id="cfg-mqtt-server"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-path="mqtt.port"] [data-note="not-on"]').exists()).toBe(false)
    expect(described(wrapper, '[id="cfg-mqtt-port"]')).toBeUndefined()

    await wrapper.get('[id="cfg-mqtt-server"]').setValue('broker.example')
    expect(wrapper.emitted('update:modelValue')!.at(-1)![0]).toEqual({ mqtt: { server: 'broker.example' } })
    expect(wrapper.emitted('update:valid')!.at(-1)![0]).toBe(true)
  })

  it('writes the note of a section under its header, closed or open', async () => {
    const wrapper = await open(template)
    const note = 'Not on: Shelly Plug S (2 devices)'
    expect(wrapper.get('[data-section="roller"] [data-note="not-on"]').text()).toBe(note)
    expect(described(wrapper, '[data-section="roller"]')).toBe(note)
    expect(wrapper.get('[data-section="roller"]').attributes('role')).toBe('group')
  })

  it('writes the note of a group once, on the group', async () => {
    const wrapper = await open(template, 'system')
    const group = '[data-path="system.device"]'
    expect(described(wrapper, group)).toBe('Not on: Shelly Plug S (2 devices)')
    expect(wrapper.findAll('[data-section="system"] [data-note="not-on"]')).toHaveLength(1)
  })

  it('writes the note of a list that is a whole section once', async () => {
    const wrapper = await open(template, 'actions')
    expect(wrapper.findAll('[data-section="actions"] [data-note="not-on"]')).toHaveLength(1)
  })

  it('says once what the note means, and how many devices are not counted', async () => {
    const wrapper = await open(template)
    expect(wrapper.get('[data-testid="type-check"]').text()).toBe(
      '"Not on" names the devices you have that cannot take a setting: a device type, or a device with older firmware. Apply can still refuse a value, or a setting on one device.',
    )
    expect(wrapper.get('[data-testid="type-check-unknown"]').text()).toBe(
      '1 device is not counted: Shelly Manager does not know what its type can take.',
    )
  })

  it('writes several uncounted devices in the plural, and nothing when all are counted', async () => {
    const two = await open({ ...template, 'x-type-check': { devices: 4, unknown: 2 } })
    expect(two.get('[data-testid="type-check-unknown"]').text()).toBe(
      '2 devices are not counted: Shelly Manager does not know what their types can take.',
    )
    setActivePinia(createPinia())
    const none = await open({ ...template, 'x-type-check': { devices: 4, unknown: 0 } })
    expect(none.find('[data-testid="type-check-unknown"]').exists()).toBe(false)
  })

  it('says nothing about device types when there is no device', async () => {
    const wrapper = await open({ ...template, 'x-type-check': { devices: 0, unknown: 0 } })
    expect(wrapper.find('[data-testid="type-check"]').exists()).toBe(false)
  })

  it('leaves the settings form of a device as it was', async () => {
    const wrapper = await open(device, 'mqtt')
    expect(wrapper.find('[data-testid="type-check"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="type-check-unknown"]').exists()).toBe(false)
    expect(wrapper.find('[data-note="not-on"]').exists()).toBe(false)
    expect(wrapper.findAll('[aria-describedby]')).toHaveLength(0)
    expect(wrapper.findAll('[role="group"]')).toHaveLength(0)
  })
})
