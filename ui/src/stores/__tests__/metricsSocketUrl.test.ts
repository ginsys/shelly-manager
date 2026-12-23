import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref, computed } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

// Capture the options the store gives the socket composable; the url function is the thing under test.
let captured: { url: () => Promise<string> } | null = null
vi.mock('@/composables/useWebSocket', () => ({
  useWebSocket: (opts: { url: () => Promise<string> }) => {
    captured = opts
    return {
      status: ref('closed'),
      data: ref(null),
      error: ref(null),
      isConnected: computed(() => false),
      lastMessageAt: ref(null),
      reconnectAttempts: ref(0),
      connect: vi.fn(),
      disconnect: vi.fn(),
      send: vi.fn(),
    }
  },
}))
vi.mock('@/api/metrics', () => ({
  getMetricsStatus: vi.fn(),
  getMetricsHealth: vi.fn(),
  getSystemMetrics: vi.fn(),
  getDevicesMetrics: vi.fn(),
  getDriftSummary: vi.fn(),
  requestWebSocketKey: vi.fn(),
}))

import { useMetricsStore } from '../metrics'
import { requestWebSocketKey } from '@/api/metrics'
import { setAdminKey, forgetAdminKey } from '@/api/adminKey'

describe('metrics socket URL', () => {
  beforeEach(() => {
    sessionStorage.clear()
    forgetAdminKey()
    delete (window as any).__ADMIN_KEY__
    setActivePinia(createPinia())
    captured = null
    vi.mocked(requestWebSocketKey).mockReset()
    useMetricsStore()
  })
  afterEach(() => {
    forgetAdminKey()
  })

  it('carries a one-time key from the server, and never the admin key', async () => {
    setAdminKey('admin-secret')
    vi.mocked(requestWebSocketKey).mockResolvedValueOnce({ key: 'a b&c' })

    const address = await captured!.url()

    expect(address).toMatch(/\/metrics\/ws\?key=a%20b%26c$/)
    expect(address).not.toContain('admin-secret')
  })

  it('asks for a key each time the socket connects', async () => {
    vi.mocked(requestWebSocketKey)
      .mockResolvedValueOnce({ key: 'first' })
      .mockResolvedValueOnce({ key: 'second' })

    expect(requestWebSocketKey).not.toHaveBeenCalled()
    expect(await captured!.url()).toContain('?key=first')
    expect(await captured!.url()).toContain('?key=second')
  })

  it('carries no parameter for a server with no admin key', async () => {
    vi.mocked(requestWebSocketKey).mockResolvedValueOnce({})

    expect(await captured!.url()).toMatch(/\/metrics\/ws$/)
  })

  it('gives no address when the server gives no answer', async () => {
    vi.mocked(requestWebSocketKey).mockRejectedValueOnce(new Error('refused'))

    await expect(captured!.url()).rejects.toThrow('refused')
  })
})
