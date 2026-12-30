import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import BulkOperationsDialog from '../BulkOperationsDialog.vue'
import { bulkDriftDetectEnhanced, bulkDownload } from '@/api/bulk'
import { takeHandedOver } from '@/components/devices/handOver'

const push = vi.hoisted(() => vi.fn(() => Promise.resolve<unknown>(undefined)))
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

vi.mock('@/api/bulk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/bulk')>()
  return {
    ...actual,
    bulkDriftDetectEnhanced: vi.fn(),
    bulkDownload: vi.fn()
  }
})

const picked = [
  { id: 4, name: 'Kitchen', ip: '10.0.0.4' },
  { id: 9, name: 'Garage', ip: '10.0.0.9' }
]

const driftAnswer = {
  total: 2,
  in_sync: 2,
  drifted: 0,
  errors: 0,
  skipped: 0,
  results: [
    { device_id: 4, device_name: 'Kitchen', device_ip: '10.0.0.4', status: 'synced' },
    { device_id: 9, device_name: 'Garage', device_ip: '10.0.0.9', status: 'synced' }
  ]
}

function open(selectedDevices = picked) {
  return mount(BulkOperationsDialog, { props: { isOpen: true, selectedDevices } })
}

const byId = (w: ReturnType<typeof mount>, id: string) => w.find(`[data-testid="${id}"]`)

