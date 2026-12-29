import { describe, it, expect } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, useRoute } from 'vue-router'
import MainLayout from '../MainLayout.vue'
import { routes } from '@/router/routes'

// A page reads its address when it is set up, so another path needs another page: the browser's
// history can go from one device page to another without a reload.
async function openDevice7() {
  const opened: string[] = []
  const Page = defineComponent({
    setup() {
      opened.push(useRoute().params.id as string)
      return () => h('div')
    },
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id', component: Page }],
  })
  await router.push('/devices/7')
  mount(MainLayout, {
    global: { plugins: [router], stubs: { RouterLink: true, NavMenu: true, AppNotice: true } },
  })
  await flushPromises()
  return { router, opened }
}

// ginsys/shelly-manager#1169: the page area takes the whole window, but for the pages of one thing.
describe('MainLayout width', () => {
  it('keeps a detail or form page at reading width, breadcrumb with it, and no other page', async () => {
    const Page = defineComponent({ setup: () => () => h('div') })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: Page },
        { path: '/admin', name: 'admin', component: Page, meta: { narrow: true, title: 'Admin' } },
      ],
    })
    await router.push('/admin')
    const layout = mount(MainLayout, {
      global: { plugins: [router], stubs: { RouterLink: true, NavMenu: true, AppNotice: true } },
    })
    await flushPromises()
    const narrow = () => ['main', '.breadcrumb-container'].map((at) => layout.find(at).exists() && layout.find(at).classes('narrow'))

    expect(narrow()).toEqual([true, true])
    await router.push('/')
    await flushPromises()
    expect(layout.find('main').classes('narrow')).toBe(false)
  })

  it('marks the pages of one thing and the two forms, and no list', () => {
    expect(routes.filter((route) => route.meta?.narrow).map((route) => route.name)).toEqual([
      'device-detail', 'template-common-settings', 'template-detail', 'export-detail', 'import-detail',
      'admin', 'notification-channel-detail', 'provisioning-task-detail',
    ])
  })
})

describe('MainLayout page per path', () => {
  it('makes a new page for another device', async () => {
    const { router, opened } = await openDevice7()

    await router.push('/devices/8')
    await flushPromises()

    expect(opened).toEqual(['7', '8'])
  })

  it('keeps the page when only the hash or the query changes', async () => {
    const { router, opened } = await openDevice7()

    await router.push('/devices/7#history')
    await router.push('/devices/7?tab=1')
    await flushPromises()

    expect(opened).toEqual(['7'])
  })

  it('keeps a device page while only its tab changes, and makes one for another device', async () => {
    const opened: string[] = []
    const Page = defineComponent({
      setup() {
        opened.push(useRoute().params.id as string)
        return () => h('div')
      },
    })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/devices/:id/:tab(settings|history)?', component: Page, meta: { devicePage: true } }],
    })
    await router.push('/devices/7')
    mount(MainLayout, {
      global: { plugins: [router], stubs: { RouterLink: true, NavMenu: true, AppNotice: true } },
    })
    await router.push('/devices/7/settings')
    await router.push('/devices/7/history')
    await router.push('/devices/7')
    await flushPromises()
    expect(opened).toEqual(['7'])

    await router.push('/devices/8/settings')
    await flushPromises()
    expect(opened).toEqual(['7', '8'])
  })
})
