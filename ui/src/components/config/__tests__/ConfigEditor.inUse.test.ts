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
const olderPlug = { device_type: 'SHPLG-S', name: 'Shelly Plug S', devices: 1, older_firmware: ['Kitchen plug'] }

// Two of the five settings can be taken by no device: cloud.server and the whole roller section.
const template: ConfigSchema = {
  type: 'object',
  'x-apply-supported': true,
  'x-type-check': { devices: 3, unknown: 0, unread: 1 },
  properties: {
    mqtt: {
      type: 'object',
      title: 'MQTT Settings',
      properties: {
        server: { type: 'string', title: 'Server', 'x-applicable': true },
        keep_alive: { type: 'integer', title: 'Keep alive', 'x-applicable': true, 'x-not-on': [i3, olderPlug] },
      },
    },
    cloud: {
      type: 'object',
      title: 'Cloud',
      properties: {
        enable: { type: 'boolean', title: 'Enable', 'x-applicable': true },
        server: { type: 'string', title: 'Server', 'x-applicable': true, 'x-no-device': true },
      },
    },
    roller: {
      type: 'object',
      title: 'Roller',
      'x-not-on': [i3],
      properties: { max_open_time: { type: 'integer', title: 'Open', maximum: 60, 'x-applicable': true, 'x-no-device': true } },
    },
  },
}

async function open(modelValue: Record<string, any> = {}, schema: ConfigSchema = template) {
  setActivePinia(createPinia())
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  const wrapper = mount(ConfigEditor, { props: { modelValue, scope: 'global', layer: true } })
  await flushPromises()
  return wrapper
}

type Form = Awaited<ReturnType<typeof open>>

async function expand(wrapper: Form, section: string) {
  const header = wrapper.get(`[data-section="${section}"] .section-header`)
  if (header.attributes('aria-expanded') !== 'true') await header.trigger('click')
}

const switchRow = (wrapper: Form) => wrapper.find('[data-testid="show-all"]')

