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
    expect(w.findAll('th.group').map(th => th.text())).toEqual(['Server', 'Logging', 'Router'])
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

  it('names what changed since the start', async () => {
    get.mockResolvedValue(answer([
      setting('security.admin_api_key', 'Security', 'set', 'changed_on_page'),
      setting('metrics.enabled', 'Metrics', 'no', 'changed_while_running')
    ]) as never)
    const w = await card()

    expect(w.text()).toContain('changed on the Admin page, until the server restarts')
    expect(w.text()).toContain('changed while the server runs, until restart')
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
})
