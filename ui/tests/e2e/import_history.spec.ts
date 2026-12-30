import { expect, test } from '@playwright/test'

const envelope = (data: unknown, meta?: unknown) => ({
  success: true,
  data,
  ...(meta ? { meta } : {}),
  timestamp: '2026-01-02T03:04:05Z',
})

test.describe('mocked import history', () => {
  test.beforeEach(async ({ page }) => {
    await page.route('**/api/v1/import/statistics*', route => route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify(envelope({ total: 1, success: 1, failure: 0, by_plugin: { backup: 1 } })),
    }))
    await page.route('**/api/v1/import/history*', route => route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify(envelope({
        history: [{
          id: 1,
          import_id: 'import-1',
          plugin_name: 'backup',
          format: 'sqlite',
          requested_by: 'api',
          success: true,
          records_imported: 0,
          records_skipped: 0,
          created_at: '2026-01-02T03:04:05Z',
        }],
      }, {
        pagination: { page: 1, page_size: 20, total_pages: 1, has_next: false, has_previous: false },
      })),
    }))
  })

  test('renders history', async ({ page }) => {
    await page.goto('/import/history')
    await expect(page.getByRole('heading', { name: 'Import History' })).toBeVisible()
    await expect(page.getByRole('cell', { name: 'import-1' })).toBeVisible()
  })
})
