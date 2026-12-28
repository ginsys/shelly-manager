import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import ConfigEditor from '../ConfigEditor.vue'
import type { ConfigSchema } from '@/api/typedConfig'

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

import { getConfigSchema } from '@/api/typedConfig'

// ginsys/shelly-manager#1105: a template form leaves out a setting no device can take, unless the
// template holds a value there, and then says what to do about it. Every value here is made up.
enableAutoUnmount(afterEach)

const text = (title: string, applicable: boolean, more: Record<string, unknown> = {}) =>
  ({ type: 'string', title, 'x-applicable': applicable, ...more })
const group = (title: string, properties: Record<string, unknown>) => ({ type: 'object', title, properties })
const template = {
  type: 'object',
  'x-apply-supported': true,
  properties: {
    network: group('Network', { sta: group('Station', { pass: text('Password', false, { format: 'password' }) }) }),
    system: group('System Settings', {
      device: group('Device Settings', { name: text('Name', true), tz: text('Timezone', false) }),
      debug: group('Debug', { level: text('Level', false) }),
      location: group('Location', { lat: text('Latitude', false) }),
    }),
    location: group('Location', { tz: text('Time zone', true) }),
  },
} as unknown as ConfigSchema

const HINT = 'The same setting under Location works.'
const NONE = 'No device can take this setting. The template cannot be used until you remove it.'
const MASK = '********'

type Props = Record<string, unknown>
// The editor as a page holds it: what it emits comes back as its value.
async function open(model: Record<string, unknown>, props: Props = {}, schema: ConfigSchema = template) {
  vi.mocked(getConfigSchema).mockResolvedValue(schema)
  const body = ref(model)
  const Page = defineComponent({
    components: { ConfigEditor },
    setup: () => ({ body, props: { scope: 'global', layer: true, ...props } }),
    template: '<ConfigEditor v-bind="props" :model-value="body" @update:model-value="v => body = v" />',
  })
  // The test setup replaces document.body.appendChild, so the host is appended with append.
  const host = document.createElement('div')
  document.body.append(host)
  const wrapper = mount(Page, { attachTo: host })
  await flushPromises()
  return { wrapper, body, editor: wrapper.findComponent(ConfigEditor) }
}
type Opened = Awaited<ReturnType<typeof open>>
const header = (o: Opened, section: string) => o.wrapper.get(`[data-section="${section}"] .section-header`)
const field = (o: Opened, path: string) => o.wrapper.find(`[data-path="${path}"]`)
const removeButton = (o: Opened, path: string) => o.wrapper.get(`[data-path="${path}"] [data-action="remove"]`)
async function press(o: Opened, path: string) {
  const button = removeButton(o, path)
  ;(button.element as HTMLElement).focus()
  await button.trigger('click')
  await flushPromises()
}

