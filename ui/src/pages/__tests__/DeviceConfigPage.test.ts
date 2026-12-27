import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory, RouterView } from 'vue-router'
import { AsTheApp, DeviceTabs, forgetReads } from './deviceTabs'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'

vi.mock('@/api/deviceConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/deviceConfig')>()
  return {
    ...actual,
    getStoredDeviceConfig: vi.fn(),
    getTypedReading: vi.fn(),
    readDeviceSettings: vi.fn(),
    getConfigHistory: vi.fn(),
  }
})

vi.mock('@/api/typedConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/typedConfig')>()
  return { ...actual, getConfigSchema: vi.fn() }
})

vi.mock('@/api/desiredRollback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/desiredRollback')>()
  return { ...actual, getDesiredHistory: vi.fn(), rollbackDesired: vi.fn() }
})

import { getStoredDeviceConfig, getTypedReading, readDeviceSettings, getConfigHistory } from '@/api/deviceConfig'
import { getConfigSchema } from '@/api/typedConfig'
import { getDesiredHistory } from '@/api/desiredRollback'

// ginsys/shelly-manager#1061: one section holds the last reading of the device.
const row = (over: Record<string, unknown> = {}) => ({
  id: 3,
  device_id: 7,
  template_id: null,
  config: { name: 'Porch', led_power_disable: false },
  last_synced: '2026-11-20T09:00:00Z',
  sync_status: 'synced',
  created_at: '2026-11-19T09:00:00Z',
  updated_at: '2026-11-20T09:30:00Z',
  ...over,
})

// The server's JSON has these keys in alphabetical order; the schema holds the form's order.
const typed = (over: Record<string, unknown> = {}) => ({
  configuration: {
    led: { power_indication: true },
    system: { device: { name: 'Porch' } },
    raw: { led_power_disable: false },
  },
  since_before: { changed: false },
  ...over,
})

const schema = {
  type: 'object',
  properties: {
    system: { type: 'object', title: 'System Settings' },
    led: { type: 'object', title: 'LED Configuration' },
  },
}

async function mountPage(stubView = false, root: typeof RouterView | typeof AsTheApp = RouterView) {
  const store = useDeviceConfigNewStore()
  // The page refreshes the desired-config store on mount; keep that offline.
  // A real refresh always ends with a comparison or with none; the settings table shows once it has.
  vi.spyOn(store, 'refresh').mockImplementation((async () => { store.comparison ??= null }) as never)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/devices/:id/config', component: DeviceTabs }],
  })
  router.push('/devices/7/config')
  await router.isReady()
  const stubs: Record<string, any> = { 'router-link': true, ConfigEditor: true }
  if (stubView) stubs.ConfigView = { props: ['config'], template: '<pre>{{ JSON.stringify(config) }}</pre>' }
  const wrapper = mount(root, { global: { plugins: [router], stubs } })
  await flushPromises()
  return { wrapper, router, store }
}

type Page = Awaited<ReturnType<typeof mountPage>>['wrapper']
const card = (wrapper: Page) => wrapper.get('[data-testid="reading-card"]')
const press = async (wrapper: Page) => {
  await wrapper.get('[data-testid="settings-read"]').trigger('click')
  await flushPromises()
}
const when = (iso: string) => new Date(iso).toLocaleString()

// The read state is shared by every mounted page, so no page of an earlier test may stay.
enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  forgetReads()
  vi.mocked(getStoredDeviceConfig).mockResolvedValue(row() as any)
  vi.mocked(getTypedReading).mockResolvedValue(typed() as any)
  vi.mocked(getConfigSchema).mockResolvedValue(schema as any)
  vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
  vi.mocked(getConfigHistory).mockResolvedValue([])
  vi.mocked(getDesiredHistory).mockResolvedValue([])
})

// Refresh reads the device too. That read is held, so that a test sees what Refresh itself fetched.
async function refresh(wrapper: Awaited<ReturnType<typeof mountPage>>['wrapper']) {
  vi.mocked(readDeviceSettings).mockReturnValueOnce(new Promise(() => {}))
  await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
  await flushPromises()
}

