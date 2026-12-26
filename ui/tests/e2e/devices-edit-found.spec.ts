import { expect, test } from '@playwright/test'

// A device as a network search stores it: the MAC without separators and a type name that no list
// of the form holds (ginsys/shelly-manager#1025). The fixture gives the generation, so the server
// does not ask the address for it, and no device is contacted.
test('a device that a search found can be renamed', async ({ page, request }) => {
  const found = { name: 'Shelly-001025', ip: '192.0.2.25', mac: '68C63A001025', type: 'Smart Plug' }
  const created = await request.post('/api/v1/devices', {
    data: { ...found, settings: JSON.stringify({ gen: 1 }) },
  })
  expect(created.status()).toBe(201)
  const id = (await created.json()).data.id

  try {
    await page.goto('/')
    await page.getByTestId('device-row').filter({ hasText: found.mac }).getByTitle('Rename').click()
    await page.getByLabel('Device Name').fill('Plug in the hall')
    await page.getByRole('button', { name: 'Rename', exact: true }).click()

    await expect(page.getByRole('heading', { name: 'Rename Device' })).toBeHidden()
    await expect(page.getByTestId('device-row').filter({ hasText: found.mac })).toContainText('Plug in the hall')
    const stored = (await (await request.get(`/api/v1/devices/${id}`)).json()).data
    expect(stored).toMatchObject({ name: 'Plug in the hall', mac: found.mac, type: found.type, ip: found.ip })
  } finally {
    await request.delete(`/api/v1/devices/${id}`)
  }
})