describe('a template form and a setting no device can take', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
  })

  it('leaves it out, and a group or a section with nothing left', async () => {
    const o = await open({})
    await header(o, 'system').trigger('click')

    expect(field(o, 'system.device.name').exists()).toBe(true)
    expect(field(o, 'system.device.tz').exists()).toBe(false)
    expect(field(o, 'system.debug').exists()).toBe(false)
    expect(field(o, 'system.location').exists()).toBe(false)
    expect(o.wrapper.find('[data-section="network"]').exists()).toBe(false)
    expect(o.wrapper.find('[data-section="location"]').exists()).toBe(true)
  })

  it('shows one the template holds, says what to do and offers Remove', async () => {
    const o = await open({ system: { device: { tz: 'Made-up/Zone' }, debug: { level: 'loud' }, location: { lat: '1' } } })

    expect(field(o, 'system.device.tz').get('[data-note="dead"]').text()).toBe(`${NONE} ${HINT}`)
    expect(field(o, 'system.location.lat').get('[data-note="dead"]').text()).toBe(`${NONE} ${HINT}`)
    expect(field(o, 'system.debug.level').get('[data-note="dead"]').text()).toBe(NONE)
    expect(removeButton(o, 'system.device.tz').text()).toBe('Remove')
    expect(removeButton(o, 'system.device.tz').attributes('aria-label')).toBe('Remove Timezone')
    expect(field(o, 'system.device.tz').find('[data-action="reset"]').exists()).toBe(false)
    expect(o.wrapper.text()).not.toContain('Not applied')
    // A dimmed field would make its words and Remove look switched off.
    expect(field(o, 'system.device.tz').classes()).not.toContain('readonly')
  })

  it('speaks of the model in a template made for one', async () => {
    const o = await open({ system: { debug: { level: 'loud' } } }, { scope: undefined, deviceType: 'SHPLG-S' })

    expect(field(o, 'system.debug.level').get('[data-note="dead"]').text())
      .toBe('A device of this model cannot take this setting. The template cannot be used until you remove it.')
  })

  it('shows what it showed before for a model apply does not support', async () => {
    const o = await open({ system: { debug: { level: 'loud' } } }, {},
      { ...template, 'x-apply-supported': false })

    expect(field(o, 'system.device.tz').exists()).toBe(true)
    expect(o.wrapper.find('[data-section="network"]').exists()).toBe(true)
    expect(o.wrapper.find('[data-action="remove"]').exists()).toBe(false)
    expect(field(o, 'system.debug.level').text()).toContain('Not applied')
  })

  it('leaves the form of a device as it was', async () => {
    const o = await open({ system: { debug: { level: 'loud' } } }, { layer: false })

    expect(field(o, 'system.device.tz').exists()).toBe(true)
    expect(o.wrapper.find('[data-action="remove"]').exists()).toBe(false)
  })

  it('removes the value, leaves no empty section and keeps the focus in the form', async () => {
    const o = await open({ system: { debug: { level: 'loud' }, device: { name: 'porch', tz: 'Made-up/Zone' } } })

    await press(o, 'system.device.tz')

    expect(o.body.value).toEqual({ system: { debug: { level: 'loud' }, device: { name: 'porch' } } })
    expect(field(o, 'system.device.tz').exists()).toBe(false)
    expect(document.activeElement).toBe(removeButton(o, 'system.debug.level').element)

    await press(o, 'system.debug.level')
    expect(o.body.value).toEqual({ system: { device: { name: 'porch' } } })
    expect(field(o, 'system.debug').exists()).toBe(false)
    expect(o.wrapper.element.contains(document.activeElement)).toBe(true)
  })

  it('takes the section away with its last value', async () => {
    const o = await open({ system: { debug: { level: 'loud' } } },
      {}, { ...template, properties: { system: group('System Settings', { debug: group('Debug', { level: text('Level', false) }) }) } } as unknown as ConfigSchema)

    await press(o, 'system.debug.level')

    expect(o.body.value).toEqual({})
    expect(o.wrapper.find('[data-section="system"]').exists()).toBe(false)
  })

  it('shows a saved password of such a field, and removes it with a null', async () => {
    const o = await open({}, { inherited: { network: { sta: { pass: MASK } } } })

    expect(header(o, 'network').attributes('aria-expanded')).toBe('true')
    expect(field(o, 'network.sta.pass').find('[data-action="clear-secret"]').exists()).toBe(false)
    await press(o, 'network.sta.pass')

    expect(o.body.value).toEqual({ network: { sta: { pass: null } } })
    expect(o.wrapper.find('[data-section="network"]').exists()).toBe(false)
    expect(o.editor.emitted('update:valid')!.at(-1)![0]).toBe(true)
  })

  it('counts no removed password as a value of its section', async () => {
    const two = group('Network', {
      sta: group('Station', { pass: text('Password', false, { format: 'password' }) }),
      ap: group('Access point', { pass: text('Password', false, { format: 'password' }) }),
    })
    const o = await open({}, { inherited: { network: { sta: { pass: MASK }, ap: { pass: MASK } } } },
      { ...template, properties: { network: two } } as unknown as ConfigSchema)

    await press(o, 'network.sta.pass')

    expect(field(o, 'network.sta.pass').exists()).toBe(false)
    expect(field(o, 'network.ap.pass').exists()).toBe(true)
    expect(header(o, 'network').text()).not.toContain('override')
  })

  it('leaves a field out of a list entry unless an entry holds it', async () => {
    const relays = {
      type: 'array',
      title: 'Channels',
      items: group('Channel', {
        id: { type: 'integer', 'x-applicable': true },
        name: text('Name', true),
        label: text('Label', false),
        icon: text('Icon', false),
      }),
    }
    const o = await open({ relay: { relays: [{ id: 0, label: 'porch' }] } }, {},
      { ...template, properties: { relay: group('Relay', { relays }) } } as unknown as ConfigSchema)

    expect(field(o, 'relay.relays.0.name').exists()).toBe(true)
    expect(removeButton(o, 'relay.relays.0.label').text()).toBe('Remove')
    expect(field(o, 'relay.relays.0.icon').exists()).toBe(false)
  })

  const channels = {
    type: 'array',
    title: 'Channels',
    items: group('Channel', {
      id: { type: 'integer', 'x-applicable': true },
      name: text('Name', true),
      label: text('Label', false),
    }),
  }

  it('shows a field only in the list entry that holds it', async () => {
    const o = await open({ relay: { relays: [{ id: 0, label: 'porch' }, { id: 1, name: 'hall' }] } }, {},
      { ...template, properties: { relay: group('Relay', { relays: channels }) } } as unknown as ConfigSchema)

    expect(removeButton(o, 'relay.relays.0.label').text()).toBe('Remove')
    expect(field(o, 'relay.relays.1.name').exists()).toBe(true)
    expect(field(o, 'relay.relays.1.label').exists()).toBe(false)
  })

  it('offers Remove for an empty saved password, and removes it with a null', async () => {
    const o = await open({ network: { sta: { pass: '' } } })

    await press(o, 'network.sta.pass')

    expect(o.body.value).toEqual({ network: { sta: { pass: null } } })
    expect(o.wrapper.find('[data-section="network"]').exists()).toBe(false)
    expect(o.editor.emitted('update:valid')!.at(-1)![0]).toBe(true)
  })

  it('shows an empty saved password that apply writes as a field that is not set', async () => {
    const o = await open({ network: { sta: { pass: '' } } }, {}, { ...template, properties: {
      network: group('Network', { sta: group('Station', { pass: text('Password', true, { format: 'password' }) }) }),
    } } as unknown as ConfigSchema)

    expect(field(o, 'network.sta.pass').text()).not.toContain('Override')
    expect(field(o, 'network.sta.pass').find('[data-action="reset"]').exists()).toBe(false)
  })

  it('takes no null for a setting that is no password', async () => {
    const o = await open({ system: { debug: { level: null } } })

    expect(o.editor.emitted('update:valid')!.at(-1)![0]).toBe(false)
  })

  it('opens no section of a model apply does not support for a saved password alone', async () => {
    const o = await open({}, { inherited: { network: { sta: { pass: MASK } } } },
      { ...template, 'x-apply-supported': false })

    expect(header(o, 'network').attributes('aria-expanded')).toBe('false')
  })

  it('writes no password in the text or in a title', async () => {
    const o = await open({ network: { sta: { pass: 'made-up-secret' } } })

    expect(field(o, 'network.sta.pass').find('[data-action="remove"]').exists()).toBe(true)
    expect(o.wrapper.text()).not.toContain('made-up-secret')
    expect(o.wrapper.findAll('[title], [aria-label]').map(e => `${e.attributes('title')} ${e.attributes('aria-label')}`).join())
      .not.toContain('made-up-secret')
  })

  // A native button is what Enter and Space work on.
  it('opens a section with a button that says whether it is open', async () => {
    const o = await open({})
    const button = header(o, 'system')

    expect(button.element.tagName).toBe('BUTTON')
    expect(button.attributes('type')).toBe('button')
    expect(button.attributes('aria-expanded')).toBe('false')
    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')
  })
})
