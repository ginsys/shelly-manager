import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import MainLayout from '../MainLayout.vue'
import api from '@/api/client'
import { setAdminKey } from '@/api/adminKey'
import { forgetAdminAuth } from '@/api/serverAuth'

vi.mock('@/api/client', () => ({ default: { get: vi.fn() } }))

// The global test setup replaces document.createElement('a') with a mock object, so router links
// would render nothing real. Restore the real one for this file.
const stubbedCreateElement = document.createElement
beforeAll(() => {
  document.createElement = Document.prototype.createElement.bind(document) as typeof document.createElement
})
afterAll(() => {
  document.createElement = stubbedCreateElement
})

const made = vi.fn()
const Page = { setup: made, template: '<div data-testid="the-page">page</div>' }

async function open(adminAuth: 'key' | 'none', path: string, provisioningOpen?: boolean) {
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { admin_auth: adminAuth, provisioning_open: provisioningOpen } },
  })
  const router = createRouter({
    history: createMemoryHistory(),
    // As in the app's own routes, the four provisioning pages carry the category.
    routes: [
      { path: '/provisioning/:rest(.*)*', component: Page, meta: { category: 'provisioning' } },
      { path: '/:any(.*)*', component: Page },
    ],
  })
  await router.push(path)
  await router.isReady()
  const w = mount(MainLayout, { global: { plugins: [router] } })
  await flushPromises()
  return w
}

const byId = (w: Awaited<ReturnType<typeof open>>, id: string) => w.find(`[data-testid="${id}"]`)

describe('MainLayout and the admin key', () => {
  beforeEach(() => {
    forgetAdminAuth()
    setAdminKey('remembered')
    made.mockClear()
  })

  it('offers the key buttons on a server with a key', async () => {
    const w = await open('key', '/provisioning/agents')
    expect(byId(w, 'admin-key-btn').exists()).toBe(true)
    expect(byId(w, 'admin-key-forget-btn').exists()).toBe(true)
    expect(byId(w, 'the-page').exists()).toBe(true)
    expect(byId(w, 'agent-off').exists()).toBe(false)
  })

  it('offers no key button on a server without a key', async () => {
    const w = await open('none', '/devices')
    expect(byId(w, 'admin-key-btn').exists()).toBe(false)
    expect(byId(w, 'admin-key-forget-btn').exists()).toBe(false)
    expect(byId(w, 'the-page').exists()).toBe(true)
  })

  it.each(['/provisioning', '/provisioning/tasks', '/provisioning/tasks/a1', '/provisioning/agents'])(
    'shows on %s only that the Wi-Fi agent is switched off',
    async (path) => {
      const w = await open('none', path, false)
      expect(byId(w, 'the-page').exists()).toBe(false)
      expect(byId(w, 'agent-off').text()).toBe(
        'The Wi-Fi agent is switched off on this server. It runs without an admin key (security.admin_auth: none). ' +
          'To provision devices, set a port for the agent (server.agent_port), an agent key ' +
          '(security.agent_api_key) and security.agent_enrolment: strict, or use an admin key instead ' +
          '(security.admin_auth: key and security.admin_api_key).',
      )
    },
  )

  it('opens the provisioning pages without an admin key once the agent has its own port', async () => {
    const w = await open('none', '/provisioning/agents', true)
    expect(byId(w, 'the-page').exists()).toBe(true)
    expect(byId(w, 'agent-off').exists()).toBe(false)
    // There is still no admin key to offer.
    expect(byId(w, 'admin-key-btn').exists()).toBe(false)
  })
})
