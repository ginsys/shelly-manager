import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { h } from 'vue'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { id: 't-1' } }) }))

import ProvisioningTaskDetailPage from '../ProvisioningTaskDetailPage.vue'
import ProvisioningTasksPage from '../ProvisioningTasksPage.vue'

const RouterLinkStub = { props: ['to'], render(this: any) { return h('a', this.$slots.default?.()) } }
const notKnown = 'The Wi-Fi settings may have reached the device. Look for the device on your network first.'
const task = {
  id: 't-1', deviceId: '', deviceName: 'shelly1-AABBCC', taskType: 'provision_named_device', status: 'failed',
  config: {}, createdAt: '2026-11-19T10:00:00Z', updatedAt: '2026-11-19T10:01:00Z',
}

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
})
afterEach(() => {
  vi.restoreAllMocks()
})

async function mountWith(page: any, provisioning: Record<string, unknown>) {
  const wrapper = mount(page, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { provisioning } })],
      stubs: { 'router-link': RouterLinkStub },
    },
  })
  await flushPromises()
  return wrapper
}

const detail = (current: Record<string, unknown>) =>
  mountWith(ProvisioningTaskDetailPage, { currentTask: current, taskLoading: false, tasksLoading: false, taskError: '' })

describe('a new device setup on the task pages', () => {
  it('shows what the agent read from the device', async () => {
    const page = await detail({ ...task, device: { mac: 'A4:CF:12:AA:BB:CC', model: 'SHSW-1', generation: 1 } })
    const rows = page.get('dl').text()
    for (const text of ['Model', 'SHSW-1', 'Hardware address', 'A4:CF:12:AA:BB:CC', 'Generation']) {
      expect(rows).toContain(text)
    }
    expect(page.find('[data-testid="waiting-for-update"]').exists()).toBe(false)
  })

  it('shows no device rows before the agent read the device', async () => {
    const page = await detail({ ...task, status: 'pending' })
    expect(page.get('dl').text()).not.toContain('Hardware address')
  })

  it('says that the end of a setup is not known and where to look', async () => {
    const page = await detail({ ...task, result: { not_known: true, message: notKnown } })
    expect(page.get('.status-badge').text()).toBe('Not known')
    expect(page.text()).toContain(notKnown)
  })

  it('keeps a canceled setup "failed" when the late result says that the end is not known', async () => {
    const page = await detail({ ...task, error: 'canceled', result: { not_known: true, message: notKnown } })
    expect(page.get('.status-badge').text()).toBe('failed')
    expect(page.text()).toContain(notKnown)
  })

  it('says "Not known" in the list too, and "failed" for a known failure', async () => {
    const rows = [{ ...task, result: { not_known: true } }, { ...task, id: 't-2' }]
    const page = await mountWith(ProvisioningTasksPage, { tasks: rows, tasksLoading: false, tasksError: '' })
    expect(page.findAll('.status-badge').map((badge) => badge.text())).toEqual(['Not known', 'failed'])
  })

  it('says why a task waits when the agent needs an update', async () => {
    const page = await detail({ ...task, status: 'pending', waitingForAgentUpdate: true })
    expect(page.get('[data-testid="waiting-for-update"]').text()).toBe(
      'Waiting: the Wi-Fi agent needs an update before it can do this task.',
    )
  })
})
