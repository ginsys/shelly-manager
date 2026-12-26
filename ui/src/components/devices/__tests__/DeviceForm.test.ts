import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import DeviceForm from '../DeviceForm.vue'

async function filled(mac?: string) {
  const wrapper = mount(DeviceForm)
  await wrapper.find('#name').setValue('New')
  await wrapper.find('#type').setValue('Smart Plug')
  await wrapper.find('#ip').setValue('192.0.2.30')
  if (mac !== undefined) await wrapper.find('#mac').setValue(mac)
  return wrapper
}

function valid(wrapper: Awaited<ReturnType<typeof filled>>): boolean {
  return (wrapper.find('form').element as HTMLFormElement).checkValidity()
}

async function submit(wrapper: Awaited<ReturnType<typeof filled>>) {
  await wrapper.find('form').trigger('submit')
  return wrapper.emitted('submit')?.[0]?.[0]
}

describe('DeviceForm', () => {
  it('asks for the name, type, address and MAC of a new device', () => {
    const wrapper = mount(DeviceForm)

    expect(wrapper.findAll('input').map((i) => i.attributes('id'))).toEqual(['name', 'type', 'ip', 'mac'])
    expect(wrapper.get('button[type="submit"]').text()).toBe('Create Device')
  })

  it('requires the name, the type and the address, and sends what was typed', async () => {
    const empty = mount(DeviceForm)
    for (const id of ['#name', '#type', '#ip']) {
      expect(empty.find(id).attributes('required')).toBeDefined()
    }
    expect(empty.find('#mac').attributes('required')).toBeUndefined()

    const wrapper = await filled()

    expect(valid(wrapper)).toBe(true)
    expect(await submit(wrapper)).toEqual({ name: 'New', type: 'Smart Plug', ip: '192.0.2.30' })
  })

  it.each(['68:C6:3A:00:10:26', '68-c6-3a-00-10-26', '68c6.3a00.1026', '68C63A001026', '68 C6 3A 00 10 26'])(
    'takes the typed MAC %s',
    async (mac) => {
      const wrapper = await filled(mac)

      expect(await submit(wrapper)).toMatchObject({ mac })
    }
  )

  it.each(['68:C6:3A', 'not a mac', '68C63A00102G'])('says why %s is not a MAC', async (mac) => {
    const wrapper = await filled(mac)

    expect(await submit(wrapper)).toBeUndefined()
    expect(wrapper.text()).toContain('12 hexadecimal digits')
  })
})
