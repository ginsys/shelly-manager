import { describe, it, expect, beforeEach } from 'vitest'
import { createRouter, createWebHistory } from 'vue-router'
import { routes as appRoutes } from '@/router/routes'

// The real route table, the one `main.ts` builds the router from. Every page is lazy-loaded, and a
// navigation would load the whole page and its API modules, so each route gets one stub component.
// Paths, names and meta stay the table's own.
const stub = { template: '<div>page</div>' }
const routes = appRoutes.map(route => ({ ...route, component: stub }))

describe('Navigation Routes Configuration', () => {
  let router: any

  beforeEach(() => {
    router = createRouter({
      history: createWebHistory(),
      routes
    })
  })

  it('should have all required routes configured', () => {
    const routeNames = routes.map(r => r.name)

    // Main navigation routes
    expect(routeNames).toContain('devices')
    expect(routeNames).toContain('device-detail')
    expect(routeNames).toContain('template-common-settings')

    // Export routes
    expect(routeNames).not.toContain('export-schedules')
    expect(routeNames).toContain('export-backup')
    expect(routeNames).not.toContain('export-history')
    expect(routeNames).not.toContain('export-detail')

    // Import routes
    expect(routeNames).not.toContain('import-history')
    expect(routeNames).not.toContain('import-detail')

    // Other routes
    expect(routeNames).toContain('metrics')
    expect(routeNames).toContain('admin')
    expect(routeNames).toContain('not-found')
  })

  it('should have correct meta information for route categories', () => {
    const exportRoutes = routes.filter(r => r.meta?.category === 'export')
    const importRoutes = routes.filter(r => r.meta?.category === 'import')

    expect(exportRoutes).toHaveLength(1)
    expect(importRoutes).toHaveLength(0)

    // Check specific export routes
    const backupRoute = routes.find(r => r.name === 'export-backup')
    expect(backupRoute?.meta?.title).toBe('Backups')
  })

  // Test individual route navigation
  const testRoutes = [
    { path: '/', name: 'devices' },
    { path: '/export/backup', name: 'export-backup' },
    { path: '/dashboard', name: 'metrics' },
    { path: '/admin', name: 'admin' }
  ]

  testRoutes.forEach(({ path, name }) => {
    it(`should navigate to ${name} route correctly`, async () => {
      await router.push(path)
      expect(router.currentRoute.value.name).toBe(name)
      expect(router.currentRoute.value.path).toBe(path)
    })
  })

  it('should handle parameterized routes correctly', async () => {
    await router.push('/devices/7')
    expect(router.currentRoute.value.name).toBe('device-detail')
    expect(router.currentRoute.value.params.id).toBe('7')

    // A device id is a number: other text names no page.
    await router.push('/devices/shelly-plus-1-abc123')
    expect(router.currentRoute.value.name).toBe('not-found')
  })

  it.each([
    '/export/gitops',
    '/export/history',
    '/export/123e4567-e89b-42d3-a456-426614174000',
    '/import/history',
    '/import/223e4567-e89b-42d3-a456-426614174001',
    '/plugins',
  ])('leads the old address %s to the backups page', async (from) => {
    await router.push(from)
    expect(router.currentRoute.value.fullPath).toBe('/export/backup')
    expect(router.currentRoute.value.name).toBe('export-backup')
  })

  // One page per device, with its tab in the address. The addresses of the pages it replaced land on the tab
  // that holds what they showed, and not on the device list that the not-found route shows.
  it.each([
    ['/devices/7', '/devices/7', undefined],
    ['/devices/7/settings', '/devices/7/settings', 'settings'],
    ['/devices/7/history', '/devices/7/history', 'history'],
    ['/devices/7/config', '/devices/7/settings', 'settings'],
    ['/devices/7/config#history-card', '/devices/7/history', 'history'],
    ['/devices/7/config/history', '/devices/7/history', 'history'],
  ])('opens the device page for %s', async (from, to, tab) => {
    await router.push(from)
    expect(router.currentRoute.value.fullPath).toBe(to)
    expect(router.currentRoute.value.name).toBe('device-detail')
    expect(router.currentRoute.value.params.tab || undefined).toBe(tab)
  })

  it('should handle 404 routes correctly', async () => {
    await router.push('/non-existent-route')
    expect(router.currentRoute.value.name).toBe('not-found')
  })

  it('should have correct path patterns', () => {
    const pathPatterns = routes.map(r => r.path)

    // Verify path patterns are correct
    expect(pathPatterns).toContain('/')
    expect(pathPatterns).toContain('/devices/:id([0-9]+)/:tab(settings|history)?')
    expect(pathPatterns).not.toContain('/export/schedules')
    expect(pathPatterns).toContain('/export/backup')
    expect(pathPatterns).toContain('/export/gitops')
    expect(pathPatterns).toContain('/export/history')
    expect(pathPatterns).toContain('/export/:id')
    expect(pathPatterns).toContain('/import/history')
    expect(pathPatterns).toContain('/import/:id')
    expect(pathPatterns).toContain('/plugins')
    expect(pathPatterns).toContain('/dashboard')
    expect(pathPatterns).toContain('/admin')
    expect(pathPatterns).toContain('/:pathMatch(.*)*')
  })

  it('should categorize routes correctly for navigation menu', () => {
    const mainRoutes = ['devices', 'metrics', 'admin']
    const exportRoutes = ['export-backup']
    const detailRoutes = ['device-detail']

    mainRoutes.forEach(name => {
      const route = routes.find(r => r.name === name)
      expect(route).toBeDefined()
    })

    exportRoutes.forEach(name => {
      const route = routes.find(r => r.name === name)
      expect(route?.meta?.category).toBe('export')
    })

    detailRoutes.forEach(name => {
      const route = routes.find(r => r.name === name)
      expect(route?.path).toContain(':id')
    })
  })
})
