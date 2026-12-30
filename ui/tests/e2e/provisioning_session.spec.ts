import { test, expect } from '@playwright/test'

// The page starts a session from a template, shows its devices and stops it, with no password field. The API is
// mocked.

const at = '2026-01-01T00:00:00Z'
const template = {
  id: 7, name: 'all', scope: 'global', base_template: true, config: { wifi: { ssid: 'HomeNet' } },
  created_at: at, updated_at: at
}
const running = {
  id: 1, templateName: 'all', wifiName: 'HomeNet', loginSet: false, running: true, startedAt: at, warnings: [],
  devices: [{ id: 1, network: 'shelly1-AABBCC', model: 'SHSW-1', state: 'done' }]
}

test('starts a session, shows its devices and stops it', async ({ page }) => {
  let session: unknown = null
  let started: unknown
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    let data: unknown = {}
    if (path.endsWith('/provisioning/session') && request.method() === 'POST') {
      started = request.postDataJSON()
      session = running
      data = { session }
    } else if (path.endsWith('/provisioning/session/stop')) {
      session = { ...running, running: false, endedAt: at, endReason: 'Stopped' }
      data = { session }
    } else if (path.endsWith('/provisioning/session')) {
      data = { session }
    } else if (path.endsWith('/config/templates/new')) {
      data = { templates: [template] }
    } else if (path.endsWith('/provisioning/tasks')) {
      data = { tasks: [] }
    } else if (path.endsWith('/provisioning/agents')) {
      data = { agents: [] }
    }
    await route.fulfill({ json: { success: true, data, timestamp: at } })
  })

  await page.goto('/provisioning')
  await expect(page.getByText('Wi-Fi: HomeNet', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Start session' }).click()

  await expect(page.getByText('Waiting for it on your network', { exact: true })).toBeVisible()
  expect(started).toEqual({ templateId: 7, ask: false })
  await expect(page.locator('input[type="password"]')).toHaveCount(0)

  await page.getByRole('button', { name: 'Stop session' }).click()
  await expect(page.getByText(/Last session ended .*: Stopped\./)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Start session' })).toBeVisible()
})
