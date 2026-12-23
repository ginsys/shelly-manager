import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref, computed } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

// Capture the options the store gives the socket composable; the url function is the thing under test.
type Captured = { url: () => Promise<string>; onError: (event: unknown) => void }
let captured: Captured | null = null
vi.mock('@/composables/useWebSocket', () => ({
  useWebSocket: (opts: Captured) => {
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
// The base every request of the page uses, the one for the key included.
vi.mock('@/api/client', () => ({ api: { defaults: { baseURL: '/api/v1' } } }))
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
import { api } from '@/api/client'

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

  // The socket goes where the request for its key went, whatever set that base.
  it.each([
    ['/api/v1', 'ws://localhost:3000/metrics/ws?key=k'],
    ['/api/v1/', 'ws://localhost:3000/metrics/ws?key=k'],
    ['/shelly/api/v1', 'ws://localhost:3000/shelly/metrics/ws?key=k'],
    ['http://api.example:8080/api/v1', 'ws://api.example:8080/metrics/ws?key=k'],
    ['https://api.example/api/v1/', 'wss://api.example/metrics/ws?key=k'],
    ['api/v1', 'ws://localhost:3000/metrics/ws?key=k'],
    // A host named api is not the path /api.
    ['https://api/api/v1', 'wss://api/metrics/ws?key=k'],
    ['https://api/v1', 'wss://api/v1/metrics/ws?key=k'],
  ])('follows the API base %s', async (base, expected) => {
    const before = api.defaults.baseURL
    api.defaults.baseURL = base
    vi.mocked(requestWebSocketKey).mockResolvedValueOnce({ key: 'k' })

    try {
      expect(await captured!.url()).toBe(expected)
    } finally {
      api.defaults.baseURL = before
    }
  })

  it('keeps the key out of the console when the socket fails', () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => {})
    const others = (['warn', 'log', 'info', 'debug'] as const).map((level) =>
      vi.spyOn(console, level).mockImplementation(() => {})
    )
    // A browser's error event leads to its socket, and the socket holds the address.
    captured!.onError({ target: { url: 'ws://host/metrics/ws?key=the-key' } })

    // Compared whole: a printed event would hide the address from a search of the arguments.
    expect(logged.mock.calls).toEqual([['WebSocket error']])
    for (const other of others) expect(other).not.toHaveBeenCalled()
    for (const spy of [logged, ...others]) spy.mockRestore()
  })
})
