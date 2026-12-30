import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import RouterCard from '../RouterCard.vue'
import api from '@/api/client'

vi.mock('@/api/client', () => ({ default: { get: vi.fn() } }))

const get = vi.mocked(api.get)

async function press(answer: () => Promise<unknown>) {
  get.mockImplementation(answer as typeof api.get)
  const card = mount(RouterCard)
  await card.get('[data-testid="router-test"]').trigger('click')
  await flushPromises()
  return card.get('[data-testid="router-result"]')
}

const result = (name: string) => () => Promise.resolve({ data: { success: true, data: { result: name } } })

describe('RouterCard', () => {
  // Braces: Vitest would run a returned mock as a clean-up.
  beforeEach(() => {
    get.mockReset()
  })

  it('asks nothing until Test is pressed', () => {
    mount(RouterCard)
    expect(get).not.toHaveBeenCalled()
  })

  it.each([
    ['not_configured', 'Not set up. The server has no router in its settings.'],
    ['no_answer', 'The router does not answer.'],
    ['certificate', "The router's certificate does not check out."],
    ['key_refused', 'The router refuses the key.'],
    ['no_right', 'The key may not read the Kea reservations.'],
    ['no_network', 'The router has no Kea network with the set address.'],
    ['range_outside', 'The address range does not lie within the network.'],
    ['pool_overlap', 'The address range meets an address pool of the router.'],
    ['unreadable', "The router's answer cannot be read."],
    ['ok', "The router answers, the key may read, and the range is free of the router's pools."],
  ])('says in words what %s means', async (name, words) => {
    expect((await press(result(name))).text()).toBe(words)
    expect(get).toHaveBeenCalledWith('/dhcp/router/test')
  })

  it('says that the test failed when the server does not answer', async () => {
    const shown = await press(() => Promise.reject(new Error('Network Error')))
    expect(shown.text()).toBe('The test could not run: Network Error')
  })
})

describe('a router is optional', () => {
  it('is said on its card', () => {
    expect(mount(RouterCard).text()).toContain('Optional, and only for OPNsense: everything else works without a router.')
  })
})
