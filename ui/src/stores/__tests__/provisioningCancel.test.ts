import { describe, it, expect, vi, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'

vi.mock('@/api/provisioning', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/provisioning')>()
  return { ...actual, getTasks: vi.fn(), cancelTask: vi.fn() }
})

import { getTasks, cancelTask, type ProvisioningTask } from '@/api/provisioning'
import { useProvisioningStore } from '../provisioning'

// ginsys/shelly-manager#1239: after a Cancel the store holds what the server has.

const task = (id: string, status: ProvisioningTask['status']): ProvisioningTask => ({
  id, deviceId: id, deviceName: `plug-${id}`, status, taskType: 'provision_device', config: {},
  createdAt: '2026-12-31T10:00:00Z', updatedAt: '2026-12-31T10:00:00Z',
})

// A call that the test answers when it wants to.
function held<T>() {
  let answer!: (value: T) => void
  let fail!: (error: Error) => void
  const promise = new Promise<T>((res, rej) => { answer = res; fail = rej })
  return { promise, answer, fail }
}

describe('cancelProvisioningTask', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
  })

  it('shows a set-up that finished before the Cancel as the server answers it', async () => {
    const store = useProvisioningStore()
    store.tasks = [task('1', 'running'), task('2', 'running')]
    store.currentTask = task('1', 'running')
    const answered = { ...task('1', 'completed'), updatedAt: '2026-12-31T10:05:00Z' }
    vi.mocked(cancelTask).mockResolvedValue(answered)

    await store.cancelProvisioningTask('1')

    expect(store.tasks).toEqual([answered, task('2', 'running')])
    expect(store.currentTask).toEqual(answered)
  })

  it('leaves another open task alone', async () => {
    const store = useProvisioningStore()
    store.tasks = [task('1', 'running')]
    store.currentTask = task('2', 'running')
    vi.mocked(cancelTask).mockResolvedValue(task('1', 'failed'))

    await store.cancelProvisioningTask('1')

    expect(store.currentTask).toEqual(task('2', 'running'))
  })

  // The list reads the test answers when it wants to, and a Cancel pressed on a running row.
  function pressCancel() {
    const reads: ReturnType<typeof held<ProvisioningTask[]>>[] = []
    vi.mocked(getTasks).mockImplementation(() => {
      reads.push(held<ProvisioningTask[]>())
      return reads[reads.length - 1].promise
    })
    const cancel = held<ProvisioningTask>()
    vi.mocked(cancelTask).mockReturnValue(cancel.promise)
    const store = useProvisioningStore()
    store.tasks = [task('1', 'running')]
    return { store, reads, cancel, ended: store.cancelProvisioningTask('1') }
  }

  it('leaves the list loading until the filter chosen after the Cancel is read', async () => {
    const { store, reads, cancel, ended } = pressCancel()
    void store.fetchTasks({ status: 'running' }) // Refresh
    cancel.answer(task('1', 'failed'))
    await flushPromises()
    // The Cancel reads the list again; the filter is changed while that read runs.
    expect(reads).toHaveLength(2)
    const newest = store.fetchTasks({ status: 'completed' })
    reads[0].answer([task('1', 'running')])
    reads[1].answer([task('1', 'failed')])
    await ended

    expect(store.tasksLoading).toBe(true)
    reads[2].answer([task('3', 'completed')])
    await newest
    expect(store.tasksLoading).toBe(false)
    expect(store.tasks.map((t) => t.id)).toEqual(['3'])
  })

  it('leaves the list loading when the Cancel fails while a list read runs', async () => {
    const { store, reads, cancel, ended } = pressCancel()
    const refresh = store.fetchTasks()
    cancel.fail(new Error('backend said no'))
    await expect(ended).rejects.toThrow('backend said no')

    expect(store.tasksLoading).toBe(true)
    reads[0].answer([task('1', 'running')])
    await refresh
    expect(store.tasksLoading).toBe(false)
  })

  it('ends the loading when no list read is under way', async () => {
    const store = useProvisioningStore()
    vi.mocked(cancelTask).mockResolvedValue(task('1', 'failed'))

    await store.cancelProvisioningTask('1')

    expect(store.tasksLoading).toBe(false)
  })
})
