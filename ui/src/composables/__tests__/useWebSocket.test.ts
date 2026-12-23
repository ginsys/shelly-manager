import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { nextTick, effectScope } from 'vue'
import { useWebSocket } from '../useWebSocket'

// Mock WebSocket
class MockWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3

  readyState = MockWebSocket.CONNECTING
  url: string
  protocols?: string[]
  onopen: ((event: Event) => void) | null = null
  onmessage: ((event: MessageEvent) => void) | null = null
  onclose: ((event: CloseEvent) => void) | null = null
  onerror: ((event: Event) => void) | null = null

  constructor(url: string, protocols?: string[]) {
    this.url = url
    this.protocols = protocols
  }

  send(data: string) {
    if (this.readyState !== MockWebSocket.OPEN) {
      throw new Error('WebSocket is not open')
    }
  }

  close(code?: number, reason?: string) {
    this.readyState = MockWebSocket.CLOSING
    setTimeout(() => {
      this.readyState = MockWebSocket.CLOSED
      if (this.onclose) {
        this.onclose(new CloseEvent('close', { code: code || 1000, reason }))
      }
    }, 0)
  }

  // Helper for testing
  simulateOpen() {
    this.readyState = MockWebSocket.OPEN
    if (this.onopen) {
      this.onopen(new Event('open'))
    }
  }

  simulateMessage(data: any) {
    if (this.onmessage) {
      this.onmessage(new MessageEvent('message', { data: JSON.stringify(data) }))
    }
  }

  simulateError() {
    if (this.onerror) {
      this.onerror(new Event('error'))
    }
  }
}

global.WebSocket = MockWebSocket as any

let wsInstances: MockWebSocket[] = []

// Wrap WebSocket constructor to track instances
const OriginalWebSocket = global.WebSocket
global.WebSocket = class extends OriginalWebSocket {
  constructor(url: string, protocols?: string[]) {
    super(url, protocols)
    wsInstances.push(this as any)
  }
} as any

