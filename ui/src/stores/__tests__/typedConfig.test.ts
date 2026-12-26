import { describe, it, expect, vi, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useTypedConfigStore } from '../typedConfig'

vi.mock('@/api/typedConfig', () => ({ getConfigSchema: vi.fn() }))

import { getConfigSchema } from '@/api/typedConfig'

const answer = (devices: number) =>
  ({ type: 'object', properties: {}, 'x-type-check': { devices, unknown: 0 } }) as any

describe('typed config store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getConfigSchema).mockReset()
  })

  // The schema of a template counts the devices, so an answer kept from before a search, an import or
  // a delete is wrong.
  it.each(['global', 'group'])('asks again for the schema of a %s template each time', async (scope) => {
    const store = useTypedConfigStore()
    vi.mocked(getConfigSchema).mockResolvedValueOnce(answer(1)).mockResolvedValueOnce(answer(2))
    expect(await store.fetchSchema(undefined, undefined, scope)).toEqual(answer(1))
    expect(await store.fetchSchema(undefined, undefined, scope)).toEqual(answer(2))
  })

  it.each([
    ['a model', 'SHPLG-S', undefined],
    ['a device', undefined, 7],
  ])('keeps the schema of %s', async (_, deviceType, deviceId) => {
    const store = useTypedConfigStore()
    vi.mocked(getConfigSchema).mockResolvedValue(answer(0))
    await store.fetchSchema(deviceType, deviceId)
    await store.fetchSchema(deviceType, deviceId)
    expect(getConfigSchema).toHaveBeenCalledTimes(1)
  })
})
