import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'

import WifiAgentsCard from '../WifiAgentsCard.vue'
import { noAdminKey, provisioningClosed, readAdminAuth } from '@/api/serverAuth'
import { useProvisioningStore } from '@/stores/provisioning'

// The card "Wi-Fi agents" on the Admin page (ginsys/shelly-manager#1208): where it stands, and when it asks the
// server for no agent. What it does with agents is in WifiAgentsCard.test.ts.

const route = { hash: '' }
vi.mock('vue-router', () => ({ useRoute: () => route }))
vi.mock('@/api/serverAuth', async () => {
  const { ref } = await import('vue')
  return { noAdminKey: ref(false), provisioningClosed: ref(false), readAdminAuth: vi.fn() }
})

const scroll = vi.fn()

beforeEach(() => {
  route.hash = ''
  noAdminKey.value = false
  provisioningClosed.value = false
  vi.mocked(readAdminAuth).mockReset().mockResolvedValue()
  scroll.mockReset()
  Element.prototype.scrollIntoView = scroll
})
afterEach(() => {
  delete (Element.prototype as Partial<Element>).scrollIntoView
})

async function show() {
  const wrapper = mount(WifiAgentsCard, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { provisioning: { agents: [], agentsLoading: false, agentsError: '' } } })],
    },
  })
  const store = useProvisioningStore()
  await flushPromises()
  return { wrapper, store }
}

describe('WifiAgentsCard', () => {
  it('is headed "Wi-Fi agents", says what an agent is, and reads the agents', async () => {
    const { wrapper, store } = await show()
    expect(wrapper.get('section').attributes('id')).toBe('wifi-agents')
    expect(wrapper.get('h2').text()).toBe('Wi-Fi agents')
    expect(wrapper.text()).toContain('A Wi-Fi agent sets up new devices near the computer it runs on.')
    expect(store.fetchAgents).toHaveBeenCalledTimes(1)
  })

  it('says that the Wi-Fi agent is switched off and asks for no agent', async () => {
    vi.mocked(readAdminAuth).mockImplementation(async () => {
      noAdminKey.value = true
      provisioningClosed.value = true
    })
    const { wrapper, store } = await show()
    expect(wrapper.get('h2').text()).toBe('Wi-Fi agents')
    expect(wrapper.get('[data-testid="agent-off"]').text()).toContain('The Wi-Fi agent is switched off on this server.')
    expect(store.fetchAgents).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="preapprove-form"]').exists()).toBe(false)
  })

  it('works without an admin key once the agent has its own port', async () => {
    noAdminKey.value = true
    const { wrapper, store } = await show()
    expect(store.fetchAgents).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="agent-off"]').exists()).toBe(false)
  })

  it('asks for no agent before the server has said which it is', async () => {
    vi.mocked(readAdminAuth).mockReturnValue(new Promise(() => {}))
    const { store } = await show()
    expect(store.fetchAgents).not.toHaveBeenCalled()
  })

  it('asks for no agent once the page was left before the server answered', async () => {
    let answer!: () => void
    vi.mocked(readAdminAuth).mockReturnValue(new Promise<void>((resolve) => (answer = resolve)))
    const { wrapper, store } = await show()
    wrapper.unmount()
    answer()
    await flushPromises()
    expect(store.fetchAgents).not.toHaveBeenCalled()
  })

  it('scrolls into view when the address names it, and else stays', async () => {
    await show()
    expect(scroll).not.toHaveBeenCalled()
    route.hash = '#wifi-agents'
    await show()
    expect(scroll).toHaveBeenCalledTimes(1)
  })
})
