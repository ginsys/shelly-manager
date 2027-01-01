import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { h } from 'vue'

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '7' } }),
}))

vi.mock('@/api/passwords', () => ({ getPasswordsToEnter: vi.fn() }))

import NotificationChannelDetailPage from '../NotificationChannelDetailPage.vue'
import { useNotificationsStore } from '@/stores/notifications'
import { getPasswordsToEnter } from '@/api/passwords'

// ginsys/shelly-manager#783: edit a channel's config from the channel page. The read config is what the server
// sends (internal/notification/config_secrets.go): `url`, `webhook_url` and `headers` masked whole and `secret`
// by the key rule, each as the placeholder. The server takes a placeholder back as "keep the stored value", so
// a credential the user left alone goes back as the placeholder and one they typed goes as typed. No request
// is made: the store action is a spy.

const MASK = '********'
const RouterLinkStub = { props: ['to'], render(this: any) { return h('a', this.$slots.default?.()) } }
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(getPasswordsToEnter).mockReset()
  vi.mocked(getPasswordsToEnter).mockResolvedValue({ places: [], storedReadable: false })
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
})
afterEach(() => {
  vi.restoreAllMocks()
})

const base = {
  id: '7', name: 'Ops hook', enabled: true, description: 'Pages the on-call',
  createdAt: '2026-11-01T00:00:00Z', updatedAt: '2026-11-01T00:00:00Z',
}
const webhook = {
  ...base, type: 'webhook',
  config: { url: MASK, method: 'PUT', headers: MASK, secret: MASK, template: '{"text":"x"}', timeout: 10, retries: 5 },
}
const slack = { ...base, type: 'slack', config: { webhook_url: MASK, channel: '#ops', username: 'shelly' } }
const email = { ...base, type: 'email', config: { recipients: ['ops@example.com', 'oncall@example.com'], subject: 'Alert' } }

async function mountEdit(channel: Record<string, unknown>) {
  const wrapper = mount(NotificationChannelDetailPage, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { notifications: { currentChannel: channel, channelsError: '' } } })],
      stubs: { 'router-link': RouterLinkStub },
    },
  })
  const store = useNotificationsStore()
  vi.mocked(store.saveChannel).mockResolvedValue(undefined as any)
  await flushPromises()
  return { wrapper, store }
}

const field = (wrapper: any, id: string) => wrapper.find(`[data-testid="${id}"]`)

async function openEdit(wrapper: any) {
  await field(wrapper, 'channel-edit').trigger('click')
}
async function save(wrapper: any) {
  await wrapper.find('form').trigger('submit')
  await flushPromises()
}

