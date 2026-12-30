import { describe, expect, it, vi } from 'vitest'
import api from '../client'
import { startSession } from '../session'

vi.mock('../client', () => ({ default: { post: vi.fn() } }))

describe('starting a session', () => {
  // ginsys/shelly-manager#1124: an older server drops a field it does not know, and refuses a route it does not.
  it.each([
    [false, '/provisioning/session'],
    [true, '/provisioning/session/ask'],
  ])('asks before each device: %s, posts to %s', async (ask, route) => {
    vi.mocked(api.post).mockResolvedValue({ data: { success: true, data: { session: null } } })
    await startSession(7, ask)
    expect(api.post).toHaveBeenLastCalledWith(route, { templateId: 7 })
  })
})
