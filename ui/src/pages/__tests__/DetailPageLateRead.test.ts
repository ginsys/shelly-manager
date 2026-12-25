import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { h, type Component } from 'vue'

vi.mock('@/api/notification', async (original) => ({
  ...(await original<typeof import('@/api/notification')>()),
  getChannel: vi.fn(),
  getChannels: vi.fn(),
  updateChannel: vi.fn(),
}))
vi.mock('@/api/provisioning', async (original) => ({
  ...(await original<typeof import('@/api/provisioning')>()),
  getTask: vi.fn(),
  getTasks: vi.fn(),
  cancelTask: vi.fn(),
}))

import NotificationChannelDetailPage from '../NotificationChannelDetailPage.vue'
import ProvisioningTaskDetailPage from '../ProvisioningTaskDetailPage.vue'
import { getChannel, getChannels, updateChannel } from '@/api/notification'
import { getTask, getTasks, cancelTask } from '@/api/provisioning'
import { useNotificationsStore } from '@/stores/notifications'
import { useProvisioningStore } from '@/stores/provisioning'

// ginsys/shelly-manager#1044: a detail page shows, and acts on, only the record of its own address,
// whatever order the reads answer in.

const at = '2026-11-01T00:00:00Z'

interface Kind {
  kind: string
  page: Component
  read: (id: string) => Promise<unknown>
  record: (id: string) => Record<string, unknown>
  name: (id: string) => string
  list: () => Promise<unknown>
  loadList: () => Promise<unknown>
  // What a person does on the page before an act, and the act itself.
  prepare: (page: VueWrapper) => Promise<void>
  act: (page: VueWrapper) => Promise<void>
  actedOn: () => unknown[]
}

const kinds: Kind[] = [
  {
    kind: 'notification channel',
    page: NotificationChannelDetailPage,
    read: getChannel,
    record: (id) => ({
      id, name: `Channel ${id}`, type: 'email', config: { recipients: ['ops@example.com'] },
      enabled: true, createdAt: at, updatedAt: at,
    }),
    name: (id) => `Channel ${id}`,
    list: getChannels,
    loadList: () => useNotificationsStore().fetchChannels(),
    prepare: async (page) => { await page.get('[data-testid="channel-edit"]').trigger('click') },
    act: async (page) => { await page.get('form.edit-form').trigger('submit') },
    actedOn: () => vi.mocked(updateChannel).mock.calls.map((call) => call[0]),
  },
  {
    kind: 'provisioning task',
    page: ProvisioningTaskDetailPage,
    read: getTask,
    record: (id) => ({
      id, deviceName: `plug-${id}`, taskType: 'provision', status: 'running', config: {},
      createdAt: at, updatedAt: at,
    }),
    name: (id) => `plug-${id}`,
    list: getTasks,
    loadList: () => useProvisioningStore().fetchTasks(),
    prepare: async () => {},
    act: async (page) => { await page.get('.danger-button').trigger('click') },
    actedOn: () => vi.mocked(cancelTask).mock.calls.map((call) => call[0]),
  },
]

// A read the test answers when it wants to.
interface Held {
  id: string
  answer: (value: unknown) => void
  fail: (error: Error) => void
}

function holdReads(read: unknown) {
  const held: Held[] = []
  vi.mocked(read as (id: string) => Promise<unknown>).mockImplementation(
    (id) => new Promise((answer, fail) => { held.push({ id, answer, fail }) }),
  )
  return held
}

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  vi.spyOn(window, 'confirm').mockReturnValue(true)
})
afterEach(() => {
  vi.restoreAllMocks()
})

