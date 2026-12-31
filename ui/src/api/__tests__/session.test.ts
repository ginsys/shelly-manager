import { describe, expect, it, vi } from 'vitest'
import api from '../client'
import { setUpWith, startSession } from '../session'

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

  // ginsys/shelly-manager#1131
  it.each([
    [false, '/provisioning/session'],
    [true, '/provisioning/session/ask'],
  ])('sends the choice to reserve addresses, asking: %s', async (ask, route) => {
    vi.mocked(api.post).mockResolvedValue({ data: { success: true, data: { session: null } } })
    await startSession(7, ask, true)
    expect(api.post).toHaveBeenLastCalledWith(route, { templateId: 7, reserve: true })
  })

  // A route of its own: an older server refuses it, where set-up would drop the values in silence.
  it('sends what was typed for one device to set-up-with', async () => {
    vi.mocked(api.post).mockResolvedValue({ data: { success: true, data: { session: null } } })
    await setUpWith(3, { name: 'Made-up lamp' })
    expect(api.post).toHaveBeenLastCalledWith('/provisioning/session/devices/3/set-up-with', { name: 'Made-up lamp' })
  })
})
