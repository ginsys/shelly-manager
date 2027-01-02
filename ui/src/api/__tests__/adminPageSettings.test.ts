import { describe, it, expect, vi } from 'vitest'

vi.mock('../client', () => ({ default: { put: vi.fn() } }))

import api from '../client'
import { setPageSetting } from '../admin'

const failed = (status: number) => ({ response: { status, data: { success: false, error: { message: 'no' } } } })

// ginsys/shelly-manager#1201: only a refusal says that nothing was stored.
describe('setPageSetting', () => {
  it.each([[400, true], [409, true], [500, false]])('marks an answer %i as refused: %s', async (status, refused) => {
    vi.mocked(api.put).mockRejectedValueOnce(failed(status))
    await expect(setPageSetting('logging.level', 'debug')).rejects.toMatchObject({ message: 'no', refused })
  })
})