describe.each(kinds)('$kind detail page: a read that answers late', (k) => {
  async function start() {
    const reads = holdReads(k.read)
    const lists = holdReads(k.list)
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { render: () => null } },
        { path: '/records/:id', component: k.page },
      ],
    })
    await router.push('/')
    const page = mount(RouterView, {
      global: { plugins: [router, createPinia()], stubs: { 'router-link': { render: () => h('a') } } },
    })
    // Opening another record goes over the list, so each address gets a page of its own.
    const open = async (id: string) => {
      await router.push('/')
      await router.push(`/records/${id}`)
      await flushPromises()
    }
    const answer = async (read: Held) => {
      read.answer(k.record(read.id))
      await flushPromises()
    }
    const fail = async (read: Held, message: string) => {
      read.fail(new Error(message))
      await flushPromises()
    }
    return { page, router, reads, lists, open, answer, fail }
  }

  it('shows and acts on its own record when the answer for the one left behind lands last', async () => {
    const { page, reads, open, answer } = await start()
    await open('1')
    await open('2')
    await answer(reads[1])
    await k.prepare(page)
    await answer(reads[0])

    expect(page.text()).toContain(k.name('2'))
    expect(page.text()).not.toContain(k.name('1'))
    await k.act(page)
    await flushPromises()
    expect(k.actedOn()).toEqual(['2'])
  })

  it('keeps loading when the answer for the record left behind lands first', async () => {
    const { page, reads, open, answer } = await start()
    await open('1')
    await open('2')
    await answer(reads[0])

    expect(page.text()).toContain('Loading...')
    expect(page.text()).not.toContain(k.name('1'))
    await answer(reads[1])
    expect(page.text()).toContain(k.name('2'))
  })

  it('shows no record held before when a list read lands during its own read', async () => {
    const { page, router, reads, lists, open, answer } = await start()
    await open('1')
    await answer(reads[0])
    await router.push('/')
    k.loadList()
    await open('2')
    lists[0].answer([])
    await flushPromises()

    expect(page.text()).toContain('Loading...')
    expect(page.text()).not.toContain(k.name('1'))
    expect(page.text()).not.toContain('not found')
  })

  it('shows no error of the read left behind', async () => {
    const { page, reads, open, answer, fail } = await start()
    await open('1')
    await open('2')
    await answer(reads[1])
    await fail(reads[0], 'the old read failed')

    expect(page.text()).not.toContain('the old read failed')
    expect(page.text()).toContain(k.name('2'))
  })

  it('shows no error of a list read', async () => {
    const { page, reads, lists, open, answer, fail } = await start()
    k.loadList()
    await open('2')
    await answer(reads[0])
    // As before this fix, the page waits for a running list read, as it does for its own acts.
    expect(page.text()).toContain('Loading...')
    expect(page.text()).not.toContain(k.name('2'))
    await fail(lists[0] as Held, 'the list read failed')

    expect(page.text()).not.toContain('the list read failed')
    expect(page.text()).toContain(k.name('2'))
  })

  it('shows the error of its own read and not the record held before', async () => {
    const { page, reads, open, answer, fail } = await start()
    await open('1')
    await answer(reads[0])
    await open('2')
    await fail(reads[1], 'the second read failed')

    expect(page.text()).toContain('the second read failed')
    expect(page.text()).not.toContain(k.name('1'))
  })
})

describe('provisioning task detail page: Refresh', () => {
  it('reads the same task again and shows the new state', async () => {
    const task = { id: '2', deviceName: 'plug-2', taskType: 'provision', config: {}, createdAt: at, updatedAt: at }
    const reads = holdReads(getTask)
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/records/:id', component: ProvisioningTaskDetailPage }],
    })
    await router.push('/records/2')
    const page = mount(RouterView, {
      global: { plugins: [router, createPinia()], stubs: { 'router-link': { render: () => h('a') } } },
    })
    await flushPromises()
    reads[0].answer({ ...task, status: 'running' })
    await flushPromises()

    await page.get('.secondary-button').trigger('click')
    expect(page.text()).toContain('Loading...')
    reads[1].answer({ ...task, status: 'completed' })
    await flushPromises()

    expect(page.get('.status-badge').text()).toBe('completed')
  })
})
