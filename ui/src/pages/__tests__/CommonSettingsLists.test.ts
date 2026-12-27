import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'

vi.mock('@/api/devices', () => ({ listDevices: vi.fn() }))
vi.mock('@/api/commonSettings', async (importActual) => {
  const actual = await importActual<typeof import('@/api/commonSettings')>()
  return { ...actual, getCommonSettings: vi.fn() }
})
vi.mock('@/api/deviceConfig', () => ({ getTypedDeviceConfig: vi.fn() }))
vi.mock('@/api/typedConfig', () => ({ getConfigSchema: vi.fn() }))
vi.mock('@/api/templates', async (importActual) => {
  const actual = await importActual<typeof import('@/api/templates')>()
  return { ...actual, createTemplate: vi.fn(), listDeviceTypes: vi.fn() }
})

import { listDevices } from '@/api/devices'
import { getCommonSettings } from '@/api/commonSettings'
import { getConfigSchema } from '@/api/typedConfig'
import { listDeviceTypes } from '@/api/templates'
import CommonSettingsPage from '../CommonSettingsPage.vue'

// The settings that are not shared: what the page lists beside the common ones (ginsys/shelly-manager#1058).

const device = (id: number) => ({
  id,
  name: `Plug ${id}`,
  ip: `10.0.0.${id}`,
  mac: `AA:BB:CC:00:00:0${id}`,
  type: 'Smart Plug',
  firmware: '1',
  status: 'online',
  last_seen: '',
  settings: JSON.stringify({ model: 'SHPLG-S', gen: 1 }),
})

const flag = (title: string) => ({ type: 'boolean', title })
const object = (title: string, properties: Record<string, unknown>) => ({ type: 'object', title, properties })

const schema = {
  type: 'object',
  properties: {
    cloud: object('Cloud', { enable: flag('Enable') }),
    system: object('System', { device: object('Device', { eco_mode: flag('Eco Mode') }) }),
    relay: object('Relay', {
      relays: { type: 'array', title: 'Relays', items: object('Relay', { schedule_rules: { type: 'array', title: 'Rules' } }) },
    }),
  },
}

const named = (...names: string[]) => names.map((deviceName, i) => ({ deviceId: i + 1, deviceName }))
const difference = (path: string, values: { value: unknown; devices: ReturnType<typeof named> }[], extra = {}) => ({
  path,
  values,
  missing: [],
  only: [],
  ...extra,
})
const ECO = 'system.device.eco_mode'
const eco = difference(ECO, [
  { value: true, devices: named('Hall', 'Kitchen') },
  { value: false, devices: named('Shed') },
])

const answerWith = (lists: Record<string, unknown> | undefined, more = {}) => ({
  compared: [1, 2, 3],
  skipped: [],
  deviceType: 'SHPLG-S',
  common: { cloud: { enable: false } },
  differing: { system: 4 },
  lists: lists && { differences: [], onlySome: [], notInTemplate: [], ...lists },
  ...more,
})

const LinkStub = defineComponent({
  props: ['to'],
  setup: (p, { slots }) => () => h('span', { 'data-to': JSON.stringify(p.to) }, slots.default?.()),
})

async function open() {
  const wrapper = mount(CommonSettingsPage, { global: { stubs: { RouterLink: LinkStub, ConfigView: true } } })
  await flushPromises()
  return wrapper
}

async function compared() {
  const wrapper = await open()
  await wrapper.get('[data-testid="compare"]').trigger('click')
  await flushPromises()
  return wrapper
}

const rows = (wrapper: Awaited<ReturnType<typeof open>>, list: string) =>
  wrapper.findAll(`[data-testid="${list}"] li`).map((li) => li.text().replace(/\s+/g, ' '))

async function linesFor(...differences: unknown[]) {
  ;(getCommonSettings as any).mockResolvedValue(answerWith({ differences }))
  return rows(await compared(), 'differences')
}