describe('DeviceConfigPage "On the device"', () => {
  it('has one section for what the device reported, and does not contact the device on load', async () => {
    const { wrapper } = await mountPage()

    expect(wrapper.text()).not.toContain('Live on device')
    expect(wrapper.text()).not.toContain('Last imported configuration')
    expect(wrapper.findAll('h2').filter((h) => h.text() === 'On the device')).toHaveLength(1)
    expect(card(wrapper).get('[data-testid="reading-time"]').text()).toContain(when('2026-11-20T09:00:00Z'))
    expect(readDeviceSettings).not.toHaveBeenCalled()
  })

  it('keeps what "Read again" read and shows it', async () => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValueOnce(null)
    const { wrapper } = await mountPage()
    expect(card(wrapper).get('[data-testid="reading-none"]').text()).toContain('Not read yet')
    vi.mocked(getConfigHistory).mockClear()

    await press(wrapper)

    expect(readDeviceSettings).toHaveBeenCalledWith('7')
    expect(wrapper.find('[data-testid="reading"]').exists()).toBe(true)
    expect(getConfigHistory).toHaveBeenCalledWith('7')
  })

  it('holds no second copy of the settings: the table above shows them', async () => {
    const { wrapper, store } = await mountPage()
    store.comparison = {
      read_at: '2026-11-20T09:00:00Z',
      differs: 1,
      lines: [{ path: 'system.device.name', state: 'differs', set: 'Porch', device: 'Yard' }],
    }
    await flushPromises()

    expect(card(wrapper).find('[data-testid="reading"] > .config-view').exists()).toBe(false)
    expect(wrapper.get('[data-path="system.device.name"] [data-cell="device"]').text()).toBe('Yard')
  })

  it('keeps the whole reading, in the device\'s own names, in a closed part', async () => {
    const { wrapper } = await mountPage()

    const all = card(wrapper).get('[data-testid="reading-all"]')
    expect(all.attributes('open')).toBeUndefined()
    expect(all.get('summary').text()).toBe('Everything the device reported, in its own names')
    expect(all.text()).toContain('led_power_disable')
  })

  it.each([
    ['nothing before it', null, 'There is nothing to compare this reading with.'],
    ['no change', { changed: false }, 'Nothing changed since the reading before.'],
    [
      'a change the list does not show',
      { changed: true },
      'Something changed that this list does not show. See everything the device reported below.',
    ],
  ])('says so for a reading with %s', async (_, since, text) => {
    vi.mocked(getTypedReading).mockResolvedValue(typed({ since_before: since }) as any)
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-since"]').text()).toContain(text)
  })

  it('names what changed since the reading before, and shows no secret', async () => {
    vi.mocked(getTypedReading).mockResolvedValue(
      typed({
        since_before: {
          changed: true,
          before_at: '2026-11-19T09:00:00Z',
          settings: [
            { path: 'led.power_indication', expected: false, actual: true },
            { path: 'wifi.password', expected: '********', actual: '********' },
          ],
        },
      }) as any,
    )
    const { wrapper } = await mountPage()

    const since = card(wrapper).get('[data-testid="reading-since"]')
    expect(since.text()).toContain(when('2026-11-19T09:00:00Z'))
    expect(since.text()).toContain(when('2026-11-20T09:00:00Z'))
    const lines = since.findAll('[data-testid="reading-change"]').map((l) => l.text().replace(/\s+/g, ' '))
    expect(lines).toEqual(['LED Configuration › Power indication: No → Yes', 'Wifi › Password: changed, not shown'])
    expect(since.text()).not.toContain('****')
  })

  it('does not show a stored edit as a reading', async () => {
    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row({ sync_status: 'pending' }) as any)
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-none"]').text()).toBe(
      'There is no reading to show: what is stored did not come from the device.',
    )
    expect(wrapper.find('[data-testid="reading"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-template-from-import"]').exists()).toBe(false)
    expect(getTypedReading).not.toHaveBeenCalled()
  })

  it('does not show what a save wrote between the two reads of the page', async () => {
    vi.mocked(getStoredDeviceConfig)
      .mockResolvedValueOnce(row() as any)
      .mockResolvedValue(row({ sync_status: 'pending', updated_at: '2026-11-21T09:00:00Z' }) as any)
    const { wrapper } = await mountPage()

    expect(wrapper.find('[data-testid="reading"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reading-none"]').exists()).toBe(true)
  })

  it('names a nested setting as the form does in the changes', async () => {
    vi.mocked(getConfigSchema).mockResolvedValue({
      type: 'object',
      properties: {
        wifi: {
          type: 'object',
          title: 'WiFi Settings',
          properties: { ssid: { type: 'string', title: 'Network Name (SSID)' } },
        },
        relay: {
          type: 'object',
          properties: {
            relays: { type: 'array', items: { type: 'object', properties: { id: { type: 'integer', title: 'Relay ID' } } } },
          },
        },
      },
    } as any)
    vi.mocked(getTypedReading).mockResolvedValue(
      typed({
        configuration: { wifi: { ssid: 'homenet' }, relay: { relays: [{ id: 0 }] } },
        since_before: {
          changed: true,
          settings: [{ path: 'wifi.ssid', expected: 'oldnet', actual: 'homenet' }],
        },
      }) as any,
    )
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-change"]').text()).toContain('WiFi Settings › Network Name (SSID):')
  })

  it.each(['the button', 'an apply'])(
    'shows what the read after %s answered when the stored row cannot be fetched',
    async (by) => {
      vi.mocked(getStoredDeviceConfig).mockResolvedValueOnce(null).mockRejectedValue(new Error('database is locked'))
      vi.mocked(readDeviceSettings).mockResolvedValue(row() as any)
      vi.spyOn(window, 'confirm').mockReturnValue(true)
      const { wrapper, store } = await mountPage()
      vi.spyOn(store, 'apply').mockResolvedValue({ success: true, applied_count: 1, failed_count: 0 } as never)
      store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
      await flushPromises()

      if (by === 'the button') await press(wrapper)
      else await wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
      await flushPromises()

      expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toBe('database is locked')
      expect(card(wrapper).get('[data-testid="reading-all"]').text()).toContain('led_power_disable')
    },
  )

  it('does not fall back on the answer of an earlier read when Refresh cannot fetch', async () => {
    vi.mocked(readDeviceSettings).mockResolvedValue(row() as any)
    const { wrapper } = await mountPage()
    await press(wrapper)

    // A save may have replaced the reading since the read answered.
    vi.mocked(getStoredDeviceConfig).mockRejectedValue(new Error('database is locked'))
    await refresh(wrapper)

    expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toBe('database is locked')
    expect(card(wrapper).find('[data-testid="reading-time"]').exists()).toBe(false)
  })

  it('shows the newest row it knows when the row keeps changing', async () => {
    let fetches = 0
    // The last fetch finds a restored row, which is no reading.
    vi.mocked(getStoredDeviceConfig).mockImplementation(async () => {
      const fetch = ++fetches
      return row({ updated_at: `2026-11-20T09:00:0${fetch}Z`, sync_status: fetch < 4 ? 'synced' : 'pending' }) as never
    })
    const { wrapper } = await mountPage()

    expect(card(wrapper).find('[data-testid="reading-time"]').exists()).toBe(false)
    expect(card(wrapper).find('[data-testid="create-template-from-import"]').exists()).toBe(false)
    expect(card(wrapper).get('[data-testid="reading-none"]').text()).toContain('did not come from the device')
    expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toContain('keep changing')
  })

  it('says when it is not known what changed since the reading before', async () => {
    vi.mocked(getTypedReading).mockResolvedValueOnce(typed({ since_before: undefined }) as any)
    const { wrapper } = await mountPage()
    expect(card(wrapper).get('[data-testid="reading-since"]').text()).toBe(
      'What changed since the reading before is not known.',
    )

    // Where the typed reading itself fails, its error says so already.
    vi.mocked(getTypedReading).mockRejectedValueOnce(new Error('database is locked'))
    await refresh(wrapper)
    expect(card(wrapper).find('[data-testid="reading-since"]').exists()).toBe(false)
  })

  it('names a removed list item by what it was', async () => {
    vi.mocked(getTypedReading).mockResolvedValue(
      typed({
        configuration: { relay: { relays: [{ id: 0, name: 'Lamp' }] } },
        since_before: {
          changed: true,
          settings: [{ path: 'relay.relays.1', expected: { id: 2, name: 'Pump' }, actual: null }],
        },
      }) as any,
    )
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-change"]').text()).toContain('Relay › Relays › Item 2: Pump:')
  })

  it('keeps a failed read of the device across Refresh', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    const { wrapper } = await mountPage()
    await press(wrapper)

    await wrapper.findAll('button').find((b) => b.text() === 'Read again')!.trigger('click')
    await flushPromises()

    expect(card(wrapper).get('[data-testid="reading-error"]').text()).toBe('Device not responding')
  })

  it('names a list item in a change as the form does', async () => {
    vi.mocked(getTypedReading).mockResolvedValue(
      typed({
        configuration: { relay: { relays: [{ id: 0, name: 'Lamp' }, { id: 1 }] } },
        since_before: {
          changed: true,
          settings: [
            { path: 'relay.relays.0.name', expected: 'Fan', actual: 'Lamp' },
            { path: 'relay.relays.1.auto_on', expected: 0, actual: 5 },
          ],
        },
      }) as any,
    )
    const { wrapper } = await mountPage()

    const lines = card(wrapper).findAll('[data-testid="reading-change"]').map((l) => l.text())
    expect(lines[0]).toContain('Relay › Relays › Item 0: Lamp › Name:')
    expect(lines[1]).toContain('Relay › Relays › Item 1 › Auto on:')
  })

  it('stops loading again when the stored row keeps changing', async () => {
    let writes = 0
    vi.mocked(getStoredDeviceConfig).mockImplementation(
      // Capped, so that a page that loads again without end still lets the test end.
      async () => row({ updated_at: `2026-11-20T09:00:${String(Math.min(writes++, 20)).padStart(2, '0')}Z` }) as never,
    )
    const { wrapper } = await mountPage()

    expect(writes).toBeLessThanOrEqual(4)
    expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toContain('keep changing')
  })

  it('keeps the last reading when a read fails, and says why', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    const { wrapper } = await mountPage()

    await press(wrapper)

    expect(card(wrapper).get('[data-testid="reading-error"]').text()).toBe('Device not responding')
    expect(wrapper.find('[data-testid="reading"]').exists()).toBe(true)
  })

  it('shows the reading in the device\'s own names when its typed form fails', async () => {
    vi.mocked(getTypedReading).mockRejectedValue(new Error('cannot convert'))
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toBe('cannot convert')
    expect(card(wrapper).get('[data-testid="reading-all"]').text()).toContain('led_power_disable')
  })

  it('shows a failed load of the reading, not an empty state', async () => {
    vi.mocked(getStoredDeviceConfig).mockRejectedValue(new Error('database is locked'))
    const { wrapper } = await mountPage()

    expect(card(wrapper).get('[data-testid="reading-load-error"]').text()).toBe('database is locked')
    expect(wrapper.find('[data-testid="reading-none"]').exists()).toBe(false)
  })

  it('fills nothing with an answer for the device that was on screen before', async () => {
    let answerSeven: (v: any) => void = () => {}
    vi.mocked(getStoredDeviceConfig).mockImplementation((id: any) =>
      id === '7' ? new Promise((resolve) => (answerSeven = resolve)) : Promise.resolve(null),
    )
    const { wrapper, router } = await mountPage()

    await router.push('/devices/8/config')
    await flushPromises()
    answerSeven(row())
    await flushPromises()

    expect(wrapper.find('[data-testid="reading"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reading-none"]').exists()).toBe(true)
  })
})

