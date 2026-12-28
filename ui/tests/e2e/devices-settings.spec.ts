import { expect, test } from '@playwright/test'

// Runs against the built app, which has no template compiler: a component with a `template` text shows
// nothing here (ginsys/shelly-manager#1110). The list answer comes from `page.route`, so no device is
// contacted and nothing is written.

// The server of the built app passes these paths on to a backend: none may reach one. A route that a
// test adds later comes first.
test.beforeEach(async ({ page }) => {
  await page.route(/^https?:\/\/[^/]+\/(api|metrics|app-config\.js)(\/|\?|$)/, route => route.abort())
  await page.routeWebSocket(/.*/, () => {})
})

const envelope = (data: unknown) => ({ success: true, data, timestamp: '2026-11-18T20:00:00Z' })
const json = (data: unknown) => ({ contentType: 'application/json', body: JSON.stringify(envelope(data)) })

const device = (id: number, name: string, config_applied: boolean) => ({
  id,
  name,
  ip: `10.0.0.${id}`,
  mac: `AABBCC0000${id}`,
  type: 'SHSW-1',
  firmware: '1.0.0',
  status: 'online',
  last_seen: '2026-11-18T20:00:00Z',
  desired_config: '{"mqtt":{"enable":true}}',
  config_applied,
})

test('the devices page shows the sort arrow and filters what was not sent', async ({ page }) => {
  await page.route('**/api/v1/version', route => route.fulfill(json({})))
  await page.route(/\/api\/v1\/devices(\?[^/]*)?$/, route =>
    route.fulfill(json({ devices: [device(31, 'Kitchen', true), device(32, 'Garage', false)] })),
  )

  await page.goto('/')
  const names = page.getByTestId('device-link')
  await expect(names).toHaveText(['Kitchen', 'Garage'])

  const header = page.locator('th[data-column="name"]')
  await header.getByRole('button').focus()
  await page.keyboard.press('Enter')
  await expect(header).toHaveAttribute('aria-sort', 'ascending')
  await expect(header.locator('.sort')).toHaveText('▲')
  await expect(names).toHaveText(['Garage', 'Kitchen'])
  await page.keyboard.press('Space')
  await expect(header).toHaveAttribute('aria-sort', 'descending')
  await expect(header.locator('.sort')).toHaveText('▼')

  await expect(page.getByTestId('unsent-banner')).toContainText('1 device still needs its settings sent.')
  await page.getByTestId('unsent-toggle').press('Enter')
  await expect(names).toHaveText(['Garage'])
  await expect(page.getByTestId('unsent-toggle')).toBeFocused()
})

test('the dashboard says that a chart loads', async ({ page }) => {
  // The chart code never arrives, so the loading text stays.
  await page.route(/\/assets\/(LineChart|BarChart)-[^/]*\.js$/, () => {})

  await page.goto('/dashboard')

  await expect(page.getByText('Loading chart...').first()).toBeVisible()
})
