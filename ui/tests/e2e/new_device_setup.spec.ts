import { test, expect } from '@playwright/test'

// The page asks for one new device and never shows the Wi-Fi password again. The API is mocked.

const password = 'home-network-password'
const at = '2026-01-01T00:00:00Z'
const task = {
  id: 'task_1', deviceId: '', deviceName: 'shelly1-AABBCC', status: 'completed', taskType: 'provision_named_device',
  config: { device_ssid: 'shelly1-AABBCC', password: '********' },
  result: { message: 'Wi-Fi settings sent to the device. Not checked: whether it joined your network.' },
  createdAt: at, updatedAt: at
}

test('sets up one new device and reads what the agent reports', async ({ page }) => {
  let sent: unknown
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    let data: unknown = {}
    if (path.endsWith('/provisioning/tasks') && request.method() === 'POST') {
      sent = request.postDataJSON()
      data = { ...task, status: 'pending', result: undefined }
    } else if (path.endsWith('/provisioning/tasks/task_1')) {
      data = task
    } else if (path.endsWith('/provisioning/tasks')) {
      data = { tasks: [] }
    } else if (path.endsWith('/provisioning/agents')) {
      data = { agents: [] }
    }
    await route.fulfill({ json: { success: true, data, timestamp: at } })
  })

  await page.goto('/provisioning')
  await page.getByRole('button', { name: 'New device' }).click()
  await page.getByLabel("Device's network name").fill('shelly1-AABBCC')
  await page.getByLabel('Your Wi-Fi name').fill('HomeNet')
  const field = page.getByLabel('Your Wi-Fi password')
  await expect(field).toHaveAttribute('type', 'password')
  await field.fill(password)
  await page.getByRole('button', { name: 'Set up device' }).click()

  await expect(field).toHaveValue('')
  expect(sent).toEqual({ taskType: 'provision_named_device', deviceNetwork: 'shelly1-AABBCC', targetSsid: 'HomeNet', password })

  await page.getByRole('link', { name: 'See what the agent reports' }).click()
  await expect(page.getByText(task.result.message, { exact: true })).toBeVisible()
  await expect(page.getByText('shelly1-AABBCC', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: 'shelly1-AABBCC' })).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText(password)
})
