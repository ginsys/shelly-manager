import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import DeviceForm from '../DeviceForm.vue'
import type { Device } from '../../../api/types'

// A row as a search stores it (ginsys/shelly-manager#1025).
const foundDevice = {
  id: 7,
  name: 'Shelly-001025',
  ip: '192.0.2.25',
  mac: '68C63A001025',
  type: 'Smart Plug',
} as Device

function editing(device: Partial<Device> = {}) {
  return mount(DeviceForm, { props: { isEdit: true, device: { ...foundDevice, ...device } as Device } })
}

function valid(wrapper: ReturnType<typeof editing>): boolean {
  return (wrapper.find('form').element as HTMLFormElement).checkValidity()
}

async function submit(wrapper: ReturnType<typeof editing>) {
  await wrapper.find('form').trigger('submit')
  return wrapper.emitted('submit')?.[0]?.[0]
}

describe('DeviceForm', () => {
  it('saves a found device and sends only the changed name', async () => {
    const wrapper = editing()
    expect((wrapper.find('#type').element as HTMLInputElement).value).toBe('Smart Plug')

    await wrapper.find('#name').setValue('Plug in the hall')

    expect(valid(wrapper)).toBe(true)
    expect(await submit(wrapper)).toEqual({ name: 'Plug in the hall' })
  })

  it.each<[string, Partial<Device>]>([
    ['a host name with a port', { ip: 'plug.lan:8080' }],
    ['a type that no list holds', { type: 'My own type' }],
    ['a MAC with colons', { mac: '68:C6:3A:00:10:25' }],
    ['a MAC with dashes and small letters', { mac: '68-c6-3a-00-10-25' }],
    ['no MAC', { mac: '' }],
    ['a stored text that is no MAC', { mac: 'unknown' }],
    ['no type and no address', { type: '', ip: '' }],
  ])('saves a device with %s', async (_, device) => {
    const wrapper = editing(device)

    await wrapper.find('#name').setValue('Renamed')

    expect(valid(wrapper)).toBe(true)
    expect(await submit(wrapper)).toEqual({ name: 'Renamed' })
  })

  it('sends an empty MAC when it was cleared', async () => {
    const wrapper = editing()

    await wrapper.find('#mac').setValue('')

    expect(await submit(wrapper)).toEqual({ mac: '' })
  })

  it.each(['68:C6:3A:00:10:26', '68-c6-3a-00-10-26', '68c6.3a00.1026', '68C63A001026', '68 C6 3A 00 10 26'])(
    'takes the typed MAC %s',
    async mac => {
      const wrapper = editing()

      await wrapper.find('#mac').setValue(mac)

      expect(valid(wrapper)).toBe(true)
      expect(await submit(wrapper)).toEqual({ mac })
    }
  )

  it.each(['68:C6:3A', 'not a mac', '68C63A00102G'])('says why %s is not a MAC', async mac => {
    const wrapper = editing()

    await wrapper.find('#mac').setValue(mac)

    expect(await submit(wrapper)).toBeUndefined()
    expect(wrapper.text()).toContain('12 hexadecimal digits')
  })

  it('requires the name, the type and the address of a new device', async () => {
    const wrapper = mount(DeviceForm)
    for (const id of ['#name', '#type', '#ip']) {
      expect(wrapper.find(id).attributes('required')).toBeDefined()
    }
    expect(wrapper.find('#mac').attributes('required')).toBeUndefined()

    await wrapper.find('#name').setValue('New')
    await wrapper.find('#type').setValue('Smart Plug')
    await wrapper.find('#ip').setValue('192.0.2.30')

    expect(valid(wrapper)).toBe(true)
    expect(await submit(wrapper)).toEqual({ name: 'New', type: 'Smart Plug', ip: '192.0.2.30' })
  })
})
