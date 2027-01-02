import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import ConfigurationCard from '../ConfigurationCard.vue'
import api from '@/api/client'

vi.mock('@/api/client', () => ({ default: { get: vi.fn() } }))

const get = vi.mocked(api.get)

const setting = (name: string, group: string, value: string, origin: string, variable?: string) =>
  ({ name, group, value, origin, variable })

const answer = (settings: unknown[]) => ({
  data: { success: true, data: { settings_file: '/etc/shelly-manager/shelly-manager.yaml', settings } }
})

async function card() {
  const w = mount(ConfigurationCard, { props: { reload: 0 } })
  await flushPromises()
  return w
}

describe('ConfigurationCard', () => {
  beforeEach(() => {
    get.mockReset()
  })

  it('shows the settings file and each setting under its group, with where it came from', async () => {
    get.mockResolvedValue(answer([
      setting('server.port', 'Server', '8080', 'default'),
      setting('server.host', 'Server', '192.0.2.10', 'file'),
      setting('logging.level', 'Logging', 'warn', 'variable', 'SHELLY_LOGGING_LEVEL'),
      setting('router.api_key', 'Router', 'set', 'secret_file', 'SHELLY_ROUTER_API_KEY_FILE')
    ]) as never)
    const w = await card()

    expect(get).toHaveBeenCalledWith('/admin/configuration')
    expect(w.text()).toContain('Settings file: /etc/shelly-manager/shelly-manager.yaml')
    // What is not at its default comes first; the group of server.port stands again among the defaults.
    expect(w.findAll('th.group').map(th => th.text())).toEqual(['Server', 'Logging', 'Router', 'Server'])
    const cells = (name: string) => w.get(`[data-testid="setting-${name}"]`).findAll('td').map(td => td.text())
    expect(cells('server.port')).toEqual(['server.port', '8080', 'default'])
    expect(cells('server.host')).toEqual(['server.host', '192.0.2.10', 'settings file'])
    expect(cells('logging.level')).toEqual(['logging.level', 'warn', 'variable SHELLY_LOGGING_LEVEL'])
    expect(cells('router.api_key')).toEqual(['router.api_key', 'set', 'secret file (SHELLY_ROUTER_API_KEY_FILE)'])
  })

  it('marks a row that does not come from the default', async () => {
    get.mockResolvedValue(answer([
      setting('server.port', 'Server', '8080', 'default'),
      setting('server.host', 'Server', '192.0.2.10', 'file')
    ]) as never)
    const w = await card()

    expect(w.get('[data-testid="setting-server.port"]').classes()).not.toContain('changed')
    expect(w.get('[data-testid="setting-server.host"]').classes()).toContain('changed')
  })

  it('shows what is not at its default, folds the rest and loses no setting', async () => {
    get.mockResolvedValue(answer([
      setting('server.port', 'Server', '8080', 'default'),
      setting('server.host', 'Server', '192.0.2.10', 'file'),
      setting('logging.level', 'Logging', 'info', 'default')
    ]) as never)
    const w = await card()
    const folded = w.get('details')

    expect(folded.attributes('open')).toBeUndefined()
    expect(folded.get('summary').text()).toBe('At their default (2)')
    expect(folded.find('[data-testid="setting-server.port"]').exists()).toBe(true)
    expect(folded.find('[data-testid="setting-logging.level"]').exists()).toBe(true)
    expect(folded.find('[data-testid="setting-server.host"]').exists()).toBe(false)
    expect(w.get('h3').text()).toBe('Not at their default (1)')
    expect(w.findAll('[data-testid^="setting-"]')).toHaveLength(3)
  })

  it('names what changed since the start', async () => {
    get.mockResolvedValue(answer([
      setting('security.admin_api_key', 'Security', 'set', 'changed_on_page'),
      setting('metrics.enabled', 'Metrics', 'no', 'changed_while_running'),
      setting('discovery.timeout', 'Discovery', '9', 'set_on_page')
    ]) as never)
    const w = await card()

    expect(w.get('[data-testid="setting-discovery.timeout"]').text()).toContain('set on this page')
    expect(w.text()).toContain('changed on the Admin page, until the server restarts')
    expect(w.text()).toContain('changed while the server runs, until restart')
  })

  it('says that the values set on the page could not be read, and still shows the rows', async () => {
    const rows = [setting('logging.level', 'Logging', 'info', 'default')]
    get.mockResolvedValue(answer(rows) as never)
    expect((await card()).find('[data-testid="page-values-unread"]').exists()).toBe(false)

    const unread = answer(rows)
    Object.assign(unread.data.data, { page_values_unread: true })
    get.mockResolvedValue(unread as never)
    const w = await card()
    expect(w.get('[data-testid="page-values-unread"]').text()).toBe('The values set on this page could not be read, '
      + 'so a search network, search time or log level shown as default may be another value now.')
    expect(w.findAll('[data-testid^="setting-"]')).toHaveLength(1)
  })

  it('says why it shows nothing', async () => {
    get.mockRejectedValue(new Error('Network Error'))
    const w = await card()

    expect(w.get('[data-testid="configuration-error"]').text())
      .toBe('The configuration could not be read: Network Error')
    expect(w.find('table').exists()).toBe(false)
  })

  it('reads again when the page raises reload', async () => {
    get.mockResolvedValue(answer([]) as never)
    const w = await card()
    await w.setProps({ reload: 1 })

    expect(get).toHaveBeenCalledTimes(2)
  })

  it('keeps the newest reading when an older one answers late', async () => {
    let answerFirst: (value: never) => void = () => {}
    get.mockReturnValueOnce(new Promise<never>(resolve => { answerFirst = resolve }))
    get.mockResolvedValue(answer([setting('server.port', 'Server', '8081', 'default')]) as never)
    const w = await card()
    await w.setProps({ reload: 1 })
    await flushPromises()
    answerFirst(answer([setting('server.port', 'Server', '8080', 'default')]) as never)
    await flushPromises()

    expect(w.get('[data-testid="setting-server.port"]').text()).toContain('8081')
  })

  it('keeps the newest reading when an older one fails late', async () => {
    let failFirst: (reason: Error) => void = () => {}
    get.mockReturnValueOnce(new Promise<never>((_, reject) => { failFirst = reject }))
    get.mockResolvedValue(answer([setting('server.port', 'Server', '8081', 'default')]) as never)
    const w = await card()
    await w.setProps({ reload: 1 })
    await flushPromises()
    failFirst(new Error('Network Error'))
    await flushPromises()

    expect(w.find('[data-testid="configuration-error"]').exists()).toBe(false)
    expect(w.find('[data-testid="setting-server.port"]').exists()).toBe(true)
  })
})
