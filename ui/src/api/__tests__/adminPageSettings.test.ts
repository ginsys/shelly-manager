import { describe, it, expect, vi } from 'vitest'

vi.mock('../client', () => ({ default: { put: vi.fn() } }))

import api from '../client'
import { setPageSetting } from '../admin'

const failed = (status: number) => ({ response: { status, data: { success: false, error: { message: 'no' } } } })

// ginsys/shelly-manager#1201: only a refusal says that nothing was stored.
describe('setPageSetting', () => {
  it.each([[400, true], [408, false], [409, true], [500, false]])('marks an answer %i as refused: %s', async (status, refused) => {
    vi.mocked(api.put).mockRejectedValueOnce(failed(status))
    await expect(setPageSetting('logging.level', 'debug')).rejects.toMatchObject({ message: 'no', refused })
  })

  it('takes a refusal of a proxy, which has no envelope, as one', async () => {
    const answered = { message: 'Request failed with status code 413', response: { status: 413, data: 'too large' } }
    vi.mocked(api.put).mockRejectedValueOnce(answered)
    await expect(setPageSetting('logging.level', 'debug'))
      .rejects.toMatchObject({ message: answered.message, refused: true })
  })
})
