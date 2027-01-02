import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import api from '@/api/client'
import PasswordsToEnter from '../PasswordsToEnter.vue'

vi.mock('@/api/client', () => ({ default: { get: vi.fn() } }))
const get = vi.mocked(api.get)

const answer = (places: unknown) => ({ data: { success: true, data: { places } } }) as never

// A span: the test setup replaces every <a> element with a fake one.
const Link = defineComponent({
  props: { to: { type: String, required: true } },
  setup: (props, { slots }) => () => h('span', { 'data-to': props.to }, slots.default?.())
})

async function notice() {
  const wrapper = mount(PasswordsToEnter, { global: { stubs: { RouterLink: Link } } })
  await flushPromises()
  return wrapper
}

const lines = [
  { kind: 'device_login', id: 7, name: 'Kitchen plug', missing: ['login password'] },
  { kind: 'device_settings', id: 7, name: 'Kitchen plug', missing: ['Wi-Fi password', 'MQTT user name'] },
  { kind: 'template', id: 3, name: 'Plug default', missing: ['Wi-Fi password'] },
  { kind: 'channel', id: 2, name: 'Ops', missing: ['address', 'signing secret'] }
]

describe('PasswordsToEnter', () => {
  beforeEach(() => get.mockReset())

  it('names each place with a link to the page where it is typed', async () => {
    get.mockResolvedValue(answer(lines))

    const wrapper = await notice()

    expect(get).toHaveBeenCalledWith('/passwords-to-enter')
    expect(wrapper.text()).toContain('Passwords to enter again')
    expect(wrapper.text()).toContain('These are not saved here. Type each one again.')
    expect(wrapper.findAll('[data-to]').map((l) => [l.text(), l.attributes('data-to')])).toEqual([
      ['Device Kitchen plug: login password', '/devices/7?login'],
      ['Device Kitchen plug: Wi-Fi password, MQTT user name', '/devices/7/settings'],
      ['Template Plug default: Wi-Fi password', '/templates/3'],
      ['Channel Ops: address, signing secret', '/notifications/channels/2']
    ])
  })

  it('shows the first five of many, and the rest after a press', async () => {
    get.mockResolvedValue(answer(Array.from({ length: 8 }, (_, n) => ({ ...lines[0], id: n + 1 }))))
    const wrapper = await notice()
    expect(wrapper.findAll('li')).toHaveLength(5)

    await wrapper.get('button').trigger('click')

    expect(wrapper.findAll('li')).toHaveLength(8)
  })

  it.each([
    ['an answer', () => Promise.resolve(answer([])), () => Promise.reject(new Error('500')), 'could not be loaded'],
    ['a failure', () => Promise.reject(new Error('500')), () => Promise.resolve(answer([lines[0]])), 'Kitchen plug']
  ])('drops %s of an older read that ends after a newer one', async (_, older, newer, shown) => {
    let release = () => {}
    const held = new Promise<void>((resolve) => { release = resolve })
    get.mockImplementationOnce(() => held.then(older)).mockImplementationOnce(newer)
    const wrapper = await notice()

    void (wrapper.vm as unknown as { read: () => Promise<void> }).read()
    await flushPromises()
    release()
    await flushPromises()

    expect(wrapper.text()).toContain(shown)
  })

  it('says in one line that passwords are stored readable, while the server says so', async () => {
    get.mockResolvedValue({ data: { success: true, data: { places: [], stored_readable: true } } } as never)

    const wrapper = await notice()

    expect(wrapper.text()).toBe('Passwords are stored readable: no encryption key is set.')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it('does not say it any more once a newer read fails', async () => {
    get.mockResolvedValueOnce({ data: { success: true, data: { places: [], stored_readable: true } } } as never)
    get.mockRejectedValueOnce(new Error('500'))
    const wrapper = await notice()

    await (wrapper.vm as unknown as { read: () => Promise<void> }).read()
    await flushPromises()

    expect(wrapper.text()).toContain('could not be loaded')
    expect(wrapper.text()).not.toContain('stored readable')
  })

  it('shows nothing when nothing is missing', async () => {
    get.mockResolvedValue(answer([]))

    const wrapper = await notice()

    expect(wrapper.text()).toBe('')
  })

  it.each([
    ['a refused request', () => get.mockRejectedValue(new Error('500'))],
    ['an answer without success', () => get.mockResolvedValue({ data: { success: false } } as never)],
    ['an answer without a list', () => get.mockResolvedValue(answer(undefined))]
  ])('says that it could not read after %s, and reads again on Try again', async (_, fail) => {
    fail()
    const wrapper = await notice()
    expect(wrapper.text()).toContain('The list of passwords to enter again could not be loaded.')

    get.mockResolvedValue(answer([]))
    await wrapper.get('button').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toBe('')
  })
})