describe('BulkOperationsDialog', () => {
  let alertSpy: ReturnType<typeof vi.fn>

  beforeEach(() => {
    vi.clearAllMocks()
    // Module state outlives a component.
    takeHandedOver()
    alertSpy = vi.fn()
    vi.stubGlobal('alert', alertSpy)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders nothing while closed', () => {
    const wrapper = mount(BulkOperationsDialog, { props: { isOpen: false, selectedDevices: picked } })

    expect(wrapper.find('.modal').exists()).toBe(false)
  })

  it('lists the picked devices by name and address, above the operation choice', () => {
    const wrapper = open()

    const rows = wrapper.findAll('[data-testid="bulk-picked-device"]')
    expect(rows.map((r) => r.text())).toEqual([
      expect.stringContaining('Kitchen'),
      expect.stringContaining('Garage')
    ])
    expect(rows[0].text()).toContain('10.0.0.4')
    expect(wrapper.text()).toContain('2 device(s) selected')
  })

  // ginsys/shelly-manager#1112: the page of the settings that differ took the place of Drift Detection.
  it('offers four operations, and no Drift Detection', () => {
    const offered = open().findAll('[data-testid^="bulk-op-"]').map((card) => card.attributes('data-testid'))

    expect(offered).toEqual(['bulk-op-check', 'bulk-op-drift-enhanced', 'bulk-op-download', 'bulk-op-send'])
  })

  // ginsys/shelly-manager#1169: "Check now" needs no second step, and the page makes the call.
  it('asks the page to check exactly the picked devices, and closes', async () => {
    const wrapper = open()
    expect(byId(wrapper, 'bulk-op-check').text()).toContain(
      'Contact the selected devices, and compare them with what was sent to them. Nothing is changed on a device.'
    )

    await byId(wrapper, 'bulk-op-check').trigger('click')

    expect(wrapper.emitted('check')).toEqual([[[4, 9]]])
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect([bulkDriftDetectEnhanced, bulkDownload].map((call) => vi.mocked(call).mock.calls.length)).toEqual([0, 0])
  })

  it('calls the drift card, its form and its button by one name, and has no Bulk Import', async () => {
    const wrapper = open()
    expect(wrapper.text()).not.toContain('Bulk Import')
    expect(byId(wrapper, 'bulk-op-drift-enhanced').find('h3').text()).toBe('Add to Past checks')
    expect(byId(wrapper, 'bulk-op-drift-enhanced').text()).toContain('on the Past checks page')

    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')

    expect(wrapper.find('h3').text()).toBe('Add to Past checks')
    expect(byId(wrapper, 'bulk-submit').text()).toBe('Add to Past checks')
  })

  // ginsys/shelly-manager#1169: saved settings are sent from Settings that differ; no form for typed JSON.
  it('hands exactly the picked devices to Settings that differ, and calls nothing', async () => {
    const wrapper = open()

    await byId(wrapper, 'bulk-op-send').trigger('click')

    expect(takeHandedOver()).toEqual(picked)
    expect(push).toHaveBeenCalledWith({ name: 'device-differences' })
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect([bulkDriftDetectEnhanced, bulkDownload].map((call) => vi.mocked(call).mock.calls.length)).toEqual([0, 0])
  })

  it.each([
    ['is cancelled', () => Promise.resolve<unknown>(new Error('Navigation cancelled'))],
    ['fails to load', () => Promise.reject(new Error('Failed to fetch dynamically imported module'))],
  ])('keeps no devices for a later visit when the way to that page %s', async (_, arrive) => {
    push.mockImplementationOnce(arrive)
    const wrapper = open()

    await byId(wrapper, 'bulk-op-send').trigger('click')
    await flushPromises()

    expect(takeHandedOver()).toEqual([])
  })

  // A second press while the page still loads cancels the first way there, not its own.
  it('keeps the devices of a second press when the first way there is cancelled', async () => {
    let cancel = (_: unknown) => {}
    push.mockImplementationOnce(() => new Promise<unknown>((resolve) => (cancel = resolve)))
    const wrapper = open()

    await byId(wrapper, 'bulk-op-send').trigger('click')
    await byId(wrapper, 'bulk-op-send').trigger('click')
    cancel(new Error('Navigation cancelled'))
    await flushPromises()

    expect(takeHandedOver()).toEqual(picked)
  })

  it('asks the page to drop a device when its remove control is pressed', async () => {
    const wrapper = open()

    await wrapper.findAll('[data-testid="bulk-remove-device"]')[1].trigger('click')

    expect(wrapper.emitted('remove')).toEqual([[9]])
  })

  it('sends exactly the picked ids and the stop option', async () => {
    vi.mocked(bulkDriftDetectEnhanced).mockResolvedValue(driftAnswer as any)
    const wrapper = open()

    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-stop-on-error').setValue(true)
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    expect(bulkDriftDetectEnhanced).toHaveBeenCalledTimes(1)
    expect(bulkDriftDetectEnhanced).toHaveBeenCalledWith({
      device_ids: [4, 9],
      options: { stop_on_error: true }
    })
  })

  it('shows the results and tells the page it is complete', async () => {
    vi.mocked(bulkDriftDetectEnhanced).mockResolvedValue(driftAnswer as any)
    const wrapper = open()

    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    expect(byId(wrapper, 'bulk-results').exists()).toBe(true)
    expect(byId(wrapper, 'bulk-results').text()).toContain('Kitchen')
    expect(wrapper.emitted('complete')).toHaveLength(1)
  })

  it('shows a refused request as an error in the dialog and raises no browser alert', async () => {
    vi.mocked(bulkDriftDetectEnhanced).mockRejectedValue(new Error('device_ids is required'))
    const wrapper = open()

    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    expect(byId(wrapper, 'bulk-error').text()).toContain('device_ids is required')
    expect(alertSpy).not.toHaveBeenCalled()
    // Not stuck on "Processing...": the form is back and can be sent again.
    expect(wrapper.text()).not.toContain('Processing')
    expect(byId(wrapper, 'bulk-submit').exists()).toBe(true)
    expect(wrapper.emitted('complete')).toBeUndefined()
  })

  it('shows a request the server never answered as a timeout, naming the operation and the devices', async () => {
    // What axios throws when its time runs out with no response (ginsys/shelly-manager#752).
    const noAnswer = Object.assign(new Error('timeout of 35000ms exceeded'), {
      isAxiosError: true,
      code: 'ECONNABORTED'
    })
    vi.mocked(bulkDriftDetectEnhanced).mockRejectedValue(noAnswer)
    const wrapper = open()

    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    const shown = byId(wrapper, 'bulk-error').text()
    expect(shown).toContain('TIMEOUT')
    expect(shown).toContain('Add to Past checks')
    expect(shown).toContain('2 devices')
    expect(shown).not.toContain('UNKNOWN')
  })

  it('clears an earlier error when the request is sent again', async () => {
    vi.mocked(bulkDriftDetectEnhanced)
      .mockRejectedValueOnce(new Error('upstream failed'))
      .mockResolvedValueOnce(driftAnswer as any)
    const wrapper = open()
    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()
    expect(byId(wrapper, 'bulk-error').exists()).toBe(true)

    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    expect(byId(wrapper, 'bulk-error').exists()).toBe(false)
    expect(byId(wrapper, 'bulk-results').exists()).toBe(true)
  })

  it('starts nothing when no device is picked', async () => {
    const wrapper = open([])

    expect(byId(wrapper, 'bulk-empty').exists()).toBe(true)
    expect(byId(wrapper, 'bulk-op-check').attributes('disabled')).toBeDefined()
    expect(byId(wrapper, 'bulk-op-drift-enhanced').attributes('disabled')).toBeDefined()
    expect(byId(wrapper, 'bulk-op-download').attributes('disabled')).toBeDefined()
    expect(byId(wrapper, 'bulk-op-send').attributes('disabled')).toBeDefined()

    await byId(wrapper, 'bulk-op-check').trigger('click')
    expect(wrapper.emitted('check')).toBeUndefined()
  })

  it('sends nothing when the selection empties after the form was opened', async () => {
    const wrapper = open()
    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')

    await wrapper.setProps({ selectedDevices: [] })
    await byId(wrapper, 'bulk-submit').trigger('submit')
    await flushPromises()

    expect(bulkDriftDetectEnhanced).not.toHaveBeenCalled()
  })

  it('ignores the answer of a request sent before the dialog was closed and reopened', async () => {
    let answer!: (value: unknown) => void
    vi.mocked(bulkDriftDetectEnhanced).mockReturnValue(new Promise((resolve) => (answer = resolve)) as any)
    const wrapper = open([picked[0]])
    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    await byId(wrapper, 'bulk-submit').trigger('submit')

    await byId(wrapper, 'bulk-close').trigger('click')
    await wrapper.setProps({ selectedDevices: [picked[1]] })
    await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
    answer(driftAnswer)
    await flushPromises()

    expect(byId(wrapper, 'bulk-results').exists()).toBe(false)
    expect(byId(wrapper, 'bulk-submit').exists()).toBe(true)
    // The devices were contacted, so the page is still told to refresh its list.
    expect(wrapper.emitted('complete')).toHaveLength(1)
  })

  describe('while the page checks the selection', () => {
    const cards = [
      'bulk-op-check',
      'bulk-op-drift-enhanced',
      'bulk-op-download',
      'bulk-op-send'
    ]

    it('says how many devices it is checking and offers no operation yet', () => {
      const wrapper = mount(BulkOperationsDialog, {
        props: { isOpen: true, selectedDevices: picked, checking: true }
      })

      expect(byId(wrapper, 'bulk-checking').text()).toBe('Checking 2 devices...')
      for (const id of cards) {
        expect(byId(wrapper, id).attributes('disabled')).toBeDefined()
      }
    })

    it('shows no checking line and enables the operations once the check is over', () => {
      const wrapper = mount(BulkOperationsDialog, {
        props: { isOpen: true, selectedDevices: picked, checking: false }
      })

      expect(byId(wrapper, 'bulk-checking').exists()).toBe(false)
      for (const id of cards) {
        expect(byId(wrapper, id).attributes('disabled')).toBeUndefined()
      }
    })

    it('shows neither the checking line nor the removed line by default', () => {
      const wrapper = open()

      expect(byId(wrapper, 'bulk-checking').exists()).toBe(false)
      expect(byId(wrapper, 'bulk-removed').exists()).toBe(false)
    })

    it('says in one line how many selected devices were removed because they no longer exist', () => {
      const plural = mount(BulkOperationsDialog, {
        props: { isOpen: true, selectedDevices: picked, removedCount: 2 }
      })
      const singular = mount(BulkOperationsDialog, {
        props: { isOpen: true, selectedDevices: picked, removedCount: 1 }
      })

      expect(byId(plural, 'bulk-removed').text()).toBe('2 selected devices no longer exist and were removed')
      expect(byId(plural, 'bulk-removed').attributes('role')).toBe('status')
      expect(byId(singular, 'bulk-removed').text()).toBe('1 selected device no longer exists and was removed')
    })
  })

  describe('download configuration', () => {
    const readable = {
      device_id: 4,
      device_name: 'Kitchen',
      status: 'ok',
      config: { system: { device: { name: 'config-marker-xyz' } }, mqtt: { pass: '********' } }
    }
    const unreadable = {
      device_id: 9,
      device_name: 'Garage',
      status: 'error',
      error: 'no desired configuration is set for this device'
    }
    const answerOf = (devices: unknown[], filename: string | null = 'shelly-configs-20261120-002000.json') => ({
      blob: new Blob(['{}']),
      // null stands for a server that sent no Content-Disposition name
      filename: filename ?? undefined,
      file: { generated_at: '2026-11-20T00:20:00Z', devices }
    })

    let clicks: { download: string; href: string }[]
    const createUrl = vi.fn()
    const revokeUrl = vi.fn()

    // The shared test setup answers document.createElement('a') with a plain object whose click is its
    // own mock: use real elements and watch the click of the download anchor instead.
    const realCreateElement = Document.prototype.createElement.bind(document)

    beforeEach(() => {
      clicks = []
      vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) =>
        realCreateElement(tag, opts)) as any)
      createUrl.mockReturnValue('blob:fake')
      ;(URL as any).createObjectURL = createUrl
      ;(URL as any).revokeObjectURL = revokeUrl
      vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
        clicks.push({ download: this.download, href: this.href })
      })
    })

    afterEach(() => {
      vi.restoreAllMocks()
    })

    async function openForm(devices = picked) {
      const wrapper = open(devices)
      await byId(wrapper, 'bulk-op-download').trigger('click')
      return wrapper
    }

    const send = async (wrapper: ReturnType<typeof mount>) => {
      await byId(wrapper, 'bulk-download-submit').trigger('submit')
      await flushPromises()
    }

    it('sends exactly the picked ids and no options, whatever the stop box says in another form', async () => {
      vi.mocked(bulkDownload).mockResolvedValue(answerOf([readable]) as any)
      const wrapper = open()
      await byId(wrapper, 'bulk-op-drift-enhanced').trigger('click')
      await byId(wrapper, 'bulk-stop-on-error').setValue(true)
      await wrapper.findAll('button').find((b) => b.text() === 'Back')!.trigger('click')
      await byId(wrapper, 'bulk-op-download').trigger('click')

      await send(wrapper)

      expect(bulkDownload).toHaveBeenCalledTimes(1)
      const request = vi.mocked(bulkDownload).mock.calls[0][0]
      expect(request.device_ids).toEqual([4, 9])
      expect(Object.keys(request)).toEqual(['device_ids'])
    })

    it('saves the one file under the name the server sent, and does not tell the page to refresh', async () => {
      const answer = answerOf([readable])
      vi.mocked(bulkDownload).mockResolvedValue(answer as any)
      const wrapper = await openForm()

      await send(wrapper)

      expect(createUrl).toHaveBeenCalledTimes(1)
      expect(createUrl).toHaveBeenCalledWith(answer.blob)
      expect(clicks).toEqual([{ download: 'shelly-configs-20261120-002000.json', href: 'blob:fake' }])
      expect(revokeUrl).toHaveBeenCalledWith('blob:fake')
      // No device was contacted, so the devices page has nothing to refresh.
      expect(wrapper.emitted('complete')).toBeUndefined()
    })

    it('names the file itself when the server sent no name', async () => {
      vi.mocked(bulkDownload).mockResolvedValue(answerOf([readable], null) as any)
      const wrapper = await openForm()

      await send(wrapper)

      expect(clicks.map((c) => c.download)).toEqual(['shelly-configs.json'])
    })

    it('says which device could not be read and why, and counts the others as saved', async () => {
      vi.mocked(bulkDownload).mockResolvedValue(answerOf([readable, unreadable]) as any)
      const wrapper = await openForm()

      await send(wrapper)

      const saved = byId(wrapper, 'bulk-download-saved')
      expect(saved.text()).toContain('shelly-configs-20261120-002000.json')
      expect(saved.text()).toContain('1 of 2')
      const failed = byId(wrapper, 'bulk-download-failed')
      expect(failed.text()).toContain('Garage')
      expect(failed.text()).toContain('no desired configuration is set for this device')
      expect(failed.text()).not.toContain('Kitchen')
    })

    it('shows no failed list when every device was read', async () => {
      vi.mocked(bulkDownload).mockResolvedValue(answerOf([readable]) as any)
      const wrapper = await openForm()

      await send(wrapper)

      expect(byId(wrapper, 'bulk-download-saved').text()).toContain('1 of 1')
      expect(byId(wrapper, 'bulk-download-failed').exists()).toBe(false)
    })

    it('shows the cap the route named when it refuses the selection, saves no file and stays on the form', async () => {
      vi.mocked(bulkDownload).mockRejectedValue(new Error('bulk-download takes at most 200 devices, got 201'))
      const wrapper = await openForm()

      await send(wrapper)

      expect(byId(wrapper, 'bulk-error').text()).toContain('bulk-download takes at most 200 devices, got 201')
      expect(createUrl).not.toHaveBeenCalled()
      expect(clicks).toEqual([])
      expect(byId(wrapper, 'bulk-download-saved').exists()).toBe(false)
      expect(byId(wrapper, 'bulk-download-submit').exists()).toBe(true)
      expect(wrapper.emitted('complete')).toBeUndefined()
    })

    it('says on the form and in the summary that every secret is masked, and renders no configuration', async () => {
      vi.mocked(bulkDownload).mockResolvedValue(answerOf([readable, unreadable]) as any)
      const wrapper = await openForm()

      const notice = byId(wrapper, 'bulk-download-notice')
      expect(notice.text()).toContain('********')
      expect(notice.text()).toMatch(/masked/i)
      expect(notice.text()).toMatch(/cannot restore/i)

      await send(wrapper)

      expect(byId(wrapper, 'bulk-download-saved').text()).toContain('********')
      expect(byId(wrapper, 'bulk-download-saved').text()).toMatch(/masked/i)
      // The configuration goes to the file and never to the screen.
      expect(wrapper.text()).not.toContain('config-marker-xyz')
      expect(wrapper.text()).not.toContain('mqtt')
    })

    it('saves nothing when the dialog was closed before the file arrived', async () => {
      let answer!: (value: unknown) => void
      vi.mocked(bulkDownload).mockReturnValue(new Promise((resolve) => (answer = resolve)) as any)
      const wrapper = await openForm()
      await byId(wrapper, 'bulk-download-submit').trigger('submit')

      await byId(wrapper, 'bulk-close').trigger('click')
      answer(answerOf([readable]))
      await flushPromises()

      expect(createUrl).not.toHaveBeenCalled()
      expect(clicks).toEqual([])
      expect(byId(wrapper, 'bulk-download-saved').exists()).toBe(false)
    })

    it('sends nothing when the selection empties after the form was opened', async () => {
      const wrapper = await openForm()

      await wrapper.setProps({ selectedDevices: [] })
      await send(wrapper)

      expect(bulkDownload).not.toHaveBeenCalled()
    })

    it('keeps Back off while the request is pending, then opens the card on the form and not on a summary', async () => {
      let answer!: (value: unknown) => void
      vi.mocked(bulkDownload).mockReturnValue(new Promise((resolve) => (answer = resolve)) as any)
      const wrapper = await openForm()
      await byId(wrapper, 'bulk-download-submit').trigger('submit')

      const back = () => wrapper.findAll('button').find((b) => b.text() === 'Back')!
      expect(back().attributes('disabled')).toBeDefined()

      answer(answerOf([readable]))
      await flushPromises()
      // The file was saved once, for the form the operator stayed on.
      expect(clicks).toHaveLength(1)
      await byId(wrapper, 'bulk-download-close').trigger('click')

      // Reopened for the same devices: the card opens on the form, not on the old summary.
      await wrapper.setProps({ isOpen: true })
      await byId(wrapper, 'bulk-op-download').trigger('click')
      expect(byId(wrapper, 'bulk-download-submit').exists()).toBe(true)
      expect(byId(wrapper, 'bulk-download-saved').exists()).toBe(false)
    })
  })

  it('emits close from the header button', async () => {
    const wrapper = open()

    await byId(wrapper, 'bulk-close').trigger('click')

    expect(wrapper.emitted('close')).toHaveLength(1)
  })
})
