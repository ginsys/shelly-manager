import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import PageSettingsCard from '../PageSettingsCard.vue'
import { getPageSettings, resetPageSetting, setPageSetting, type PageSetting } from '@/api/admin'

// ginsys/shelly-manager#1201: the settings that a person can change. Nothing leaves the test.
vi.mock('@/api/admin', () => ({ getPageSettings: vi.fn(), setPageSetting: vi.fn(), resetPageSetting: vi.fn() }))
enableAutoUnmount(afterEach)

const read = vi.mocked(getPageSettings)
const write = vi.mocked(setPageSetting)
const remove = vi.mocked(resetPageSetting)

const answer = (networks: Partial<PageSetting> = {}, level: Partial<PageSetting> = {}, several = false) => ({
  several_servers: several,
  settings: [
    { name: 'discovery.networks', value: '192.0.2.0/24', origin: 'default', ...networks },
    { name: 'discovery.timeout', value: '5', origin: 'default' },
    { name: 'logging.level', value: 'info', origin: 'default', ...level },
  ] as PageSetting[],
})

// The shared test setup answers document.createElement('a') with a plain object, which Vue cannot render.
const realCreateElement = Document.prototype.createElement.bind(document)

beforeEach(() => {
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  read.mockReset()
  write.mockReset()
  remove.mockReset()
})

async function open(stored = answer()) {
  read.mockResolvedValue(stored)
  const card = mount(PageSettingsCard)
  await flushPromises()
  return card
}

type Card = Awaited<ReturnType<typeof open>>
const row = (card: Card, name: string) => card.find(`[data-testid="page-setting-${name}"]`)
const has = (card: Card, name: string, id: string) => row(card, name).find(`[data-testid="${id}"]`).exists()
const text = (card: Card, name: string, id: string) => row(card, name).find(`[data-testid="${id}"]`).text()
const press = async (card: Card, name: string, id: string) => {
  await row(card, name).find(`[data-testid="${id}"]`).trigger('click')
  await flushPromises()
}

describe('PageSettingsCard', () => {
  it('shows a default with Change only', async () => {
    const card = await open()
    expect(card.findAll('h2').map(h => h.text())).toEqual(['Search for devices', 'Log'])
    expect(text(card, 'discovery.networks', 'value')).toBe('192.0.2.0/24')
    expect(text(card, 'discovery.timeout', 'value')).toBe('5 seconds')
    expect(text(card, 'logging.level', 'from')).toBe('Default')
    expect(has(card, 'logging.level', 'change')).toBe(true)
    expect(has(card, 'logging.level', 'reset')).toBe(false)
  })

  it.each([
    ['file', undefined, '🔒 Fixed by the settings file'],
    ['variable', 'SHELLY_LOGGING_LEVEL', '🔒 Fixed by the variable SHELLY_LOGGING_LEVEL'],
    ['secret_file', 'X_FILE', '🔒 Fixed by the secret file that X_FILE names'],
  ] as const)('shows a value fixed by %s with a lock and no button', async (origin, variable, says) => {
    const card = await open(answer({}, { origin, variable, page_value_unused: true }))
    expect(text(card, 'logging.level', 'from')).toBe(says)
    expect(has(card, 'logging.level', 'change')).toBe(false)
    expect(has(card, 'logging.level', 'reset')).toBe(false)
    expect(text(card, 'logging.level', 'unused')).toBe('A value set on this page is stored and not used.')
    // The note under a card is for who can change it: the Log card has none, the other one has.
    expect(card.findAll('[data-testid="card-note"]')).toHaveLength(1)
  })

  it('says none for an empty list and names other servers only where more can run', async () => {
    expect(text(await open(answer({ value: '' })), 'discovery.networks', 'value')).toBe('none')
    expect((await open()).text()).not.toContain('Another server')
    expect((await open(answer({}, {}, true))).text()).toContain('takes a new level over within a few seconds')
  })

  it('saves what is typed, says so to the page and offers the way back', async () => {
    const card = await open()
    await press(card, 'discovery.networks', 'change')
    await card.find('input').setValue('198.51.100.0/24')
    write.mockResolvedValue(answer({ value: '198.51.100.0/24', origin: 'set_on_page' }))
    await card.find('form').trigger('submit')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('discovery.networks', '198.51.100.0/24')
    expect(text(card, 'discovery.networks', 'from')).toBe('Set on this page')
    expect(card.emitted('changed')).toHaveLength(1)

    remove.mockResolvedValue(answer())
    await press(card, 'discovery.networks', 'reset')
    expect(remove).toHaveBeenCalledWith('discovery.networks')
    expect(text(card, 'discovery.networks', 'from')).toBe('Default')
  })

  it('keeps what was typed and shows the refusal of the server', async () => {
    const card = await open()
    await press(card, 'discovery.networks', 'change')
    await card.find('input').setValue('x')
    write.mockRejectedValue(Object.assign(new Error('"x" is not a network'), { refused: true }))
    await card.find('form').trigger('submit')
    await flushPromises()
    expect(text(card, 'discovery.networks', 'save-error')).toBe('Not saved: "x" is not a network')
    expect((card.find('input').element as HTMLInputElement).value).toBe('x')
    await press(card, 'discovery.networks', 'cancel')
    expect(has(card, 'discovery.networks', 'change')).toBe(true)
  })

  it('says not confirmed where no answer refused the change, and what counts now', async () => {
    const card = await open()
    await press(card, 'logging.level', 'change')
    write.mockRejectedValue(new Error('Network Error'))
    read.mockResolvedValue(answer({}, { value: 'debug', origin: 'set_on_page' }))
    await card.find('form').trigger('submit')
    await flushPromises()
    expect(text(card, 'logging.level', 'save-error')).toBe(
      'Saving was not confirmed: Network Error. The server uses debug now.')
    read.mockRejectedValue(new Error('down'))
    await card.find('form').trigger('submit')
    await flushPromises()
    expect(text(card, 'logging.level', 'save-error')).toBe(
      'Saving was not confirmed: Network Error. The value in use could not be read.')
  })

  it('takes the editor away where the setting is fixed by now', async () => {
    const card = await open()
    await press(card, 'logging.level', 'change')
    write.mockRejectedValue(Object.assign(new Error('fixed'), { refused: true }))
    read.mockResolvedValue(answer({}, { origin: 'file' }))
    await card.find('form').trigger('submit')
    await flushPromises()
    expect(card.find('form').exists()).toBe(false)
    expect(text(card, 'logging.level', 'from')).toBe('🔒 Fixed by the settings file')
    expect(text(card, 'logging.level', 'save-error')).toBe('Not saved: fixed')
  })

  it('takes no typing while it saves', async () => {
    const card = await open()
    await press(card, 'discovery.timeout', 'change')
    write.mockReturnValue(new Promise(() => {}))
    await card.find('form').trigger('submit')
    expect(card.find('input').attributes('disabled')).toBeDefined()
  })

  it('offers the four levels', async () => {
    const card = await open()
    await press(card, 'logging.level', 'change')
    expect(card.findAll('option').map(o => o.text())).toEqual(['debug', 'info', 'warn', 'error'])
  })

  it('says that the settings could not be read, and reads again', async () => {
    read.mockRejectedValueOnce(new Error('down'))
    const card = mount(PageSettingsCard)
    await flushPromises()
    expect(card.find('[data-testid="settings-load-error"]').text()).toContain('could not be read: down')
    read.mockResolvedValue(answer())
    await card.find('[data-testid="settings-retry"]').trigger('click')
    await flushPromises()
    expect(text(card, 'logging.level', 'value')).toBe('info')
  })
})
