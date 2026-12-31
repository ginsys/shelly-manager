import { test, expect, type Page } from '@playwright/test'

// Everything about backups is on one page (ginsys/shelly-manager#1211). The API is mocked, and the
// backups are made up.

const at = '2026-01-01T00:00:00Z'
const made = (backup_id: string, name: string) => ({
  id: 1, backup_id, name, format: 'sqlite', device_count: 3, file_size: 4096, encrypted: false,
  success: true, created_at: at
})

async function fakeServer(page: Page) {
  const calls: string[] = []
  const backups = [made('b1', 'nightly')]
  let pending: unknown = null
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname.replace('/api/v1', '')
    const method = request.method()
    // What a call is about: the file of an upload, else the backup it names.
    if (method !== 'GET') {
      const about = path === '/import/backup-file'
        ? /name="file"; filename="([^"]+)"/.exec(request.postDataBuffer()?.toString() ?? '')?.[1]
        : path.startsWith('/import/') ? request.postDataJSON()?.backup_id : undefined
      calls.push([method, path, about].filter(Boolean).join(' '))
    }
    if (path === '/export/backup/b1/download') {
      return route.fulfill({
        body: 'made up',
        headers: { 'content-type': 'application/octet-stream', 'content-disposition': 'attachment; filename="nightly.sqlite"' }
      })
    }
    let data: unknown = {}
    if (path === '/version') {
      data = { database_provider_name: 'SQLite' }
    } else if (method === 'POST' && path === '/export/backup') {
      backups.push(made('b2', 'new one'))
      data = { backup_id: 'b2' }
    } else if (path === '/import/backup-file') {
      backups.push(made('b3', 'house'))
      data = { name: 'house' }
    } else if (path === '/import/restore-preview') {
      data = { backup_id: 'b1', name: 'nightly', valid: true, file_size: 4096, record_count: 3, created_at: at }
    } else if (path === '/import/restore') {
      if (method === 'POST') pending = { backup_id: 'b1', staged_at: at, sha256: 'x' }
      data = { applies: 'next_start', pending, last_result: null }
    } else if (method === 'DELETE') {
      backups.splice(backups.findIndex((b) => path.endsWith(`/${b.backup_id}`)), 1)
    } else if (path === '/export/backups') {
      data = { backups }
    } else if (path === '/export/history') {
      data = { history: [] }
    }
    await route.fulfill({ json: { success: true, data, timestamp: at } })
  })
  return calls
}

for (const address of [
  '/export/history', '/export/123e4567-e89b-42d3-a456-426614174000', '/import/history',
  '/import/223e4567-e89b-42d3-a456-426614174001', '/export/gitops', '/plugins'
]) {
  test(`the old address ${address} leads to Backups`, async ({ page }) => {
    await fakeServer(page)
    await page.goto(address)
    await expect(page).toHaveURL(/\/export\/backup$/)
    await expect(page.getByRole('heading', { level: 1, name: 'Backups' })).toBeVisible()
  })
}

test('makes, uploads and downloads a backup, stages a restore of it and deletes it', async ({ page }) => {
  const calls = await fakeServer(page)
  await page.goto('/')
  await page.getByTestId('navigation').getByRole('link', { name: 'Backups' }).click()
  await expect(page).toHaveURL(/\/export\/backup$/)

  await page.getByRole('button', { name: 'Make a backup' }).click()
  await expect(page.getByRole('row', { name: /new one/ })).toBeVisible()

  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('button', { name: 'Upload a backup file' }).click()
  await (await chooser).setFiles({ name: 'house.sqlite', mimeType: 'application/octet-stream', buffer: Buffer.from('made up') })
  await expect(page.getByRole('row', { name: /house/ })).toBeVisible()

  const row = page.getByRole('row', { name: /nightly/ })
  const download = page.waitForEvent('download')
  await row.getByTitle('Download backup').click()
  expect((await download).suggestedFilename()).toBe('nightly.sqlite')

  await row.getByTitle('Check this backup, then restore it').click()
  const window = page.locator('.restore-modal')
  await window.getByRole('button', { name: 'Check backup' }).click()
  await window.getByRole('button', { name: 'Stage restore' }).click()
  await expect(window.getByTestId('restore-staged')).toBeVisible()
  await window.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByTestId('restore-pending')).toBeVisible()

  await row.getByTitle('Delete backup').click()
  await page.locator('.danger-button').click()
  await expect(row).toHaveCount(0)

  expect(calls).toEqual([
    'POST /export/backup', 'POST /import/backup-file house.sqlite', 'POST /import/restore-preview b1',
    'POST /import/restore b1', 'DELETE /export/backup/b1'
  ])
})
