import { readFile } from 'node:fs/promises'
import { test, expect } from '@playwright/test'

// A person makes the devices file, reads one back in and replaces a record. The API is mocked, and the devices
// are made up.

const at = '2026-01-01T00:00:00Z'
const checked = {
  new_devices: ['Kitchen plug (AABBCC000001)'], new_templates: [],
  different: [{ kind: 'device', name: 'Hall plug', key: 'AABBCC000002', fields: ['description'], replaced: false }],
  same_devices: 2, same_templates: 1, followers: [], send_again: [],
  need_password: ['device Kitchen plug (AABBCC000001): wifi.password'], unreadable_templates: []
}

test('makes a file, checks one, replaces a device and imports', async ({ page }) => {
  const sent: { path: string; body: any }[] = []
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname.replace('/api/v1', '')
    if (path === '/devices-file') {
      sent.push({ path, body: request.postDataJSON() })
      return route.fulfill({
        body: 'format: made up\n',
        headers: { 'content-type': 'application/yaml', 'content-disposition': 'attachment; filename="devices.yaml"' }
      })
    }
    let data: unknown = {}
    if (path === '/devices-file/check' || path === '/devices-file/import') {
      const body = request.postDataJSON()
      sent.push({ path, body })
      const replaced = body.replace_devices.includes('AABBCC000002')
      data = { ...checked, different: [{ ...checked.different[0], replaced }] }
    } else if (path === '/export/history') {
      data = { history: [] }
    } else if (path === '/export/backups') {
      data = { backups: [] }
    }
    await route.fulfill({ json: { success: true, data, timestamp: at } })
  })

  await page.goto('/export/backup')
  const part = page.getByTestId('devices-file')

  const download = page.waitForEvent('download')
  await part.getByRole('button', { name: 'Download file' }).click()
  const file = await download
  expect(file.suggestedFilename()).toBe('devices.yaml')
  expect(await readFile(await file.path(), 'utf8')).toBe('format: made up\n')

  const chooser = page.waitForEvent('filechooser')
  await part.getByRole('button', { name: 'Choose a file to import' }).click()
  await (await chooser).setFiles({ name: 'house.yaml', mimeType: 'application/yaml', buffer: Buffer.from('made up') })
  await expect(part.getByRole('button', { name: 'Import 1 new device', exact: true })).toBeVisible()

  await part.getByLabel('Replace').check()
  await part.getByRole('button', { name: 'Import 1 new device and replace 1 device' }).click()

  await expect(part.getByText('Imported 2 devices. Nothing was sent to a device.')).toBeVisible()
  await expect(part.getByRole('link', { name: 'Show devices' })).toBeVisible()
  expect(sent.map((s) => s.path)).toEqual([
    '/devices-file', '/devices-file/check', '/devices-file/check', '/devices-file/import'
  ])
  expect(sent[3].body).toEqual({ file: 'made up', replace_devices: ['AABBCC000002'], replace_templates: [] })
})