describe('NotificationChannelDetailPage edit form', () => {
  it('opens with the plain fields filled and every stored credential kept, without its input', async () => {
    const { wrapper } = await mountEdit(webhook)
    expect(wrapper.find('form').exists()).toBe(false)
    await openEdit(wrapper)

    expect((field(wrapper, 'channel-webhook-method').element as HTMLSelectElement).value).toBe('PUT')
    for (const slot of ['url', 'headers', 'secret']) {
      expect((field(wrapper, `channel-keep-${slot}`).element as HTMLInputElement).checked).toBe(true)
    }
    // A kept slot is not rendered: a hidden required input would block the browser's submit.
    expect(field(wrapper, 'channel-webhook-url').exists()).toBe(false)
    expect(field(wrapper, 'channel-webhook-secret').exists()).toBe(false)
    expect(field(wrapper, 'channel-header-name').exists()).toBe(false)
    expect(wrapper.find('form').text()).not.toContain(MASK)
    // The type is shown and cannot change.
    expect(field(wrapper, 'channel-type').exists()).toBe(false)
  })

  it('sends the placeholder for every credential the user left alone, and posts with no required input present', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    expect(wrapper.find('form').element.querySelectorAll('[required]').length).toBe(0)
    await field(wrapper, 'channel-webhook-method').setValue('PATCH')
    await save(wrapper)

    expect(store.saveChannel).toHaveBeenCalledTimes(1)
    expect(store.saveChannel).toHaveBeenCalledWith('7', {
      id: '7', name: 'Ops hook', type: 'webhook', enabled: true, description: 'Pages the on-call',
      createdAt: '2026-11-01T00:00:00Z', updatedAt: '2026-11-01T00:00:00Z',
      config: { url: MASK, method: 'PATCH', headers: MASK, secret: MASK, template: '{"text":"x"}', timeout: 10, retries: 5 },
    })
  })

  it('sends a typed URL and secret as typed and keeps the headers', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-url').setValue(false)
    await field(wrapper, 'channel-webhook-url').setValue('https://hooks.example.com/new')
    await field(wrapper, 'channel-keep-secret').setValue(false)
    await field(wrapper, 'channel-webhook-secret').setValue('new-signing-secret')
    await save(wrapper)

    const sent = vi.mocked(store.saveChannel).mock.calls[0][1]
    expect(sent.config).toMatchObject({ url: 'https://hooks.example.com/new', secret: 'new-signing-secret', headers: MASK })
  })

  it('replaces the headers with the rows typed when keep is turned off', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-headers').setValue(false)
    await field(wrapper, 'channel-header-name').setValue('Authorization')
    await field(wrapper, 'channel-header-value').setValue('Bearer new')
    await save(wrapper)

    const sent = vi.mocked(store.saveChannel).mock.calls[0][1]
    expect(sent.config.headers).toEqual({ Authorization: 'Bearer new' })
    expect(sent.config.url).toBe(MASK)
  })

  it('replaces the headers with an empty list as no headers key', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-headers').setValue(false)
    await save(wrapper)

    const sent = vi.mocked(store.saveChannel).mock.calls[0][1]
    expect(sent.config).not.toHaveProperty('headers')
  })

  it('edits a slack channel: the webhook URL is kept, the plain fields are sent as typed', async () => {
    const { wrapper, store } = await mountEdit(slack)
    await openEdit(wrapper)
    expect((field(wrapper, 'channel-slack-channel').element as HTMLInputElement).value).toBe('#ops')
    expect(field(wrapper, 'channel-slack-url').exists()).toBe(false)
    await field(wrapper, 'channel-slack-channel').setValue('#alerts')
    await save(wrapper)

    expect(vi.mocked(store.saveChannel).mock.calls[0][1].config).toEqual({
      webhook_url: MASK, channel: '#alerts', username: 'shelly',
    })
  })

  it('edits an email channel with its recipients filled one per line', async () => {
    const { wrapper, store } = await mountEdit(email)
    await openEdit(wrapper)
    expect((field(wrapper, 'channel-recipients').element as HTMLTextAreaElement).value).toBe('ops@example.com\noncall@example.com')
    await field(wrapper, 'channel-recipients').setValue('new@example.com')
    await save(wrapper)

    expect(vi.mocked(store.saveChannel).mock.calls[0][1].config).toEqual({ recipients: ['new@example.com'], subject: 'Alert' })
  })

  it('shows the server\'s reason in the form, keeps what was typed and stays in edit mode', async () => {
    const { wrapper, store } = await mountEdit(email)
    vi.mocked(store.saveChannel).mockRejectedValue(
      new Error('invalid channel configuration: email config must have at least one recipient')
    )
    await openEdit(wrapper)
    await field(wrapper, 'channel-recipients').setValue('')
    await field(wrapper, 'channel-subject').setValue('Typed subject')
    await save(wrapper)

    const error = wrapper.find('form [data-testid="channel-save-error"]')
    expect(error.text()).toBe('invalid channel configuration: email config must have at least one recipient')
    expect((field(wrapper, 'channel-subject').element as HTMLInputElement).value).toBe('Typed subject')
  })

  // The URL input is `required`, as in the create form: the browser stops an empty one before save() runs. A
  // blank one passes that check, is sent empty and the server says why.
  it('leaves an empty URL to the browser and a blank one to the server', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    vi.mocked(store.saveChannel).mockRejectedValue(new Error('invalid channel configuration: webhook config must have a URL'))
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-url').setValue(false)
    const form = wrapper.find('form').element as HTMLFormElement
    expect(form.checkValidity()).toBe(false)
    form.requestSubmit()
    await flushPromises()
    expect(store.saveChannel).not.toHaveBeenCalled()

    await field(wrapper, 'channel-webhook-url').setValue('   ')
    expect(form.checkValidity()).toBe(true)
    await save(wrapper)
    expect(vi.mocked(store.saveChannel).mock.calls[0][1].config.url).toBe('')
    expect(field(wrapper, 'channel-save-error').text()).toBe('invalid channel configuration: webhook config must have a URL')
  })

  it('refuses two headers of one name and posts nothing', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-headers').setValue(false)
    await field(wrapper, 'channel-add-header').trigger('click')
    const names = wrapper.findAll('[data-testid="channel-header-name"]')
    await names[0].setValue('X-Team')
    await names[1].setValue('x-team')
    await save(wrapper)

    expect(store.saveChannel).not.toHaveBeenCalled()
    expect(field(wrapper, 'channel-save-error').text()).toBe('Header x-team appears twice')
  })

  // setChannelEnabled reads the channel and PUTs its whole config back, so one that runs while a save is
  // pending can send the old config after the save and undo it.
  it('cannot enable or disable the channel while a save is pending', async () => {
    const { wrapper, store } = await mountEdit(email)
    let finish: () => void = () => {}
    vi.mocked(store.saveChannel).mockReturnValue(new Promise<any>((resolve) => { finish = () => resolve(undefined) }))
    await openEdit(wrapper)
    await save(wrapper)

    const toggle = field(wrapper, 'channel-toggle')
    expect((toggle.element as HTMLButtonElement).disabled).toBe(true)
    await toggle.trigger('click')
    expect(store.setChannelEnabled).not.toHaveBeenCalled()

    finish()
    await flushPromises()
    expect((field(wrapper, 'channel-toggle').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('leaves edit mode after a save', async () => {
    const { wrapper } = await mountEdit(email)
    await openEdit(wrapper)
    await save(wrapper)
    expect(wrapper.find('form').exists()).toBe(false)
    expect(field(wrapper, 'channel-edit').exists()).toBe(true)
  })

  it('Cancel restores the read view and sends nothing, and a typed credential does not come back', async () => {
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-keep-secret').setValue(false)
    await field(wrapper, 'channel-webhook-secret').setValue('typed-then-cancelled')
    await field(wrapper, 'channel-edit-cancel').trigger('click')

    expect(store.saveChannel).not.toHaveBeenCalled()
    expect(wrapper.find('form').exists()).toBe(false)

    await openEdit(wrapper)
    expect((field(wrapper, 'channel-keep-secret').element as HTMLInputElement).checked).toBe(true)
    expect(field(wrapper, 'channel-webhook-secret').exists()).toBe(false)
    expect(wrapper.html()).not.toContain('typed-then-cancelled')
  })

  it('does not offer to keep a credential the channel does not store', async () => {
    const { wrapper, store } = await mountEdit({ ...webhook, config: { url: MASK, method: 'POST' } })
    await openEdit(wrapper)
    expect(field(wrapper, 'channel-keep-headers').exists()).toBe(false)
    expect(field(wrapper, 'channel-keep-secret').exists()).toBe(false)
    expect(field(wrapper, 'channel-webhook-secret').exists()).toBe(true)
    await save(wrapper)

    expect(vi.mocked(store.saveChannel).mock.calls[0][1].config).toEqual({ url: MASK, method: 'POST' })
  })
})

// ginsys/shelly-manager#1220: a credential whose saved value is gone reads as the same placeholder as a
// stored one. The list of passwords to enter again says which it is.
describe('a channel with lost values', () => {
  const lose = (...fields: string[]) => vi.mocked(getPasswordsToEnter)
    .mockResolvedValue({ places: [{ kind: 'channel', id: 7, name: 'Ops hook', missing: [], fields }], storedReadable: false })
  const sentConfig = (store: any) => vi.mocked(store.saveChannel).mock.calls[0][1]
  const lost = { ...webhook, config: { ...webhook.config, template: 'enc:lost' } }

  it('shows each as not saved, and with nothing typed sends back what was read, without the lost text', async () => {
    lose('headers', 'secret', 'template', 'url')
    const { wrapper, store } = await mountEdit(lost)
    await openEdit(wrapper)

    for (const slot of ['url', 'headers', 'secret']) {
      expect(field(wrapper, `channel-lost-${slot}`).text()).toBe('Not saved here. Type it again.')
      expect(field(wrapper, `channel-keep-${slot}`).exists()).toBe(false)
    }
    expect((field(wrapper, 'channel-webhook-url').element as HTMLInputElement).value).toBe('')
    expect(wrapper.find('form').element.querySelectorAll('[required]').length).toBe(0)
    await save(wrapper)

    expect(sentConfig(store).config).toEqual({ url: MASK, method: 'PUT', headers: MASK, secret: MASK, timeout: 10, retries: 5 })
    // Read again, for what the save ended.
    expect(getPasswordsToEnter).toHaveBeenCalledTimes(2)
  })

  it('sends a typed value in place of a lost one', async () => {
    lose('url', 'secret')
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-webhook-url').setValue('https://hooks.example.com/new')
    await field(wrapper, 'channel-webhook-secret').setValue('new-signing-secret')
    await save(wrapper)

    expect(sentConfig(store).config).toMatchObject({
      url: 'https://hooks.example.com/new', secret: 'new-signing-secret', headers: MASK,
    })
  })

  it('drops lost headers and a lost secret on request, and no required value', async () => {
    lose('headers', 'secret', 'url')
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    expect(field(wrapper, 'channel-drop-url').exists()).toBe(false)
    for (const [slot, words] of [['headers', 'Remove these headers'], ['secret', 'Remove this secret']]) {
      expect(field(wrapper, `channel-drop-${slot}`).text()).toBe(words)
      await field(wrapper, `channel-drop-${slot}`).trigger('click')
      expect(field(wrapper, `channel-drop-${slot}`).exists()).toBe(false)
      expect(field(wrapper, `channel-lost-${slot}`).text()).toBe('Removed when you save.')
    }
    await save(wrapper)

    expect(sentConfig(store).config).toEqual({ url: MASK, method: 'PUT', template: '{"text":"x"}', timeout: 10, retries: 5 })
  })

  it('sends what is typed after a lost value was removed, and then says nothing of removing', async () => {
    lose('headers', 'secret')
    const { wrapper, store } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-drop-headers').trigger('click')
    await field(wrapper, 'channel-drop-secret').trigger('click')
    await field(wrapper, 'channel-header-name').setValue('X-Made-Up')
    await field(wrapper, 'channel-header-value').setValue('made-up')
    await field(wrapper, 'channel-webhook-secret').setValue('new-signing-secret')
    expect(field(wrapper, 'channel-lost-headers').exists()).toBe(false)
    expect(field(wrapper, 'channel-lost-secret').exists()).toBe(false)
    await save(wrapper)

    expect(sentConfig(store).config).toMatchObject({ headers: { 'X-Made-Up': 'made-up' }, secret: 'new-signing-secret' })
  })

  it('shows no mask and no mark for a lost value before Edit', async () => {
    lose('URL', 'recipients', 'subject')
    const { wrapper } = await mountEdit({
      ...webhook,
      config: { URL: MASK, method: 'PUT', subject: 'enc:lost', recipients: ['ops@example.com', 'enc:lost'], secret: MASK },
    })

    expect(JSON.parse(wrapper.get('pre').text())).toEqual({
      URL: 'Not saved here.', method: 'PUT', subject: 'Not saved here.',
      recipients: ['ops@example.com', 'Not saved here.'], secret: MASK,
    })
  })

  it('offers no removal while a replacement is typed', async () => {
    lose('headers', 'secret')
    const { wrapper } = await mountEdit(webhook)
    await openEdit(wrapper)
    await field(wrapper, 'channel-header-value').setValue('made-up')
    await field(wrapper, 'channel-webhook-secret').setValue('new-signing-secret')

    expect(field(wrapper, 'channel-drop-headers').exists()).toBe(false)
    expect(field(wrapper, 'channel-drop-secret').exists()).toBe(false)
  })

  it('knows a lost slot whose name the channel holds in capitals', async () => {
    lose('URL', 'Secret')
    const { url, secret, ...rest } = webhook.config
    const { wrapper, store } = await mountEdit({ ...webhook, config: { ...rest, URL: url, Secret: secret } })
    await openEdit(wrapper)
    expect(field(wrapper, 'channel-lost-url').exists()).toBe(true)
    expect(field(wrapper, 'channel-lost-secret').exists()).toBe(true)
    await save(wrapper)

    expect(sentConfig(store).config).toMatchObject({ url: MASK, secret: MASK })
  })

  it('does the same for the address of a Slack channel', async () => {
    lose('webhook_url')
    const { wrapper, store } = await mountEdit(slack)
    await openEdit(wrapper)
    expect(field(wrapper, 'channel-lost-webhook_url').exists()).toBe(true)
    await save(wrapper)

    expect(sentConfig(store).config.webhook_url).toBe(MASK)
  })

  it('shows the other recipients without the mark, and an untouched box keeps the list as read', async () => {
    const recipients = ['ops@example.com', 'enc:lost']
    lose('recipients')
    const { wrapper, store } = await mountEdit({ ...email, config: { recipients } })
    await openEdit(wrapper)
    expect((field(wrapper, 'channel-recipients').element as HTMLTextAreaElement).value).toBe('ops@example.com')
    expect(field(wrapper, 'channel-lost-recipients').exists()).toBe(true)
    await save(wrapper)

    expect(sentConfig(store).config).toEqual({ recipients })
  })

  it('replaces the list with what a changed box holds', async () => {
    lose('recipients')
    const { wrapper, store } = await mountEdit({ ...email, config: { recipients: ['enc:lost'] } })
    // The subject alone can be saved: the untouched box sends the lost list back.
    await openEdit(wrapper)
    await field(wrapper, 'channel-subject').setValue('New subject')
    await save(wrapper)
    expect(sentConfig(store).config).toEqual({ recipients: ['enc:lost'], subject: 'New subject' })
    vi.mocked(store.saveChannel).mockClear()
    await openEdit(wrapper)
    expect(field(wrapper, 'channel-recipients').attributes('required')).toBeUndefined()
    await field(wrapper, 'channel-recipients').setValue('night@example.com')
    await save(wrapper)

    expect(sentConfig(store).config).toEqual({ recipients: ['night@example.com'] })
  })

  // The subject, and a Slack channel and user name, are not masked: a lost one reads as the mark.
  const lostTexts = [
    { channel: email, slots: ['subject'], box: { subject: 'channel-subject' } },
    { channel: slack, slots: ['channel', 'username'], box: { channel: 'channel-slack-channel', username: 'channel-slack-username' } },
  ]
  for (const { channel, slots, box } of lostTexts) {
    const config = { ...channel.config, ...Object.fromEntries(slots.map((slot) => [slot, 'enc:lost'])) }
    const boxOf = (wrapper: any, slot: string) => field(wrapper, (box as Record<string, string>)[slot])

    it(`keeps a lost ${slots.join(' and ')} while nothing is typed, and shows an empty box`, async () => {
      lose(...slots)
      const { wrapper, store } = await mountEdit({ ...channel, config })
      await openEdit(wrapper)

      for (const slot of slots) {
        expect((boxOf(wrapper, slot).element as HTMLInputElement).value).toBe('')
        expect(field(wrapper, `channel-lost-${slot}`).text()).toBe('Not saved here. Type it again.')
      }
      await save(wrapper)

      expect(sentConfig(store).config).toEqual(config)
    })

    it(`sends a typed ${slots.join(' and ')}, and removes an emptied one`, async () => {
      for (const typed of ['made-up', '  ']) {
        lose(...slots)
        const { wrapper, store } = await mountEdit({ ...channel, config })
        await openEdit(wrapper)
        for (const slot of slots) {
          await boxOf(wrapper, slot).setValue('x')
          await boxOf(wrapper, slot).setValue(typed)
          expect(field(wrapper, `channel-lost-${slot}`).text())
            .toBe(typed.trim() ? 'Not saved here. Type it again.' : 'Removed when you save.')
        }
        // A channel read again while the form is open does not bring the lost value back.
        store.currentChannel = { ...store.currentChannel!, config: { ...config } }
        await flushPromises()
        await save(wrapper)

        for (const slot of slots) expect(sentConfig(store).config[slot]).toBe(typed.trim() || undefined)
      }
    })
  }

  it('says that it could not check, and offers the form as before', async () => {
    vi.mocked(getPasswordsToEnter).mockRejectedValue(new Error('no answer'))
    const { wrapper } = await mountEdit(webhook)
    await openEdit(wrapper)

    expect(field(wrapper, 'lost-unknown').text()).toBe('Could not check which passwords are missing here.')
    expect(field(wrapper, 'channel-keep-url').exists()).toBe(true)
  })

  it('shows nothing new where nothing of this channel is lost', async () => {
    vi.mocked(getPasswordsToEnter)
      .mockResolvedValue({ places: [{ kind: 'channel', id: 8, name: 'other', missing: ['address'], fields: ['url'] }], storedReadable: false })
    const { wrapper } = await mountEdit(webhook)
    await openEdit(wrapper)

    expect(field(wrapper, 'lost-unknown').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Not saved here')
    expect(field(wrapper, 'channel-keep-url').exists()).toBe(true)
  })
})
