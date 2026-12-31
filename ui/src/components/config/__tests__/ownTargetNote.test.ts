// A password of a template goes to a server or a network that the device may name itself: the field
// says so (ginsys/shelly-manager#1246).
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import ConfigSchemaField from '../ConfigSchemaField.vue'
import DeviceSettingsTable from '../DeviceSettingsTable.vue'
import { getConfigSchema } from '@/api/typedConfig'

vi.mock('@/api/typedConfig', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/typedConfig')>()),
  getConfigSchema: vi.fn(),
}))

const SERVER_WORDS = "This password comes from the template, but the server is this device's own."
const NETWORK_WORDS = "This password comes from the template, but the network is this device's own."

const text = (title: string) => ({ type: 'string', title })
const password = { type: 'string', title: 'Password', format: 'password' }
const schema = {
  type: 'object',
  properties: {
    wifi: { type: 'object', title: 'Wi-Fi', properties: { ssid: text('Network name'), password } },
    mqtt: { type: 'object', title: 'MQTT', properties: { server: text('Server'), user: text('User name'), pass: password } },
    auth: { type: 'object', title: 'Login', properties: { user: text('User name'), pass: password } },
  },
}

const template = {
  wifi: { ssid: 'example-house', password: '********' },
  mqtt: { server: '192.0.2.10', user: 'house', pass: '********' },
  auth: { user: 'admin', pass: '********' },
}
const otherServer = { mqtt: { server: '192.0.2.20' } }

function field(path: string[], overrides: object, more: Record<string, unknown> = {}) {
  const name = path[path.length - 1]
  return mount(ConfigSchemaField, {
    props: {
      name, path, overrides, inherited: template, errors: {},
      schema: (schema.properties as any)[path[0]].properties[name],
      ...more,
    } as any,
  })
}
type Field = ReturnType<typeof field>
const note = (wrapper: { find: Field['find'] }) => {
  const found = wrapper.find('[data-note="own-target"]')
  return found.exists() ? found.text() : ''
}

describe.each([['the field', false], ['the table line', true]])('%s of a password of the template', (_, bare) => {
  it('says that the server is the device\'s own, and names that in the box for a screen reader', () => {
    const wrapper = field(['mqtt', 'pass'], otherServer, { bare })

    expect(note(wrapper)).toBe(SERVER_WORDS)
    const id = wrapper.get('[data-note="own-target"]').attributes('id')
    expect(id).toBeTruthy()
    expect(wrapper.get('input').attributes('aria-describedby')).toBe(id)
  })

  it('says it of a network of the device\'s own', () => {
    const wrapper = field(['wifi', 'password'], { wifi: { ssid: 'example-shed' } }, { bare })

    expect(note(wrapper)).toBe(NETWORK_WORDS)
  })

  it('follows what is typed, before a save', async () => {
    const wrapper = field(['mqtt', 'pass'], {}, { bare })
    expect(note(wrapper)).toBe('')

    await wrapper.setProps({ overrides: otherServer })
    expect(note(wrapper)).toBe(SERVER_WORDS)
    await wrapper.setProps({ overrides: { mqtt: { server: '192.0.2.20', pass: 'typed' } } })
    expect(note(wrapper)).toBe('')
    expect(wrapper.get('input').attributes('aria-describedby')).toBeUndefined()
  })

  // The cases in which nothing is said.
  it('says nothing where the password is the device\'s own, typed or saved', () => {
    for (const pass of ['typed', '********']) {
      expect(note(field(['mqtt', 'pass'], { mqtt: { server: '192.0.2.20', pass } }, { bare }))).toBe('')
    }
  })

  it('says nothing where the server is the template\'s: taken back, or typed the same', () => {
    expect(note(field(['mqtt', 'pass'], {}, { bare }))).toBe('')
    expect(note(field(['mqtt', 'pass'], { mqtt: { server: '192.0.2.10' } }, { bare }))).toBe('')
  })

  it('says nothing where the template holds no password', () => {
    for (const inherited of [{ mqtt: { server: '192.0.2.10' } }, { mqtt: { server: '192.0.2.10', pass: '' } }, null]) {
      expect(note(field(['mqtt', 'pass'], otherServer, { bare, inherited }))).toBe('')
    }
  })

  it('says nothing of a user name, or of the login of the device, which has no server beside it', () => {
    expect(note(field(['mqtt', 'user'], otherServer, { bare }))).toBe('')
    expect(note(field(['auth', 'pass'], { auth: { user: 'me' } }, { bare }))).toBe('')
  })
})

it('says nothing in the form of a template', () => {
  expect(note(field(['mqtt', 'pass'], otherServer, { layer: true }))).toBe('')
})

it('names the error of a table line first, then the note', () => {
  const wrapper = field(['mqtt', 'pass'], otherServer, { bare: true, errors: { 'mqtt.pass': 'Too long.' } })

  const ids = [wrapper.get('[role="alert"]').attributes('id'), wrapper.get('[data-note="own-target"]').attributes('id')]
  expect(wrapper.get('input').attributes('aria-describedby')).toBe(ids.join(' '))
})

describe('the settings table of a device', () => {
  beforeEach(() => {
    vi.mocked(getConfigSchema).mockReset().mockResolvedValue(schema as any)
  })

  it('says it under the password box while the other server is not saved yet', async () => {
    const edit = (overrides: object) => ({ overrides, held: {}, inherited: template, sources: {}, errors: {}, unfinished: [], disabled: false })
    const line = (path: string) => ({ path, state: 'not_checked' as const, source: 'House', secret: path === 'mqtt.pass' })
    const wrapper = mount(DeviceSettingsTable, {
      props: {
        deviceId: 1,
        comparison: { read_at: '2026-12-25T09:12:00Z', differs: 0, lines: [line('mqtt.server'), line('mqtt.pass')] },
        edit: edit({}),
      },
    })
    await flushPromises()
    await wrapper.get('[data-group="mqtt"] button.toggle').trigger('click')
    const row = () => wrapper.get('tr[data-path="mqtt.pass"]')
    expect(note(row())).toBe('')

    await wrapper.setProps({ edit: edit(otherServer) })
    expect(note(row())).toBe(SERVER_WORDS)
  })
})
