import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('@/api/passwords', () => ({ getPasswordsToEnter: vi.fn() }))

import { getPasswordsToEnter, type LostPlace } from '@/api/passwords'
import { useLostFields } from '../useLostFields'

// ginsys/shelly-manager#1220: the fields of one record whose saved value is gone.
const place = (id: number, field: string): LostPlace => ({ kind: 'channel', id, name: 'made up', missing: [], fields: [field] })

beforeEach(() => {
  vi.mocked(getPasswordsToEnter).mockReset()
})

describe('useLostFields', () => {
  it('drops an answer that a later read has overtaken', async () => {
    let late!: (places: LostPlace[]) => void
    vi.mocked(getPasswordsToEnter)
      .mockReturnValueOnce(new Promise((resolve) => { late = resolve }))
      .mockResolvedValueOnce([])
    const { fields, read } = useLostFields('channel', () => 7)
    const first = read()
    await read()
    late([place(7, 'url')])
    await first

    expect(fields.value).toEqual([])
  })

  it('holds nothing of the record that was left while the next is read', async () => {
    vi.mocked(getPasswordsToEnter).mockResolvedValueOnce([place(7, 'url')]).mockReturnValue(new Promise(() => {}))
    let id = 7
    const { fields, read } = useLostFields('channel', () => id)
    await read()
    expect(fields.value).toEqual(['url'])
    id = 8
    void read()

    expect(fields.value).toEqual([])
  })

  it('holds nothing after a read that failed', async () => {
    const template: LostPlace = { ...place(2, 'wifi.password'), kind: 'template', name: 'House' }
    vi.mocked(getPasswordsToEnter).mockResolvedValueOnce([place(7, 'url'), template])
      .mockRejectedValueOnce(new Error('no answer'))
    const { fields, templates, failed, read } = useLostFields('channel', () => 7)
    await read()
    expect(templates.value.get('House')).toEqual(['wifi.password'])
    await read()

    expect(fields.value).toEqual([])
    expect(templates.value.size).toBe(0)
    expect(failed.value).toBe(true)
  })
})