describe('CommonSettingsPage choosing devices', () => {
  beforeEach(() => {
    ;(listDevices as any).mockReset().mockResolvedValue({ items: [device(1), device(2), device(3)] })
    ;(getCommonSettings as any).mockReset().mockResolvedValue(answerWith({}))
    ;(getConfigSchema as any).mockReset().mockResolvedValue(schema)
    ;(listDeviceTypes as any).mockReset().mockResolvedValue([])
  })

  it('offers All devices first, has it chosen, and sends every device', async () => {
    const wrapper = await open()

    const modes = wrapper.findAll('.mode label').map((l) => l.text())
    expect(modes[0]).toBe('All devices (3)')
    expect((wrapper.get('[data-testid="mode-all"]').element as HTMLInputElement).checked).toBe(true)

    await wrapper.get('[data-testid="compare"]').trigger('click')
    expect(getCommonSettings).toHaveBeenCalledWith([1, 2, 3])
  })

  it('selects all and none in a hand pick', async () => {
    const wrapper = await open()
    await wrapper.get('[data-testid="mode-pick"]').setValue(true)

    await wrapper.get('[data-testid="select-all"]').trigger('click')
    await wrapper.get('[data-testid="compare"]').trigger('click')
    expect(getCommonSettings).toHaveBeenCalledWith([1, 2, 3])

    await wrapper.get('[data-testid="select-none"]').trigger('click')
    expect((wrapper.get('[data-testid="compare"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('says why more than 200 devices cannot be compared, before asking', async () => {
    ;(listDevices as any).mockResolvedValue({ items: Array.from({ length: 201 }, (_, i) => device(i + 1)) })
    const wrapper = await open()

    expect(wrapper.get('[data-testid="too-many"]').text()).toBe(
      'You have chosen 201 devices. One comparison takes at most 200: choose one model or pick by hand.',
    )
    expect((wrapper.get('[data-testid="compare"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('takes exactly 200 devices', async () => {
    ;(listDevices as any).mockResolvedValue({ items: Array.from({ length: 200 }, (_, i) => device(i + 1)) })
    const wrapper = await open()

    expect(wrapper.find('[data-testid="too-many"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="compare"]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('says once that the passwords and each device’s own settings are never compared', async () => {
    const text = (await compared()).text().replace(/\s+/g, ' ')

    expect(text).toContain('Wi-Fi, MQTT and login passwords are never compared: type them in the template.')
    expect(text.match(/every secret/g)).toHaveLength(1)
  })
})

describe('CommonSettingsPage lists', () => {
  beforeEach(() => {
    ;(listDevices as any).mockReset().mockResolvedValue({ items: [device(1), device(2), device(3)] })
    ;(getCommonSettings as any).mockReset()
    ;(getConfigSchema as any).mockReset().mockResolvedValue(schema)
    ;(listDeviceTypes as any).mockReset().mockResolvedValue([])
  })

  it('names the devices that differ from the most used value', async () => {
    expect(await linesFor(eco)).toEqual(['System › Device › Eco Mode: on for 2 of 3. Off: Shed.'])
    expect(getConfigSchema).toHaveBeenCalledWith(undefined, undefined, 'global')
  })

  it('names no device as the exception where no value is used more', async () => {
    const tie = difference(ECO, [
      { value: true, devices: named('Hall') },
      { value: false, devices: named('Shed') },
    ])

    expect(await linesFor(tie)).toEqual(['System › Device › Eco Mode: on: Hall. off: Shed.'])
  })

  it('stops at five names and three values', async () => {
    const many = difference(ECO, [
      { value: 'a', devices: named('1', '2', '3', '4', '5', '6', '7') },
      { value: 'b', devices: named('8', '9', '10', '11', '12', '13') },
      { value: 'c', devices: named('14') },
      { value: 'd', devices: named('15') },
      { value: 'e', devices: named('16') },
    ])

    expect(await linesFor(many)).toEqual([
      'System › Device › Eco Mode: a for 7 of 16. b: 8, 9, 10, 11, 12 and 1 more. c: 14. And 2 other values.',
    ])
  })

  it('says which devices do not hold a setting, and which types have it', async () => {
    const one = difference('cloud.enable', [{ value: false, devices: named('Hall') }], {
      missing: named('Shed'),
      only: ['Shelly 2.5'],
    })

    expect(await linesFor(one)).toEqual([
      'Cloud › Enable: off on 1 of 1 that holds it. Not in the import of: Shed. Only these types have this setting: Shelly 2.5.',
    ])
  })

  it('says none for an empty list', async () => {
    const rules = difference('relay.relays.0.schedule_rules', [
      { value: [], devices: named('Hall', 'Kitchen') },
      { value: ['0000-0123456-on'], devices: named('Shed') },
    ])

    expect(await linesFor(rules)).toEqual([
      'Relay › Relays › Item 0 › Rules: none for 2 of 3. 0000-0123456-on: Shed.',
    ])
  })

  it('lists settings in the order of the form', async () => {
    const cloud = difference('cloud.enable', eco.values)

    expect((await linesFor(eco, cloud)).map((line) => line.split(':')[0])).toEqual([
      'Cloud › Enable',
      'System › Device › Eco Mode',
    ])
  })

  it('keeps the other settings in two closed lists, each line with its reason', async () => {
    ;(getCommonSettings as any).mockResolvedValue(
      answerWith({
        onlySome: [{ path: 'cloud.enable', types: ['Shelly 2.5', 'Shelly Plug S'] }],
        notInTemplate: [
          { path: ECO, reason: 'channel_count' },
          { path: 'cloud.enable', reason: 'other_channel' },
        ],
      }),
    )
    const wrapper = await compared()

    const only = wrapper.get('[data-testid="only-some"]')
    expect(only.element.tagName).toBe('DETAILS')
    expect((only.element as HTMLDetailsElement).open).toBe(false)
    expect(only.get('summary').text()).toBe('Settings only some device types have (1)')
    expect(rows(wrapper, 'only-some')).toEqual(['Cloud › Enable: Shelly 2.5, Shelly Plug S'])

    const held = wrapper.get('[data-testid="not-in-template"]')
    expect((held.element as HTMLDetailsElement).open).toBe(false)
    expect(held.get('summary').text()).toBe('The same on every device that has it, but not in the template (2)')
    expect(rows(wrapper, 'not-in-template')).toEqual([
      'Cloud › Enable: another channel has nothing in common',
      'System › Device › Eco Mode: the devices have different numbers of channels',
    ])
  })

  it('says so when no setting differs', async () => {
    ;(getCommonSettings as any).mockResolvedValue(answerWith({}))
    const wrapper = await compared()

    expect(wrapper.get('[data-testid="no-differences"]').text()).toBe('No setting differs between the compared devices.')
    expect(wrapper.find('[data-testid="only-some"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="not-in-template"]').exists()).toBe(false)
  })

  it('shows no list, and never that nothing differs, for an answer that has none', async () => {
    ;(getCommonSettings as any).mockResolvedValue(answerWith(undefined))
    const wrapper = await compared()

    expect(wrapper.find('[data-testid="common-result"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="setting-lists"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('No setting differs')
  })

  it('shows no list for one device', async () => {
    ;(getCommonSettings as any).mockResolvedValue(answerWith({}, { compared: [1] }))
    const wrapper = await compared()

    expect(wrapper.find('[data-testid="setting-lists"]').exists()).toBe(false)
  })

  it('gives the save dialog the number of lines it lists per section', async () => {
    ;(getCommonSettings as any).mockResolvedValue(
      answerWith(
        { differences: [eco], notInTemplate: [{ path: 'system.device.mode', reason: 'other_channel' }] },
        { common: { system: { device: { discoverable: true } } } },
      ),
    )
    ;(getConfigSchema as any).mockResolvedValue({
      type: 'object',
      properties: { system: object('System', { device: object('Device', { discoverable: flag('Discoverable') }) }) },
    })
    const wrapper = await compared()
    await wrapper.get('[data-testid="common-create"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="section-differing-system"]').text()).toBe('(2 left out)')
    expect(wrapper.get('[data-testid="from-import-partial"]').text()).toBe(
      'A section with a count is saved without the settings the devices do not all share.',
    )
  })

  it('has the save dialog ask the form of the device the server names', async () => {
    ;(getCommonSettings as any).mockResolvedValue(answerWith({}, { formDeviceId: 2 }))
    const wrapper = await compared()
    await wrapper.get('[data-testid="common-create"]').trigger('click')
    await flushPromises()

    expect(getConfigSchema).toHaveBeenLastCalledWith(undefined, 2)
  })
})