describe('DeviceConfigPage reading after an apply', () => {
  // Opens the page with a change to apply and confirms the apply.
  async function apply(result: () => Promise<unknown>, root?: typeof AsTheApp) {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const page = await mountPage(false, root)
    vi.spyOn(page.store, 'apply').mockImplementation(result as never)
    page.store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()
    await page.wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
    await flushPromises()
    return page
  }
  const note = (wrapper: Page) => wrapper.find('[data-testid="reading-stale"]')
  const applied = async () => ({ success: true, applied_count: 1, failed_count: 0 })
  const pending = () => {
    let settle: () => void = () => {}
    const promise = new Promise<void>((resolve) => (settle = resolve))
    return { promise, settle: () => settle() }
  }

  it('marks the old values while the apply and the read after it run', async () => {
    const applying = pending()
    const reading = pending()
    vi.mocked(readDeviceSettings).mockReturnValue(reading.promise)
    const { wrapper } = await apply(async () => {
      await applying.promise
      return applied()
    })

    expect(note(wrapper).text()).toBe('Read before the last send, reading again...')
    expect(readDeviceSettings).not.toHaveBeenCalled()

    applying.settle()
    await flushPromises()
    expect(readDeviceSettings).toHaveBeenCalledWith('7')
    expect(note(wrapper).exists()).toBe(true)

    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row({ last_synced: '2026-11-21T09:00:00Z' }) as any)
    reading.settle()
    await flushPromises()
    expect(note(wrapper).exists()).toBe(false)
    expect(card(wrapper).get('[data-testid="reading-time"]').text()).toContain(when('2026-11-21T09:00:00Z'))
  })

  it('reads again after an apply that failed, and says when that read fails too', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValue(new Error('Device not responding'))
    const { wrapper } = await apply(async () => {
      throw new Error('apply failed')
    })

    expect(note(wrapper).text()).toBe('Read before the last send. Reading it again failed: Device not responding')

    vi.mocked(readDeviceSettings).mockResolvedValue(undefined)
    await press(wrapper)
    expect(note(wrapper).exists()).toBe(false)
  })

  const applyButton = (wrapper: Page) => wrapper.findAll('button').find((b) => b.text() === 'Send to device')!

  it('offers no Apply while a read of the device runs, also after a look at another device', async () => {
    const manual = pending()
    vi.mocked(readDeviceSettings).mockReturnValue(manual.promise)
    const { wrapper, router, store } = await mountPage(false, AsTheApp)
    store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()
    await press(wrapper)
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()

    // A change of device empties the status, so the test says again that there is something to apply.
    const show = async (path: string) => {
      await router.push(path)
      await flushPromises()
      store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
      await flushPromises()
    }
    await show('/devices/8/config')
    expect(applyButton(wrapper).attributes('disabled')).toBeUndefined()
    await show('/devices/7/config')
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="settings-read"]').text()).toBe('Reading...')

    manual.settle()
    await flushPromises()
    expect(applyButton(wrapper).attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="settings-read"]').text()).toBe('Read again')
  })

  it('keeps the note until the reading is shown when Refresh overtakes its load', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { wrapper, store } = await mountPage()
    vi.spyOn(store, 'apply').mockImplementation(applied as never)
    store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await flushPromises()
    const rows: Array<(v: unknown) => void> = []
    vi.mocked(getStoredDeviceConfig).mockImplementation(() => new Promise((resolve) => rows.push(resolve)) as never)
    await applyButton(wrapper).trigger('click')
    await flushPromises()
    await refresh(wrapper)

    // In order: the refresh that follows an apply, the load after the read, the Refresh button. The load after
    // the read gets a row that needs no second request, so it ends at once, overtaken.
    expect(rows).toHaveLength(3)
    rows[0](null)
    rows[1](null)
    await flushPromises()
    expect(note(wrapper).exists()).toBe(true)

    vi.mocked(getStoredDeviceConfig).mockResolvedValue(row() as never)
    rows[2](row())
    await flushPromises()
    expect(note(wrapper).exists()).toBe(false)
  })

  it('drops an old read failure when the read after an apply succeeds', async () => {
    vi.mocked(readDeviceSettings).mockRejectedValueOnce(new Error('Device not responding'))
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { wrapper, store } = await mountPage()
    vi.spyOn(store, 'apply').mockImplementation(applied as never)
    store.status = { pending_changes: true, template_count: 1, has_overrides: false } as never
    await press(wrapper)
    expect(wrapper.find('[data-testid="reading-error"]').exists()).toBe(true)

    await wrapper.findAll('button').find((b) => b.text() === 'Send to device')!.trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="reading-error"]').exists()).toBe(false)
  })

  // Two reads of one device at once can store the older settings last.
  it('offers no second Apply until the read after the first one ends', async () => {
    const reading = pending()
    vi.mocked(readDeviceSettings).mockReturnValue(reading.promise)
    const { wrapper } = await apply(applied)
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()
    expect(applyButton(wrapper).attributes('title')).toBe('Off until the read of the device is done.')

    reading.settle()
    await flushPromises()
    expect(applyButton(wrapper).attributes('disabled')).toBeUndefined()
    expect(applyButton(wrapper).attributes('title')).toBeUndefined()
  })

  it('keeps the note with its device while the user looks at another one', async () => {
    const reading = pending()
    vi.mocked(readDeviceSettings).mockReturnValue(reading.promise)
    const { wrapper, router } = await apply(applied, AsTheApp)

    await router.push('/devices/8/config')
    await flushPromises()
    expect(note(wrapper).exists()).toBe(false)

    await router.push('/devices/7/config')
    await flushPromises()
    expect(note(wrapper).exists()).toBe(true)

    reading.settle()
    await flushPromises()
    expect(note(wrapper).exists()).toBe(false)
  })
})
