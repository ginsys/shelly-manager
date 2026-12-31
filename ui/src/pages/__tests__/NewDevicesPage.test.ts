import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { h } from 'vue'

import NewDevicesPage from '../NewDevicesPage.vue'
import { getSession } from '@/api/session'
import { getAgents, getTasks } from '@/api/provisioning'
import { listTemplates } from '@/api/templates'

// The page "New devices" (ginsys/shelly-manager#1208): one line where a Wi-Fi agent needs attention, the setup
// session, and a button to the earlier set-ups. The API is mocked: nothing leaves this machine.

vi.mock('@/api/session', () => ({
  getSession: vi.fn(),
  startSession: vi.fn(),
  stopSession: vi.fn(),
  setUp: vi.fn(),
  setUpWith: vi.fn(),
  skip: vi.fn(),
  setUpAgain: vi.fn(),
  lookAgain: vi.fn(),
}))
vi.mock('@/api/templates', () => ({ listTemplates: vi.fn() }))
vi.mock('@/api/provisioning', async (original) => ({
  ...(await original<typeof import('@/api/provisioning')>()),
  getAgents: vi.fn(),
  getTasks: vi.fn(),
}))

const NONE = 'No Wi-Fi agent is online.'
const NEVER = 'No Wi-Fi agent is online. Start one on a computer with Wi-Fi near the new devices.'
const LINK = 'Wi-Fi agents on the Admin page'
const SESSION_NONE = 'No approved agent is online.'

const agent = (more: Record<string, unknown> = {}) =>
  ({ id: 'keyed-1', name: 'shed-pi', status: 'online', version: '1', capabilities: [], lastSeen: '', enrolmentState: 'approved', ...more }) as any
const waiting = (id: string, name: string) => agent({ id, name, status: 'pending', enrolmentState: 'pending' })
const task = (id: string, status: string, more: Record<string, unknown> = {}) => ({ id, status, ...more }) as any
const running = (warnings: string[] = []) =>
  ({
    session: {
      id: 1, templateName: 'all', wifiName: 'HomeNet', loginSet: false, running: true,
      startedAt: '2026-01-02T10:00:00Z', warnings, devices: [],
    },
  }) as any
const ended = () => ({ session: { ...running().session, running: false, endedAt: '2026-01-02T10:30:00Z', endReason: 'Stopped' } })
const refused = (retryAfter?: number) => ({
  response: { status: retryAfter ? 429 : 500, data: { meta: retryAfter ? { retry_after: retryAfter } : {} } },
})

const realCreateElement = Document.prototype.createElement.bind(document)
const RouterLinkStub = { props: ['to'], render(this: any) { return h('a', { href: this.to }, this.$slots.default?.()) } }

let wrapper: VueWrapper | undefined
let visibility: DocumentVisibilityState