describe('ConfigEditor settings the devices in use can take', () => {
  beforeEach(() => vi.mocked(getConfigSchema).mockReset())

  it('leaves out what no device can take, and the switch brings it back with its number', async () => {
    const wrapper = await open()
    await expand(wrapper, 'cloud')
    expect(wrapper.find('[data-path="cloud.enable"]').exists()).toBe(true)
    expect(wrapper.find('[data-path="cloud.server"]').exists()).toBe(false)
    expect(wrapper.find('[data-section="roller"]').exists()).toBe(false)
    expect(switchRow(wrapper).text()).toBe('Also show settings none of your devices can take (2)')

    await switchRow(wrapper).get('input').setValue(true)

    expect(wrapper.find('[data-path="cloud.server"]').exists()).toBe(true)
    expect(wrapper.find('[data-section="roller"]').exists()).toBe(true)
    expect(switchRow(wrapper).text()).toBe('Also show settings none of your devices can take (2)')
  })

  it('shows a setting the template holds, also with an error, and keeps it when it is emptied', async () => {
    const wrapper = await open({ roller: { max_open_time: 90 } })
    await expand(wrapper, 'roller')
    const field = wrapper.get('[data-path="roller.max_open_time"]')
    expect(field.text()).toContain('60')
    expect(switchRow(wrapper).text()).toContain('(1)')

    await field.get('input').setValue('')

    expect(wrapper.find('[data-path="roller.max_open_time"]').exists()).toBe(true)
  })

  it('shows a held setting beside others of its group', async () => {
    const wrapper = await open({ cloud: { server: 'cloud.example' } })
    await expand(wrapper, 'cloud')
    expect(wrapper.find('[data-path="cloud.server"]').exists()).toBe(true)
    expect(switchRow(wrapper).text()).toContain('(1)')
  })

  it('shows a field that holds a null, with its error', async () => {
    const wrapper = await open({ cloud: { server: null } })
    await expand(wrapper, 'cloud')
    expect(wrapper.find('[data-path="cloud.server"]').exists()).toBe(true)
  })

  it('brings nothing back for an empty section or list', async () => {
    const lists: ConfigSchema = {
      ...template,
      properties: {
        ...template.properties,
        relay: {
          type: 'object',
          title: 'Relay',
          properties: {
            relays: {
              type: 'array',
              title: 'Relays',
              items: {
                type: 'object',
                // The server marks the id of an entry as a field apply does not write.
                properties: { id: { type: 'integer', 'x-applicable': false }, limit: { type: 'integer', 'x-applicable': true, 'x-no-device': true } },
              },
            },
          },
        },
      },
    }
    const wrapper = await open({ roller: {}, relay: { relays: [] } }, lists)
    expect(wrapper.find('[data-section="roller"]').exists()).toBe(false)
    expect(wrapper.find('[data-section="relay"]').exists()).toBe(false)
    expect(switchRow(wrapper).text()).toContain('(3)')

    // A list with an entry stays in sight, also where the entry holds no setting. Entries addressed
    // by id show the filtered fields: nothing comes back with them.
    const byId = await open({ relay: { relays: [{ id: 1 }] } }, lists)
    await expand(byId, 'relay')
    expect(byId.find('[data-path="relay.relays"]').exists()).toBe(true)
    expect(byId.find('[data-path$=".limit"]').exists()).toBe(false)
    expect(switchRow(byId).text()).toContain('(3)')

    // Any other list shows as it is, in a box that can be edited.
    const twice = await open({ relay: { relays: [{ id: 1 }, { id: 1 }] } }, lists)
    await expand(twice, 'relay')
    expect(twice.get('[data-path="relay.relays"] textarea').attributes('disabled')).toBeUndefined()
  })

  it('has no switch where nothing is left out', async () => {
    const all: ConfigSchema = { ...template, properties: { mqtt: template.properties.mqtt } }
    const wrapper = await open({}, all)
    expect(switchRow(wrapper).exists()).toBe(false)
  })

  it('is off again at the next opening', async () => {
    const first = await open()
    await switchRow(first).get('input').setValue(true)
    first.unmount()
    const next = await open()
    expect((switchRow(next).get('input').element as HTMLInputElement).checked).toBe(false)
  })

  it('counts older firmware in the note and names the devices one step away', async () => {
    const wrapper = await open()
    await expand(wrapper, 'mqtt')
    const field = wrapper.get('[data-path="mqtt.keep_alive"]')
    expect(field.get('[data-note="not-on"]').text()).toBe(
      'Not on: Shelly i3 (1 device), 1 Shelly Plug S with older firmware',
    )
    expect(field.get('details summary').text()).toBe('Which devices?')
    expect((field.get('details').element as HTMLDetailsElement).open).toBe(false)
    expect(field.get('details').text()).toContain('Older firmware: Kitchen plug.')
  })

  it('says what a note means and how many firmwares are not known', async () => {
    const wrapper = await open()
    expect(wrapper.get('[data-testid="type-check"]').text()).toBe(
      '"Not on" names the devices you have that cannot take a setting: a device type, or a device with older firmware. Apply can still refuse a value, or a setting on one device.',
    )
    expect(wrapper.get('[data-testid="type-check-unread"]').text()).toBe(
      'The firmware of 1 device is not known: Shelly Manager has no reading of its settings.',
    )
    const two = await open({}, { ...template, 'x-type-check': { devices: 3, unknown: 0, unread: 2 } })
    expect(two.get('[data-testid="type-check-unread"]').text()).toBe(
      'The firmware of 2 devices is not known: Shelly Manager has no reading of their settings.',
    )
  })

  it('sends the body as the person made it, hidden settings and all', async () => {
    const held = { cloud: { server: 'cloud.example' } }
    const wrapper = await open(held)
    await expand(wrapper, 'mqtt')

    await wrapper.get('[data-path="mqtt.server"] input').setValue('broker.example')

    expect(wrapper.emitted('update:modelValue')!.at(-1)![0]).toEqual({
      cloud: { server: 'cloud.example' },
      mqtt: { server: 'broker.example' },
    })
    expect(wrapper.emitted('update:valid')!.at(-1)![0]).toBe(true)
  })
})
