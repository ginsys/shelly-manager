import { describe, it, expect, beforeAll, afterAll, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import MainLayout from '../MainLayout.vue'
import { routes } from '@/router/routes'

// The global test setup replaces document.createElement('a') with a mock object, so router links
// would render nothing real. Restore the real one for this file.
const stubbedCreateElement = document.createElement
beforeAll(() => {
  document.createElement = Document.prototype.createElement.bind(document) as typeof document.createElement
})
afterAll(() => {
  document.createElement = stubbedCreateElement
})

const Page = { template: '<div />' }

async function mountAt(path: string, category?: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:rest(.*)*', component: Page, meta: category ? { category } : {} }],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(MainLayout, { global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

let wrapper: VueWrapper | null = null

// Every top-bar entry: the link or menu item, with the route it must lead to.
const topLevelLinks = ['/', '/templates', '/devices/differences', '/provisioning', '/export/backup', '/dashboard', '/admin']
const menus: Record<string, string[]> = {
  Notifications: ['/notifications/channels', '/notifications/rules', '/notifications/history'],
}

describe('MainLayout navigation', () => {
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('links every top-level page directly from the top bar', async () => {
    wrapper = await mountAt('/')
    const hrefs = wrapper.findAll('nav[data-testid="navigation"] > a.nav-link').map((a) => a.attributes('href'))
    expect(hrefs).toEqual(topLevelLinks)
  })

  it('has one menu per area, each leading to every page of that area', async () => {
    wrapper = await mountAt('/')
    const found: Record<string, string[]> = {}
    for (const menu of wrapper.findAll('.nav-dropdown')) {
      const label = menu.find('.dropdown-trigger').text()
      found[label] = menu.findAll('a.dropdown-item').map((a) => a.attributes('href')!)
    }
    expect(found).toEqual(menus)
  })

  // ginsys/shelly-manager#1207. The real route table, so that a page that loses its mark fails here.
  it.each(['/devices/differences', '/devices/differences/', '/Devices/Differences', '/drift/reports', '/drift/trends'])(
    'marks the Drift link, and no other, on %s',
    async (path) => {
      const router = createRouter({ history: createMemoryHistory(), routes })
      await router.push(path)
      await router.isReady()
      wrapper = mount(MainLayout, { global: { plugins: [router], stubs: { RouterView: true } } })
      await flushPromises()
      const links = wrapper.findAll('nav[data-testid="navigation"] > a.nav-link')
      const active = links.filter((a) => a.classes('active'))
      expect(active.map((a) => [a.text(), a.attributes('href'), a.attributes('aria-current')])).toEqual([
        // Current only on the page the link opens: the other pages are marked as its section.
        ['Drift', '/devices/differences', path.toLowerCase().startsWith('/devices/differences') ? 'page' : undefined],
      ])
      expect(wrapper.findAll('.dropdown-trigger.active')).toHaveLength(0)
    },
  )

  // ginsys/shelly-manager#1208. The real route table, so that a page that loses its mark fails here.
  it.each(['/provisioning', '/provisioning/tasks', '/provisioning/tasks/7'])(
    'marks the New devices link, and no other, on %s',
    async (path) => {
      const router = createRouter({ history: createMemoryHistory(), routes })
      await router.push(path)
      await router.isReady()
      wrapper = mount(MainLayout, { global: { plugins: [router], stubs: { RouterView: true } } })
      await flushPromises()
      const active = wrapper.findAll('nav[data-testid="navigation"] > a.nav-link').filter((a) => a.classes('active'))
      expect(active.map((a) => [a.text(), a.attributes('aria-current')])).toEqual([
        ['New devices', path === '/provisioning' ? 'page' : undefined],
      ])
      expect(wrapper.findAll('.dropdown-trigger.active')).toHaveLength(0)
    },
  )

  // ginsys/shelly-manager#1211.
  it('has one link for the backups, marked on their page', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/export/backup')
    await router.isReady()
    wrapper = mount(MainLayout, { global: { plugins: [router], stubs: { RouterView: true } } })
    await flushPromises()
    const active = wrapper.findAll('nav[data-testid="navigation"] > a.nav-link').filter((a) => a.classes('active'))
    expect(active.map((a) => [a.text(), a.attributes('aria-current')])).toEqual([['Backups', 'page']])
    const crumbs = wrapper.findAll('.breadcrumb-item').map((c) => c.text())
    expect(crumbs).toEqual([expect.stringContaining('Home'), 'Backups'])
  })

  // The old addresses, in the app's own route table.
  it.each([
    ['/provisioning', '/provisioning', 'new-devices'],
    ['/provisioning/agents', '/admin#wifi-agents', 'admin'],
    ['/provisioning/tasks', '/provisioning/tasks', 'provisioning-tasks'],
    ['/provisioning/tasks/a1', '/provisioning/tasks/a1', 'provisioning-task-detail'],
  ])('leads %s to %s', async (from, to, name) => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push(from)
    expect([router.currentRoute.value.fullPath, router.currentRoute.value.name]).toEqual([to, name])
  })

  it.each([
    ['Notifications', '/notifications/channels/42', 'notifications'],
  ])('highlights the %s menu on %s', async (label, path, category) => {
    wrapper = await mountAt(path, category)
    const active = wrapper.findAll('.dropdown-trigger.active').map((t) => t.text())
    expect(active).toEqual([label])
  })

  it('highlights Templates on a template detail page and no menu', async () => {
    wrapper = await mountAt('/templates/3', 'templates')
    const links = wrapper.findAll('nav[data-testid="navigation"] > a.nav-link')
    expect(links.filter((a) => a.classes('active')).map((a) => a.attributes('href'))).toEqual(['/templates'])
    expect(wrapper.findAll('.dropdown-trigger.active')).toHaveLength(0)
  })
})