beforeEach(() => {
  vi.useFakeTimers()
  vi.resetAllMocks()
  vi.mocked(document.createElement).mockImplementation(((tag: string, opts?: any) => realCreateElement(tag, opts)) as any)
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  vi.mocked(listTemplates).mockResolvedValue([
    { id: 7, name: 'all', scope: 'global', base_template: true, config: { wifi: { ssid: 'HomeNet' } } },
  ] as any)
  vi.mocked(getSession).mockResolvedValue({ session: null })
  vi.mocked(getAgents).mockResolvedValue([agent()])
  vi.mocked(getTasks).mockResolvedValue([])
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

async function open() {
  wrapper = mount(NewDevicesPage, { global: { stubs: { RouterLink: RouterLinkStub } } })
  await flushPromises()
  return wrapper
}

async function pass(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await flushPromises()
}

async function setVisibility(state: DocumentVisibilityState) {
  visibility = state
  document.dispatchEvent(new Event('visibilitychange'))
  await pass(0)
}

const line = (w: VueWrapper) => w.get('[data-testid="agent-line"]')
const said = (w: VueWrapper) => line(w).text().replace(LINK, '').trim()
const earlier = (w: VueWrapper) => w.findAll('a').find((a) => a.text().startsWith('Earlier set-ups'))
const sentences = (w: VueWrapper, text: string) => w.text().split(text).length - 1

describe('New devices: the line on the Wi-Fi agents', () => {
  it('names one waiting agent and links to the card', async () => {
    vi.mocked(getAgents).mockResolvedValue([agent(), waiting('keyed-2', 'attic-pi')])
    const w = await open()
    expect(w.get('h1').text()).toBe('New devices')
    expect(said(w)).toBe('A Wi-Fi agent waits for your approval: attic-pi.')
    expect(line(w).get('a').text()).toBe(LINK)
    expect(line(w).get('a').attributes('href')).toBe('/admin#wifi-agents')
  })

  it('gives the number when several wait', async () => {
    vi.mocked(getAgents).mockResolvedValue([waiting('a', 'one'), waiting('b', 'two'), waiting('c', 'three')])
    expect(said(await open())).toBe('3 Wi-Fi agents wait for your approval.')
  })

  it('leaves out an empty name, never the id, and cuts a long one', async () => {
    vi.mocked(getAgents).mockResolvedValue([waiting('keyed-secret', '')])
    expect(said(await open())).toBe('A Wi-Fi agent waits for your approval.')
    wrapper!.unmount()
    vi.mocked(getAgents).mockResolvedValue([waiting('a', 'x'.repeat(60))])
    expect(said(await open())).toBe(`A Wi-Fi agent waits for your approval: ${'x'.repeat(40)}….`)
  })

  it('says that none is online, and on a server with none yet what to do', async () => {
    vi.mocked(getAgents).mockResolvedValue([agent({ status: 'offline' }), agent({ id: 'r', enrolmentState: 'rejected' })])
    expect(said(await open())).toBe(NONE)
    wrapper!.unmount()
    vi.mocked(getAgents).mockResolvedValue([])
    expect(said(await open())).toBe(NEVER)
  })

  it('says nothing while an agent is online, also one of a server from before enrolment', async () => {
    vi.mocked(getAgents).mockResolvedValue([agent({ enrolmentState: undefined })])
    expect(said(await open())).toBe('')
  })

  it('has its live region before the answer, and says nothing until it is there', async () => {
    vi.mocked(getAgents).mockReturnValue(new Promise(() => {}))
    const w = await open()
    expect(line(w).attributes('role')).toBe('status')
    expect(line(w).text()).toBe('')
  })

  it('takes the line away after a failed read, and the session still works', async () => {
    vi.mocked(getAgents).mockResolvedValueOnce([]).mockRejectedValue(refused())
    vi.mocked(getTasks).mockRejectedValue(refused())
    const w = await open()
    expect(said(w)).toBe(NEVER)
    await pass(300_000)
    expect(said(w)).toBe('')
    expect(w.find('[data-testid="session-start"]').exists()).toBe(true)
  })

  it('keeps what stands after the request limit, and waits as long as the answer says', async () => {
    vi.mocked(getAgents).mockResolvedValueOnce([]).mockRejectedValueOnce(refused(1800)).mockResolvedValue([agent()])
    const w = await open()
    await pass(300_000)
    expect(said(w)).toBe(NEVER)
    await pass(1_799_000)
    expect(getAgents).toHaveBeenCalledTimes(2)
    await pass(1_000)
    expect(getAgents).toHaveBeenCalledTimes(3)
    expect(said(w)).toBe('')
  })
})

describe('New devices: when the agents and tasks are read', () => {
  it('reads them once at opening, and the agents again every 5 minutes', async () => {
    await open()
    await pass(299_000)
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([1, 1])
    await pass(1_000)
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([2, 1])
  })

  it('reads the agents when the words of the session on them change, and never twice within 120 s', async () => {
    vi.mocked(getSession)
      .mockResolvedValueOnce(running())
      .mockResolvedValueOnce(running(['The agent of this session is silent.']))
      .mockResolvedValue(running())
    await open()
    await pass(119_000)
    expect(getAgents).toHaveBeenCalledTimes(1)
    await pass(1_000)
    expect(getAgents).toHaveBeenCalledTimes(2)
    await pass(120_000)
    expect(getAgents).toHaveBeenCalledTimes(2)
  })

  it('shows an agent that starts waiting and drops the line once it is approved', async () => {
    vi.mocked(getSession).mockResolvedValueOnce({ session: null }).mockResolvedValue({ session: null, agentWarning: SESSION_NONE })
    vi.mocked(getAgents)
      .mockResolvedValueOnce([agent()])
      .mockResolvedValueOnce([waiting('a', 'attic-pi')])
      .mockResolvedValue([agent()])
    const w = await open()
    // The session reads at 60 s; the agents read it asks for comes 120 s after the one at opening.
    await pass(120_000)
    expect(said(w)).toBe('A Wi-Fi agent waits for your approval: attic-pi.')
    await pass(300_000)
    expect(said(w)).toBe('')
  })

  it('reads nothing while the tab is hidden, and the agents when it comes back', async () => {
    visibility = 'hidden'
    await open()
    await pass(600_000)
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([0, 0])
    await setVisibility('visible')
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([1, 1])
    await setVisibility('hidden')
    await pass(600_000)
    expect(getAgents).toHaveBeenCalledTimes(1)
    await setVisibility('visible')
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([2, 1])
  })

  // The server lets one address make 50 such requests an hour (internal/api/middleware/security.go).
  it('makes 20 or fewer of the limited requests in an hour with a running session', async () => {
    vi.mocked(getSession).mockImplementation(async () => running())
    await open()
    await pass(3_600_000)
    expect(vi.mocked(getSession).mock.calls.length).toBeGreaterThan(300)
    expect(vi.mocked(getAgents).mock.calls.length + vi.mocked(getTasks).mock.calls.length).toBeLessThanOrEqual(20)
  })

  // A warning of a session can come and go at every read, such as the one on a Wi-Fi the agent does not see.
  it('stays under the limit when the words of a running session change at every read', async () => {
    let reads = 0
    vi.mocked(getSession).mockImplementation(async () =>
      running(reads++ % 2 ? ['The agent does not see the Wi-Fi of the template.'] : []))
    await open()
    await pass(3_599_000)
    expect([vi.mocked(getAgents).mock.calls.length, vi.mocked(getTasks).mock.calls.length]).toEqual([30, 1])
  })

  it('reads the tasks again when a running session ends', async () => {
    vi.mocked(getSession).mockResolvedValueOnce(running()).mockResolvedValue(ended() as any)
    vi.mocked(getTasks).mockResolvedValueOnce([]).mockResolvedValue([task('1', 'completed')])
    const w = await open()
    expect(earlier(w)).toBeUndefined()
    await pass(10_000)
    expect(earlier(w)!.text()).toBe('Earlier set-ups (1)')
    await pass(600_000)
    expect(getTasks).toHaveBeenCalledTimes(2)
  })
})

describe('New devices: who speaks about the agents', () => {
  it('hides the warning of the start form only while the page says that none is online', async () => {
    vi.mocked(getSession).mockResolvedValue({ session: null, agentWarning: SESSION_NONE })
    vi.mocked(getAgents).mockResolvedValue([])
    const w = await open()
    expect(sentences(w, SESSION_NONE)).toBe(0)
    wrapper!.unmount()
    vi.mocked(getAgents).mockResolvedValue([agent({ enrolmentState: 'legacy' })])
    expect(sentences(await open(), SESSION_NONE)).toBe(1)
  })

  it('never hides that the agent needs an update, also with an older read of the agents', async () => {
    const update = 'The agent needs an update before it can run a session.'
    vi.mocked(getSession).mockResolvedValue({ session: null, agentWarning: update })
    vi.mocked(getAgents).mockResolvedValue([])
    const w = await open()
    expect(said(w)).toBe(NEVER)
    expect(sentences(w, update)).toBe(1)
  })

  it('does the same in a running session, and keeps the other warnings', async () => {
    vi.mocked(getSession).mockResolvedValue(running([SESSION_NONE, 'The agent of this session is silent.']))
    vi.mocked(getAgents).mockResolvedValue([])
    const w = await open()
    expect(sentences(w, SESSION_NONE)).toBe(0)
    expect(w.text()).toContain('The agent of this session is silent.')
  })
})

describe('New devices: earlier set-ups', () => {
  it('says how many there are and how many failed, not counting an end nobody saw', async () => {
    vi.mocked(getTasks).mockResolvedValue([
      task('1', 'completed'),
      task('2', 'failed', { error: 'no join' }),
      task('3', 'failed', { error: 'canceled' }),
      task('4', 'failed', { result: { not_known: true } }),
    ])
    const link = earlier(await open())!
    expect(link.text()).toBe('Earlier set-ups (4, 2 failed)')
    expect(link.attributes('href')).toBe('/provisioning/tasks')
  })

  it('has no button with no set-up, and one without numbers after a failed read', async () => {
    expect(earlier(await open())).toBeUndefined()
    wrapper!.unmount()
    vi.mocked(getTasks).mockRejectedValue(refused())
    expect(earlier(await open())!.text()).toBe('Earlier set-ups')
  })

  it('asks for the tasks once more after the request limit', async () => {
    vi.mocked(getTasks).mockRejectedValueOnce(refused(600)).mockResolvedValue([task('1', 'completed')])
    const w = await open()
    await pass(600_000)
    expect(earlier(w)!.text()).toBe('Earlier set-ups (1)')
    expect(getTasks).toHaveBeenCalledTimes(2)
  })
})
