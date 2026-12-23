import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import NewDeviceSetup from '../NewDeviceSetup.vue'
import { useProvisioningStore } from '@/stores/provisioning'
import { dismissNotice, notice } from '@/composables/useNotice'

function mountForm() {
  const wrapper = mount(NewDeviceSetup, {
    global: { plugins: [createTestingPinia({ createSpy: vi.fn })], stubs: { RouterLink: true } }
  })
  return { wrapper, store: useProvisioningStore() }
}

async function submit(wrapper: ReturnType<typeof mountForm>['wrapper']) {
  await wrapper.find('.primary-button').trigger('click')
  await wrapper.find('#deviceNetwork').setValue('shelly1-AABBCC')
  await wrapper.find('#targetSsid').setValue('HomeNet')
  await wrapper.find('#password').setValue('home-network-password')
  await wrapper.find('form').trigger('submit')
}

describe('NewDeviceSetup', () => {
  beforeEach(() => dismissNotice())

  it('creates the task for the named device, forgets the password and links to the task', async () => {
    const { wrapper, store } = mountForm()
    vi.mocked(store.addTask).mockResolvedValue({ id: 'task_1' } as any)
    await submit(wrapper)
    await flushPromises()
    expect(store.addTask).toHaveBeenCalledWith({
      taskType: 'provision_named_device',
      deviceNetwork: 'shelly1-AABBCC',
      targetSsid: 'HomeNet',
      password: 'home-network-password'
    })
    expect(wrapper.find('#password').attributes('type')).toBe('password')
    expect((wrapper.find('#password').element as HTMLInputElement).value).toBe('')
    expect(wrapper.find('router-link-stub').attributes('to')).toBe('/provisioning/tasks/task_1')
  })

  it('shows which value the server refuses', async () => {
    const { wrapper, store } = mountForm()
    const refusal = Object.assign(new Error('Request failed with status code 400'), {
      response: { data: { error: { details: 'The Wi-Fi network name must be 1 to 32 bytes long' } } }
    })
    vi.mocked(store.addTask).mockRejectedValue(refusal)
    await submit(wrapper)
    await flushPromises()
    expect(wrapper.find('.error-message').text()).toBe('The Wi-Fi network name must be 1 to 32 bytes long')
  })

  // ginsys/shelly-manager#701: the store keeps no action failure, so a form closed while the request runs
  // must not lose it.
  it('shows a failure in the open form, and not in the app notice', async () => {
    const { wrapper, store } = mountForm()
    vi.mocked(store.addTask).mockRejectedValue(new Error('Failed to create task'))
    await submit(wrapper)
    await flushPromises()
    expect(wrapper.find('.error-message').text()).toBe('Failed to create task')
    expect(notice.value).toBeNull()
  })

  it('leaves a new form alone when the answer to a cancelled one arrives', async () => {
    const { wrapper, store } = mountForm()
    let answer: (task: unknown) => void = () => {}
    vi.mocked(store.addTask).mockImplementation(() => new Promise((resolve) => { answer = resolve }) as any)
    await submit(wrapper)
    await wrapper.find('.secondary-button').trigger('click')
    await wrapper.find('.primary-button').trigger('click')
    await wrapper.find('#password').setValue('the-next-password')
    expect(wrapper.find('.primary-button').attributes('disabled')).toBeUndefined()
    answer({ id: 'task_1' })
    await flushPromises()
    expect((wrapper.find('#password').element as HTMLInputElement).value).toBe('the-next-password')
    expect(wrapper.find('router-link-stub').exists()).toBe(false)
  })

  it('shows a failure in the app notice when the form was cancelled meanwhile', async () => {
    const { wrapper, store } = mountForm()
    let fail: (e: Error) => void = () => {}
    vi.mocked(store.addTask).mockImplementation(() => new Promise((_r, reject) => { fail = reject }) as any)
    await submit(wrapper)
    await wrapper.find('.secondary-button').trigger('click')
    expect(wrapper.find('form').exists()).toBe(false)
    fail(new Error('Failed to create task'))
    await flushPromises()
    expect(notice.value?.message).toContain('Failed to create task')
    expect(notice.value?.context?.action).toBe('Create setup task')
  })
})
