import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'

vi.mock('@/api/provisioning', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/provisioning')>()
  return {
    ...actual,
    getAgents: vi.fn(),
    approveAgent: vi.fn(),
    rejectAgent: vi.fn(),
    preapproveFingerprint: vi.fn(),
  }
})

import { getAgents, approveAgent, rejectAgent, preapproveFingerprint } from '@/api/provisioning'
import { useProvisioningStore } from '../provisioning'

const FP = '0123-4567-89ab-cdef-0123-4567-89ab-cdef'
const agent = (over: Record<string, unknown>) => ({
  id: 'a', name: 'a', status: 'online', version: '1', capabilities: [], lastSeen: '2026-11-22T00:00:00Z',
  enrolmentState: 'legacy', ...over,
}) as any

describe('provisioning store: enrolment', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('lists only the pending rows as waiting', () => {
    const store = useProvisioningStore()
    store.agents = [
      agent({ id: '1', enrolmentState: 'approved', fingerprint: FP }),
      agent({ id: '2', enrolmentState: 'legacy', status: 'busy' }),
      agent({ id: '3', enrolmentState: 'pending', status: 'pending', fingerprint: FP }),
      agent({ id: '4', enrolmentState: 'preapproved', status: 'preapproved' }),
      agent({ id: '5', enrolmentState: 'rejected', status: 'offline' }),
    ]
    expect(store.pendingAgents.map((a) => a.id)).toEqual(['3'])
  })

  it('each act calls the API, then loads the list again', async () => {
    const store = useProvisioningStore()
    vi.mocked(getAgents).mockResolvedValue([agent({ id: 'k', enrolmentState: 'approved', fingerprint: FP })])
    await store.approveAgent('k')
    await store.rejectAgent('k')
    await store.preapproveFingerprint(FP)
    expect(approveAgent).toHaveBeenCalledWith('k')
    expect(rejectAgent).toHaveBeenCalledWith('k')
    expect(preapproveFingerprint).toHaveBeenCalledWith(FP)
    expect(getAgents).toHaveBeenCalledTimes(3)
    expect(store.agents[0].enrolmentState).toBe('approved')
  })

  // A read that was already outstanding when the operator acted must not put the old state back.
  const deferred = <T,>() => {
    let resolve!: (v: T) => void
    const promise = new Promise<T>((r) => { resolve = r })
    return { promise, resolve }
  }

  it('an older list read that lands after the reload of an act does not replace it', async () => {
    const store = useProvisioningStore()
    const older = deferred<any[]>()
    vi.mocked(getAgents).mockReturnValueOnce(older.promise)
    const refresh = store.fetchAgents()
    vi.mocked(getAgents).mockResolvedValueOnce([agent({ id: 'k', enrolmentState: 'approved', fingerprint: FP })])
    await store.approveAgent('k')
    older.resolve([agent({ id: 'k', enrolmentState: 'pending', status: 'pending', fingerprint: FP })])
    await refresh
    expect(store.agents[0].enrolmentState).toBe('approved')
    expect(store.agentsLoading).toBe(false)
  })

  it('a refused act rethrows, loads nothing and leaves agentsError and the list alone', async () => {
    const store = useProvisioningStore()
    store.agents = [agent({ id: 'k' })]
    vi.mocked(approveAgent).mockRejectedValue(new Error("The agent's enrolment state does not allow this"))
    await expect(store.approveAgent('k')).rejects.toThrow('does not allow this')
    expect(getAgents).not.toHaveBeenCalled()
    expect(store.agentsError).toBe('')
    expect(store.agents).toHaveLength(1)
  })
})
