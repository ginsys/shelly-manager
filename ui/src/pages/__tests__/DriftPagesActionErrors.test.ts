import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { h } from 'vue'
import DriftReportsPage from '../DriftReportsPage.vue'
import { useDriftStore } from '@/stores/drift'

// ginsys/shelly-manager#614 and #701: a failed drift action shows the error text, once, and opens no
// alert(). The store only rethrows, so `error` stays the failure of the list load; the page shows the
// failure of its own action where the user acted, and keeps its rows.

vi.mock('@/api/devices', () => ({ listDevices: vi.fn(async () => ({ items: [] })) }))
vi.mock('@/components/drift/RecentChecks.vue', () => ({ default: { render: () => null } }))

const RouterLinkStub = { props: ['to'], render(this: any) { return h('a', this.$slots.default?.()) } }

const trend = {
  id: 7,
  device_id: 3,
  path: 'wifi.ssid',
  category: 'config',
  severity: 'high',
  occurrences: 2,
  first_seen: '2026-11-01T00:00:00Z',
  last_seen: '2026-11-02T00:00:00Z',
  resolved: false,
}

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

let alertSpy: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {})
})
afterEach(() => {
  alertSpy.mockRestore()
})

function mountWith(page: any, drift: Record<string, unknown>) {
  const wrapper = mount(page, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { drift } })],
      stubs: { 'router-link': RouterLinkStub },
    },
  })
  return { wrapper, store: useDriftStore() }
}

describe('DriftReportsPage resolve failure', () => {
  it('shows the failure inside the resolve dialog and raises no alert', async () => {
    const { wrapper, store } = mountWith(DriftReportsPage, { trends: [trend], loading: false, error: null })
    vi.mocked(store.resolveTrend).mockRejectedValue(new Error('Failed to resolve drift item'))
    await flushPromises()
    await wrapper.find('.btn-small').trigger('click')
    await wrapper.find('.form-actions .btn.primary').trigger('click')
    await flushPromises()
    expect(alertSpy).not.toHaveBeenCalled()
    // the dialog stays open, because the item is not resolved, and carries the text
    const inDialog = wrapper.find('.modal [data-testid="drift-resolve-error"]')
    expect(inDialog.exists()).toBe(true)
    expect(inDialog.text()).toBe('Failed to resolve drift item')
  })

  // ginsys/shelly-manager#701: a dialog closed while the resolve runs must not lose its failure.
  it('shows the failure in the page panel when the dialog was closed meanwhile', async () => {
    const { wrapper, store } = mountWith(DriftReportsPage, { trends: [trend], loading: false, error: null })
    let fail: (e: Error) => void = () => {}
    vi.mocked(store.resolveTrend).mockImplementation(() => new Promise((_r, reject) => { fail = reject }) as any)
    await flushPromises()
    await wrapper.find('.btn-small').trigger('click')
    await wrapper.find('.form-actions .btn.primary').trigger('click')
    await wrapper.find('.form-actions .btn:not(.primary)').trigger('click')
    expect(wrapper.find('.modal').exists()).toBe(false)
    fail(new Error('Failed to resolve drift item'))
    await flushPromises()
    const panel = wrapper.find('[data-testid="drift-action-error"]')
    expect(panel.exists()).toBe(true)
    expect(panel.text()).toContain('Failed to resolve drift item')
    expect(alertSpy).not.toHaveBeenCalled()
  })

  it('shows no error text in the dialog when nothing failed', async () => {
    const { wrapper } = mountWith(DriftReportsPage, { trends: [trend], loading: false, error: null })
    await flushPromises()
    await wrapper.find('.btn-small').trigger('click')
    expect(wrapper.find('[data-testid="drift-resolve-error"]').exists()).toBe(false)
  })
})
