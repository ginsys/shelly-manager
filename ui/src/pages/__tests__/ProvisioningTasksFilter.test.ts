import { describe, it, expect, vi } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ProvisioningTasksPage from '../ProvisioningTasksPage.vue'
import { cancelTask, getTasks, type ProvisioningTask } from '@/api/provisioning'

vi.mock('@/api/provisioning', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/provisioning')>()
  return { ...actual, getTasks: vi.fn(), cancelTask: vi.fn() }
})

const task = (id: string, deviceName: string, status: ProvisioningTask['status']): ProvisioningTask => ({
  id, deviceId: id, deviceName, status, taskType: 'configure', config: {},
  createdAt: '2026-12-30T10:00:00Z', updatedAt: '2026-12-30T10:00:00Z',
})
const all = [task('1', 'Hall plug', 'completed'), task('2', 'Shed plug', 'failed')]
const realCreateElement = Document.prototype.createElement.bind(document)

describe('Earlier set-ups, the status filter', () => {
  // ginsys/shelly-manager#1208: the button on New devices promises a number, so each visit starts with all.
  it('shows every set-up and "All Statuses" again after the page is left', async () => {
    // The shared setup mocks createElement; a table needs the real one.
    vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
    const pinia = createPinia()
    setActivePinia(pinia)
    vi.mocked(getTasks).mockImplementation(async (params) =>
      all.filter((t) => !params?.status || t.status === params.status))
    const open = async () => {
      const page = mount(ProvisioningTasksPage, { global: { plugins: [pinia], stubs: { RouterLink: RouterLinkStub } } })
      await flushPromises()
      return page
    }

    const first = await open()
    await first.get('select').setValue('failed')
    await flushPromises()
    expect(first.text()).not.toContain('Hall plug')
    first.unmount()

    const again = await open()
    expect((again.get('select').element as HTMLSelectElement).value).toBe('')
    expect(again.text()).toContain('Hall plug')
    expect(again.text()).toContain('Shed plug')
  })

  it('is not overtaken by the slow answer to an earlier filter', async () => {
    vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
    let answerFirst!: (tasks: ProvisioningTask[]) => void
    vi.mocked(getTasks).mockReset().mockImplementation((params) =>
      params?.status ? new Promise((resolve) => (answerFirst = resolve)) : Promise.resolve(all))
    const pinia = createPinia()
    setActivePinia(pinia)
    const page = mount(ProvisioningTasksPage, { global: { plugins: [pinia], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()

    await page.get('select').setValue('failed')
    await page.get('select').setValue('')
    await flushPromises()
    answerFirst([all[1]])
    await flushPromises()
    expect(page.text()).toContain('Hall plug')
    expect(page.text()).not.toContain('Loading')
  })

  it('does not bring a cancelled set-up back with a read that started before the cancel ended', async () => {
    vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
    vi.stubGlobal('confirm', () => true)
    // A new object each time: the cancel writes into the row it has.
    const running = () => [task('3', 'Attic plug', 'running')]
    let answerOld!: (tasks: ProvisioningTask[]) => void
    vi.mocked(getTasks).mockReset()
      .mockResolvedValueOnce(running())
      .mockImplementationOnce(() => new Promise((resolve) => (answerOld = resolve)))
      .mockResolvedValue([task('3', 'Attic plug', 'failed')])
    let endCancel!: () => void
    vi.mocked(cancelTask).mockImplementationOnce(() => new Promise<any>((resolve) => (endCancel = () => resolve(undefined))))
      .mockResolvedValue(undefined as any)
    const pinia = createPinia()
    setActivePinia(pinia)
    const page = mount(ProvisioningTasksPage, { global: { plugins: [pinia], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    const cancel = () => page.findAll('button').find((b) => b.text() === 'Cancel')

    await cancel()!.trigger('click')
    await page.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    endCancel()
    await flushPromises()
    answerOld(running())
    await flushPromises()
    expect(cancel()).toBeUndefined()
    expect(page.text()).toContain('Attic plug')
    expect(page.text()).not.toContain('Loading')
    expect(getTasks).toHaveBeenCalledTimes(3)

    // With no read under way the row is set from the cancel itself, and nothing is read.
    vi.mocked(getTasks).mockReset().mockResolvedValue(running())
    await page.findAll('button').find((b) => b.text() === 'Refresh')!.trigger('click')
    await flushPromises()
    await cancel()!.trigger('click')
    await flushPromises()
    expect(cancel()).toBeUndefined()
    expect(getTasks).toHaveBeenCalledTimes(1)
    vi.unstubAllGlobals()
  })
})