describe('useWebSocket', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    wsInstances = []
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('should initialize with closed status', () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    expect(ws.status.value).toBe('closed')
    expect(ws.isConnected.value).toBe(false)

    scope.stop()
  })

  it('should connect to WebSocket', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    ws.connect()
    expect(ws.status.value).toBe('connecting')

    // Simulate successful connection
    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()
    await nextTick()

    expect(ws.status.value).toBe('open')
    expect(ws.isConnected.value).toBe(true)

    scope.stop()
  })

  it('should handle incoming messages', async () => {
    const messages: any[] = []
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      onMessage: (msg) => messages.push(msg)
    }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()
    mockWS.simulateMessage({ type: 'test', data: 'hello' })
    await nextTick()

    expect(messages).toHaveLength(1)
    expect(messages[0]).toEqual({ type: 'test', data: 'hello' })
    expect(ws.data.value).toEqual({ type: 'test', data: 'hello' })

    scope.stop()
  })

  it('should handle reconnection with exponential backoff', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      reconnect: true,
      reconnectInterval: 1000
    }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()
    expect(ws.reconnectAttempts.value).toBe(0)

    // Simulate connection close
    mockWS.close(1006, 'Abnormal closure')
    await vi.runAllTimersAsync()
    await nextTick()

    expect(ws.reconnectAttempts.value).toBeGreaterThan(0)

    scope.stop()
  })

  it('should not reconnect on normal close', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      reconnect: true
    }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()

    // Normal close should not trigger reconnect
    mockWS.close(1000, 'Normal closure')
    await vi.runAllTimersAsync()
    await nextTick()

    expect(ws.reconnectAttempts.value).toBe(0)

    scope.stop()
  })

  it('should recycle the socket on heartbeat timeout even with no messages', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      heartbeatInterval: 100,
      heartbeatTimeout: 200
    }))!

    ws.connect()

    const firstWS = wsInstances[wsInstances.length - 1]
    firstWS.simulateOpen()
    await nextTick()
    const countBefore = wsInstances.length

    // No message ever arrives; the connect-time baseline must still trip the
    // heartbeat and force a close-then-connect recycle onto a fresh socket.
    vi.advanceTimersByTime(300)
    await nextTick()

    expect(wsInstances.length).toBeGreaterThan(countBefore)
    const latestWS = wsInstances[wsInstances.length - 1]
    expect(latestWS).not.toBe(firstWS)
    // The stale socket was force-closed; the fresh one is mid-connect.
    expect(ws.status.value).toBe('connecting')

    scope.stop()
  })

  it('should ignore late events from a superseded socket after recycle', async () => {
    const messages: any[] = []
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      heartbeatInterval: 100,
      heartbeatTimeout: 200,
      onMessage: (msg) => messages.push(msg)
    }))!

    ws.connect()
    const staleWS = wsInstances[wsInstances.length - 1]
    staleWS.simulateOpen()
    await nextTick()

    // Trigger a recycle; `staleWS` is now superseded.
    vi.advanceTimersByTime(300)
    await nextTick()
    expect(wsInstances[wsInstances.length - 1]).not.toBe(staleWS)

    // A late message from the stale socket must be dropped, and a late close must
    // not flip status or schedule a reconnect against the new generation.
    staleWS.simulateMessage({ type: 'stale', data: 'ignored' })
    staleWS.close(1006, 'late abnormal close')
    await vi.runAllTimersAsync()

    expect(messages.find((m) => m?.type === 'stale')).toBeUndefined()

    scope.stop()
  })

  it('does not immediately recycle a fresh socket after a stale prior connection', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      reconnect: true,
      reconnectInterval: 100,
      heartbeatInterval: 100,
      heartbeatTimeout: 200
    }))!

    ws.connect()
    const s1 = wsInstances[wsInstances.length - 1]
    s1.simulateOpen()
    s1.simulateMessage({ type: 'x' }) // stamps lastMessageAt on the FIRST connection
    await nextTick()

    // Abnormal drop schedules a reconnect.
    s1.close(1006, 'drop')
    await vi.advanceTimersByTimeAsync(500) // fire backoff -> new connect()
    const s2 = wsInstances[wsInstances.length - 1]
    expect(s2).not.toBe(s1)

    s2.simulateOpen() // fresh connection; baseline must reset, not inherit s1's time
    const countAfterReopen = wsInstances.length

    // One heartbeat tick, still within heartbeatTimeout of the NEW open. The old
    // message time must not be used as the baseline, so no recycle should occur.
    vi.advanceTimersByTime(150)
    await nextTick()
    expect(wsInstances.length).toBe(countAfterReopen)

    scope.stop()
  })

  it('should disconnect cleanly', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()
    expect(ws.status.value).toBe('open')

    ws.disconnect()
    await vi.runAllTimersAsync()
    await nextTick()

    expect(ws.status.value).toBe('closed')
    expect(ws.isConnected.value).toBe(false)

    scope.stop()
  })

  it('should handle error events', async () => {
    const errors: Event[] = []
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({
      url: 'ws://test',
      autoConnect: false,
      onError: (e) => errors.push(e)
    }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateError()
    await nextTick()

    expect(errors).toHaveLength(1)
    expect(ws.error.value).toBeTruthy()

    scope.stop()
  })

  it('should send messages when connected', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()

    const sendSpy = vi.spyOn(mockWS, 'send')
    ws.send({ test: 'data' })

    expect(sendSpy).toHaveBeenCalledWith('{"test":"data"}')

    scope.stop()
  })

  it('should not send when disconnected', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    const consoleSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    ws.send({ test: 'data' })

    expect(consoleSpy).toHaveBeenCalledWith('WebSocket is not connected')

    scope.stop()
  })

  it('should support function URLs', async () => {
    const getUrl = () => 'ws://dynamic-url'
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: getUrl, autoConnect: false }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    expect(mockWS.url).toBe('ws://dynamic-url')

    scope.stop()
  })

  // The address can be on its way: the metrics store asks the server for a one-time key first.
  describe('with an address that arrives later', () => {
    function pending() {
      let resolve!: (url: string) => void
      let reject!: (e: Error) => void
      const promise = new Promise<string>((ok, no) => {
        resolve = ok
        reject = no
      })
      return { promise, resolve, reject }
    }

    function start(url: () => Promise<string>, extra: Record<string, unknown> = {}) {
      const scope = effectScope()
      const ws = scope.run(() => useWebSocket({ url, autoConnect: false, reconnectInterval: 1000, ...extra }))!
      return { scope, ws }
    }

    it('opens the socket when the address is there', async () => {
      const address = pending()
      const { scope, ws } = start(() => address.promise)

      ws.connect()
      expect(ws.status.value).toBe('connecting')
      expect(wsInstances).toHaveLength(0)

      address.resolve('ws://later')
      await vi.advanceTimersByTimeAsync(0)
      expect(wsInstances.map((s) => s.url)).toEqual(['ws://later'])

      scope.stop()
    })

    it('asks for a new address for each connect', async () => {
      const url = vi.fn().mockResolvedValueOnce('ws://first').mockResolvedValueOnce('ws://second')
      const { scope, ws } = start(url)

      ws.connect()
      await vi.advanceTimersByTimeAsync(0)
      wsInstances[0].simulateOpen()
      wsInstances[0].close(1006, 'drop')
      await vi.advanceTimersByTimeAsync(2000)

      expect(url).toHaveBeenCalledTimes(2)
      expect(wsInstances.map((s) => s.url)).toEqual(['ws://first', 'ws://second'])

      scope.stop()
    })

    it('asks once while the address is on its way', () => {
      const url = vi.fn(() => pending().promise)
      const { scope, ws } = start(url)

      ws.connect()
      ws.connect()

      expect(url).toHaveBeenCalledTimes(1)
      scope.stop()
    })

    it('opens nothing after a disconnect during the wait', async () => {
      const address = pending()
      const { scope, ws } = start(() => address.promise)

      ws.connect()
      ws.disconnect()
      address.resolve('ws://too-late')
      await vi.advanceTimersByTimeAsync(0)

      expect(wsInstances).toHaveLength(0)
      expect(ws.status.value).toBe('closed')
      scope.stop()
    })

    it('retries a refused request with a growing delay', async () => {
      vi.spyOn(Math, 'random').mockReturnValue(0.5) // no jitter
      vi.spyOn(console, 'error').mockImplementation(() => {})
      const url = vi.fn().mockRejectedValue(new Error('refused'))
      const { scope, ws } = start(url)

      ws.connect()
      await vi.advanceTimersByTimeAsync(0)
      expect(ws.status.value).toBe('closed')
      await vi.advanceTimersByTimeAsync(999)
      expect(url).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(url).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1999)
      expect(url).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1)
      expect(url).toHaveBeenCalledTimes(3)
      expect(wsInstances).toHaveLength(0)

      scope.stop()
    })

    it('schedules nothing for a request refused after a disconnect', async () => {
      const address = pending()
      const url = vi.fn(() => address.promise)
      const { scope, ws } = start(url)

      ws.connect()
      ws.disconnect()
      address.reject(new Error('refused'))
      await vi.advanceTimersByTimeAsync(60000)

      expect(url).toHaveBeenCalledTimes(1)
      scope.stop()
    })

    // The event leads to the socket and its address, so only the caller decides what to do with it.
    it('logs nothing of its own when the socket fails', async () => {
      const logged = (['error', 'warn', 'log', 'info', 'debug'] as const).map((level) =>
        vi.spyOn(console, level).mockImplementation(() => {})
      )
      const onError = vi.fn()
      const { scope, ws } = start(() => Promise.resolve('ws://x?key=s3cret'), { reconnect: false, onError })

      ws.connect()
      await vi.advanceTimersByTimeAsync(0)
      wsInstances[wsInstances.length - 1].simulateError()

      expect(onError).toHaveBeenCalledTimes(1)
      for (const spy of logged) expect(spy).not.toHaveBeenCalled()
      scope.stop()
    })

    it('logs no address when the socket cannot be made', async () => {
      const logged = vi.spyOn(console, 'error').mockImplementation(() => {})
      vi.spyOn(global, 'WebSocket').mockImplementation(function (url: string | URL) {
        throw new SyntaxError(`bad address ${url}`)
      })
      const { scope, ws } = start(() => Promise.resolve('ws://x?key=s3cret'), { reconnect: false })

      ws.connect()
      await vi.advanceTimersByTimeAsync(0)

      expect(logged).toHaveBeenCalled()
      expect(logged.mock.calls.flat().map(String).join(' ')).not.toContain('s3cret')
      expect(ws.status.value).toBe('closed')
      scope.stop()
    })
  })

  it('should cleanup on unmount', async () => {
    const scope = effectScope()
    const ws = scope.run(() => useWebSocket({ url: 'ws://test', autoConnect: false }))!

    ws.connect()

    const mockWS = wsInstances[wsInstances.length - 1]
    mockWS.simulateOpen()

    // Stop the scope to simulate unmount
    scope.stop()
    await nextTick()

    expect(ws.status.value).toBe('closed')
  })
})
