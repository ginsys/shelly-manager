import { expect, test, type Page } from '@playwright/test'

// The Wi-Fi agents card on the Admin page with the API mocked, so no device is contacted and nothing is
// written. It holds a pending, an approved and a keyless (legacy) agent, as the manager lists them, and a
// mock of the approve route that moves the pending agent to approved.

const now = new Date().toISOString()
const envelope = (data: unknown) => ({ success: true, data, timestamp: now })

const approved = {
  id: 'keyed-3f9a1c2b', name: 'garage-gateway', status: 'online', version: '0.9.2',
  capabilities: ['wifi', 'restart'], lastSeen: now, enrolmentState: 'approved',
  fingerprint: '3f9a-1c2b-7d8e-4f60-a1b2-c3d4-e5f6-0718',
}
const legacy = {
  id: 'office-pi', name: 'office-pi', status: 'online', version: '0.8.0',
  capabilities: ['wifi'], lastSeen: now, enrolmentState: 'legacy',
}
const pending = {
  id: 'keyed-9c01d7e2', name: 'workshop-pi', status: 'pending', version: '0.9.2',
  capabilities: ['wifi'], lastSeen: now, enrolmentState: 'pending',
  fingerprint: '9c01-d7e2-b4a6-5f38-c0d1-e2f3-a4b5-c6d7',
}

async function mockAgents(page: Page) {
  const agents = [approved, legacy, { ...pending }]
  // Registered first, so the routes below win: the other cards of the Admin page never reach a server.
  await page.route('**/api/v1/**', route => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify(envelope({})),
  }))
  await page.route('**/api/v1/provisioning/agents', route => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify(envelope({ agents, count: agents.length })),
  }))
  await page.route('**/api/v1/provisioner/agents/*/approve', route => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/').at(-2) ?? '')
    const row = agents.find(a => a.id === id)
    if (row) Object.assign(row, { enrolmentState: 'approved', status: 'approved' })
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify(envelope({ id })) })
  })
}

test.describe('mocked Wi-Fi agents card', () => {
  test.beforeEach(async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 })
    await mockAgents(page)
  })

  test('shows the state and fingerprint of each agent, and the pending one first', async ({ page }) => {
    await page.goto('/provisioning/agents')
    await expect(page).toHaveURL(/\/admin#wifi-agents$/)
    await expect(page.getByRole('heading', { level: 2, name: 'Wi-Fi agents' })).toBeInViewport()
    const pendingSection = page.getByTestId('pending-agents')
    await expect(pendingSection).toContainText('workshop-pi')
    await expect(pendingSection).toContainText(pending.fingerprint)
    await expect(page.getByText(approved.fingerprint)).toBeVisible()
    // The whole Admin page with the real card, its own headings included: no level is skipped.
    const levels = await page.locator('main h1, main h2, main h3, main h4, main h5, main h6')
      .evaluateAll(headings => headings.map(h => Number(h.tagName[1])))
    expect(levels).toContain(3)
    levels.slice(1).forEach((level, i) => expect(level - levels[i], `headings ${levels}`).toBeLessThanOrEqual(1))
    await page.getByTestId('wifi-agents-card').screenshot({
      path: '../docs/frontend/images/provisioning-agents-enrolment.png',
    })
  })

  // ginsys/shelly-manager#1208: a long name wraps, and the table stays inside the card.
  test('the card fits at 1280 px with a long agent name and a full fingerprint', async ({ page }) => {
    // No space or hyphen: only the card's own rule can break it.
    const long = 'raspberrypiontheshelfinthebackoftheworkshop'.repeat(4)
    await page.route('**/api/v1/provisioning/agents', route => route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify(envelope({ agents: [{ ...pending, name: long }, { ...approved, name: long }] })),
    }))
    await page.goto('/admin')
    await expect(page.getByTestId('pending-agents')).toContainText(pending.fingerprint)
    const card = page.getByTestId('wifi-agents-card')
    const edge = (await card.boundingBox())!
    for (const table of await card.locator('table').all()) {
      const box = (await table.boundingBox())!
      expect(box.x + box.width, 'table, right edge').toBeLessThanOrEqual(edge.x + edge.width + 1)
      const scrolled = await table.evaluate((t) => {
        for (let el = t.parentElement; el; el = el.parentElement) {
          if (el.scrollWidth > el.clientWidth + 1) return el.className || el.tagName
        }
        return ''
      })
      expect(scrolled, 'a frame around the table that must be scrolled').toBe('')
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth), 'page width').toBeLessThanOrEqual(1280)
  })

  test('approving the pending agent moves it out of the waiting list', async ({ page }) => {
    await page.goto('/provisioning/agents')
    await page.getByTestId(`approve-${pending.id}`).click()
    await expect(page.getByTestId('pending-agents')).toHaveCount(0)
    // The mock stores `approved` in both fields, as the manager does; the page says it once, in State.
    const cells = page.getByRole('row', { name: /workshop-pi/ }).getByRole('cell')
    await expect(cells.nth(1)).toHaveText('approved')
    await expect(cells.nth(3)).toHaveText('—')
  })
})
