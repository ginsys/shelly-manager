import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// A person makes one file of all devices and templates, and reads one back in (ginsys/shelly-manager#1216).
// The client is mocked and the API module is not, so the real calls run.
vi.mock('@/api/client', () => ({ default: { post: vi.fn() } }))

import api from '@/api/client'
import DevicesFile from '../DevicesFile.vue'

const post = vi.mocked(api.post as any)

const empty = {
  new_devices: [], new_templates: [], different: [], same_devices: 0, same_templates: 0,
  followers: [], send_again: [], need_password: [], unreadable_templates: [],
}
const report = (more: Record<string, unknown> = {}) => ({ ...empty, ...more })
const ok = (data: unknown) => Promise.resolve({ data: { success: true, data } })
const refusal = (status: number, message?: string) =>
  Promise.reject({ response: { status, data: message ? { success: false, error: { message } } : '<html></html>' } })
const noAnswer = () => Promise.reject(Object.assign(new Error('Network Error'), { response: undefined }))

const device = {
  kind: 'device', name: 'Hall plug', key: 'AABBCC000002', fields: ['description', 'login'],
  lost_passwords: ['login.password'], replaced: false,
}
const template = { kind: 'template', name: 'all', key: 'all', fields: ['config'], replaced: false }
const full = report({
  new_devices: ['Kitchen plug (AABBCC000001)'], new_templates: ['shed'], different: [device, template],
  same_devices: 4, same_templates: 1, followers: ['Desk plug (AABBCC000003)'],
  need_password: ['device Kitchen plug (AABBCC000001): wifi.password'], unreadable_templates: ['old'],
})

/** The server's check and import: a replaced record is marked, as the server marks it. */
function answers(checked = full, imported?: unknown) {
  post.mockImplementation((path: string, body: any) => {
    const marked = {
      ...checked,
      different: checked.different.map((d: any) => ({
        ...d,
        replaced: (d.kind === 'device' ? body.replace_devices : body.replace_templates).includes(d.key),
      })),
    }
    if (path === '/devices-file/check') return ok(marked)
    return ok(imported ?? marked)
  })
}

const made = (text = 'format: made up', name = 'house.yaml') => new File([text], name)
const byId = (w: VueWrapper, id: string) => w.find(`[data-testid="${id}"]`)
const text = (w: VueWrapper, id: string) => byId(w, id).text()
const importButton = (w: VueWrapper) => w.get('[data-testid="devices-file-import"]')
const disabled = (el: { element: Element }) => (el.element as HTMLButtonElement).disabled
const sent = (path: string) => post.mock.calls.filter(([p]: any[]) => p === path).map(([, body]: any[]) => body)

/** The browser reads a file over several turns of the event loop, which flushPromises does not wait for. */
const reading: Promise<unknown>[] = []
const readFile = FileReader.prototype.readAsArrayBuffer
async function settle() {
  await Promise.all(reading.splice(0))
  await flushPromises()
}

// The test setup fakes every <a> element, so the link stands as a span here.
const open = () => mount(DevicesFile, { global: { stubs: { 'router-link': { template: '<span><slot /></span>' } } } })

async function choose(w: VueWrapper, file = made()) {
  const input = w.get('[data-testid="devices-file-input"]')
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
  await settle()
}

async function replace(w: VueWrapper, key: string, on = true) {
  await w.get(`[data-testid="replace-${key}"]`).setValue(on)
  await settle()
}

beforeEach(() => {
  post.mockReset()
  answers()
  vi.spyOn(FileReader.prototype, 'readAsArrayBuffer').mockImplementation(function (this: FileReader, blob) {
    reading.push(new Promise((done) => this.addEventListener('loadend', done)))
    readFile.call(this, blob)
  })
})

describe('making the file', () => {
  const download = () => {
    post.mockResolvedValue({
      data: new Blob(['x']),
      headers: { 'content-disposition': 'attachment; filename="devices-20261231-090000.yaml"' },
    })
    const link = { href: '', download: '', click: vi.fn() }
    vi.mocked(document.createElement).mockReturnValueOnce(link as any)
    return link
  }

  it.each([
    ['yaml', false],
    ['json', true],
  ])('asks for %s, passwords %s, and saves it under the name the server gives', async (format, passwords) => {
    const w = open()
    await w.get('[data-testid="devices-file-format"]').setValue(format)
    await w.get('[data-testid="devices-file-passwords"]').setValue(passwords)
    const link = download()
    await w.get('[data-testid="devices-file-download"]').trigger('click')
    await settle()

    expect(post).toHaveBeenCalledWith(
      '/devices-file', { format, include_passwords: passwords }, { responseType: 'blob', timeout: 35_000 },
    )
    expect(link.download).toBe('devices-20261231-090000.yaml')
    expect(link.click).toHaveBeenCalledTimes(1)
  })

  it('warns only while passwords are included, and starts without them in YAML', async () => {
    const w = open()
    expect((w.get('[data-testid="devices-file-format"]').element as HTMLSelectElement).value).toBe('yaml')
    expect(byId(w, 'devices-file-warning').exists()).toBe(false)
    await w.get('[data-testid="devices-file-passwords"]').setValue(true)
    expect(text(w, 'devices-file-warning')).toBe('Passwords are readable in this file. Keep it as you keep a password.')
  })

  it('says what stays in a file without passwords', async () => {
    const w = open()
    const said = 'Saved passwords are left out. What stands after a ? in an address, such as a token, stays in the file.'
    expect(text(w, 'devices-file-query')).toBe(said)
    await w.get('[data-testid="devices-file-passwords"]').setValue(true)
    expect(byId(w, 'devices-file-query').exists()).toBe(false)
  })

  it('takes no other format and no other choice of passwords while a file is made', async () => {
    post.mockImplementation(() => new Promise(() => {}))
    const w = open()
    await w.get('[data-testid="devices-file-download"]').trigger('click')
    expect(disabled(w.get('[data-testid="devices-file-format"]'))).toBe(true)
    expect(disabled(w.get('[data-testid="devices-file-passwords"]'))).toBe(true)
  })

  it('says why no file was made', async () => {
    post.mockRejectedValue({
      response: { status: 500, data: new Blob([JSON.stringify({ error: { message: 'device x cannot be read' } })]) },
    })
    const w = open()
    await w.get('[data-testid="devices-file-download"]').trigger('click')
    await settle()
    expect(text(w, 'devices-file-download-error')).toBe('No file was made. device x cannot be read')
  })
})

describe('checking a file', () => {
  it('sends the text at once and shows each list', async () => {
    const w = open()
    await choose(w)

    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith(
      '/devices-file/check',
      { file: 'format: made up', replace_devices: [], replace_templates: [] },
      { timeout: 35_000, signal: expect.any(AbortSignal) },
    )
    expect(text(w, 'new-devices')).toContain('New devices (1)')
    expect(text(w, 'new-devices')).toContain('Kitchen plug (AABBCC000001)')
    expect(text(w, 'new-templates')).toContain('shed')
    expect(text(w, 'different')).toContain('Here and different (2)')
    expect(text(w, 'different')).toContain('Device Hall plug (AABBCC000002)')
    expect(text(w, 'different')).toContain('differs in: description, login')
    expect(text(w, 'different')).toContain('Replacing removes: login.password')
    expect(text(w, 'different')).toContain('Template all')
    expect(text(w, 'same')).toBe('4 devices and 1 template are the same.')
    expect(text(w, 'followers')).toContain('Desk plug (AABBCC000003)')
    expect(text(w, 'need-password')).toContain('device Kitchen plug (AABBCC000001): wifi.password')
    expect(text(w, 'unreadable')).toContain('Their devices do not get those settings.')
    expect(text(w, 'devices-file-import')).toBe('Import 1 new device and 1 new template')
  })

  it('shows none of the lists that are empty, and imports nothing', async () => {
    answers(report())
    const w = open()
    await choose(w)

    for (const id of ['new-devices', 'new-templates', 'different', 'same', 'followers', 'need-password', 'unreadable']) {
      expect(byId(w, id).exists(), id).toBe(false)
    }
    expect(disabled(importButton(w))).toBe(true)
    expect(importButton(w).text()).toBe('Import')
    expect(text(w, 'nothing')).toBe('Nothing in this file would be written.')
  })

  it('checks again with the key of a ticked box, of its own kind', async () => {
    const w = open()
    await choose(w)
    await replace(w, 'device-AABBCC000002')
    await replace(w, 'template-all')

    expect(sent('/devices-file/check').at(-1)).toEqual({
      file: 'format: made up', replace_devices: ['AABBCC000002'], replace_templates: ['all'],
    })
    expect(importButton(w).text()).toBe('Import 1 new device and 1 new template and replace 1 device and 1 template')

    await replace(w, 'device-AABBCC000002', false)
    expect(sent('/devices-file/check').at(-1).replace_devices).toEqual([])
  })

  it('sends no key whose record a later check no longer shows as different', async () => {
    const w = open()
    await choose(w)
    answers(report({ new_devices: ['Kitchen plug (AABBCC000001)'], different: [template] }))
    await replace(w, 'device-AABBCC000002')
    await importButton(w).trigger('click')
    await settle()

    expect(sent('/devices-file/import')).toEqual([{ file: 'format: made up', replace_devices: [], replace_templates: [] }])
  })

  it('names only a replacement where nothing is new', async () => {
    answers(report({ different: [template] }))
    const w = open()
    await choose(w)
    expect(disabled(importButton(w))).toBe(true)
    await replace(w, 'template-all')
    expect(importButton(w).text()).toBe('Replace 1 template')
    expect(disabled(importButton(w))).toBe(false)
  })

  it('drops the answer of an older check', async () => {
    let first: (value: unknown) => void = () => {}
    post.mockImplementationOnce(() => new Promise((resolve) => (first = resolve)))
    const w = open()
    await choose(w, made('one', 'one.yaml'))
    answers(report({ new_devices: ['Second (AABBCC000009)'] }))
    await choose(w, made('two', 'two.yaml'))
    first({ data: { success: true, data: report({ new_devices: ['First (AABBCC000008)'] }) } })
    await settle()

    expect(text(w, 'new-devices')).toContain('Second')
    expect(w.text()).not.toContain('First (AABBCC000008)')
  })

  it('keeps Import off while a check runs', async () => {
    const w = open()
    await choose(w)
    post.mockImplementationOnce(() => new Promise(() => {}))
    await replace(w, 'template-all')

    expect(disabled(importButton(w))).toBe(true)
    await importButton(w).trigger('click')
    expect(sent('/devices-file/import')).toEqual([])
  })

  it('shows five names and the rest behind a press, which a new check keeps open', async () => {
    const names = Array.from({ length: 1000 }, (_, n) => `Plug ${n + 1}`)
    answers(report({ new_devices: names, different: [template] }))
    const w = open()
    await choose(w)
    const list = () => w.get('[data-testid="new-devices"]')

    expect(list().findAll('li')).toHaveLength(5)
    expect(list().get('button').text()).toBe('Show all 1000')
    await list().get('button').trigger('click')
    expect(list().findAll('li')).toHaveLength(1000)
    await replace(w, 'template-all')
    expect(list().findAll('li')).toHaveLength(1000)

    await choose(w)
    expect(list().findAll('li')).toHaveLength(5)
  })

  it('says before the import which waiting Sends would end', async () => {
    answers(report({ different: [template], send_again: ['Desk plug (AABBCC000003)'] }))
    const w = open()
    await choose(w)
    expect(text(w, 'send-ends')).toContain('Devices whose waiting Send would end (1)')
    expect(text(w, 'send-ends')).toContain('Desk plug (AABBCC000003)')
  })

  it('says it could not check after a success answer that holds no report', async () => {
    post.mockImplementation(() => Promise.resolve({ data: '<html></html>' }))
    const w = open()
    await choose(w)
    expect(text(w, 'devices-file-failure')).toBe(
      'The file could not be checked. Nothing was imported. The server sent no report.',
    )
  })

  it('cancels the request of a check that another one replaces', async () => {
    post.mockImplementation(() => new Promise(() => {}))
    const w = open()
    await choose(w, made('one', 'one.yaml'))
    const first: AbortSignal = post.mock.calls[0][2].signal
    expect(first.aborted).toBe(false)
    await choose(w, made('two', 'two.yaml'))
    expect(first.aborted).toBe(true)

    const second: AbortSignal = post.mock.calls[1][2].signal
    expect(second.aborted).toBe(false)
    w.unmount()
    expect(second.aborted).toBe(true)
  })

  it('cancels the check of a box that is changed again', async () => {
    const w = open()
    await choose(w)
    post.mockImplementation(() => new Promise(() => {}))
    await replace(w, 'template-all')
    await replace(w, 'device-AABBCC000002')
    expect(post.mock.calls[1][2].signal.aborted).toBe(true)
    expect(post.mock.calls[2][2].signal.aborted).toBe(false)
  })

  it('cancels a running check where the next file is not sent', async () => {
    post.mockImplementation(() => new Promise(() => {}))
    const w = open()
    await choose(w)
    await choose(w, new File([], 'none.yaml'))
    expect(post.mock.calls[0][2].signal.aborted).toBe(true)
  })

  it('sends nothing where the page is left while the file is read', async () => {
    const w = open()
    const input = w.get('[data-testid="devices-file-input"]')
    Object.defineProperty(input.element, 'files', { value: [made()], configurable: true })
    await input.trigger('change')
    w.unmount()
    await settle()
    expect(post).not.toHaveBeenCalled()
  })

  it('tells a file that cannot be read from one that is no UTF-8 text', async () => {
    const read = vi.spyOn(FileReader.prototype, 'readAsArrayBuffer').mockImplementation(function (this: FileReader) {
      this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    })
    const w = open()
    await choose(w)
    read.mockRestore()
    expect(post).not.toHaveBeenCalled()
    expect(text(w, 'devices-file-failure')).toBe('This file could not be read. Nothing was imported.')
  })

  it.each([
    ['an empty file', new File([], 'none.yaml'), 'This file is empty. Nothing was imported.'],
    [
      'a file above the limit',
      new File([new Uint8Array(10 * 1024 * 1024 + 1)], 'big.yaml'),
      'This file is larger than 10 MB, the most the server takes. Nothing was imported.',
    ],
    [
      'a file that is no UTF-8 text',
      new File([new Uint8Array([0x6e, 0x3a, 0x20, 0xe9])], 'latin.yaml'),
      'This file is not UTF-8 text. Nothing was imported.',
    ],
  ])('sends nothing for %s', async (_, file, said) => {
    const w = open()
    await choose(w, file)
    expect(post).not.toHaveBeenCalled()
    expect(text(w, 'devices-file-failure')).toBe(said)
  })

  it('shows the sentence of the server for a mistake, and forgets the file', async () => {
    post.mockImplementation(() => refusal(400, 'device 2: the file holds two devices of this address'))
    const w = open()
    await choose(w)

    expect(text(w, 'devices-file-failure')).toBe('Nothing was imported. device 2: the file holds two devices of this address')
    expect((w.vm as any).fileText).toBe('')
    expect(byId(w, 'devices-file-import').exists()).toBe(false)
  })

  it.each([
    ['no answer', noAnswer, 'No answer from the server.'],
    ['a request timeout', () => refusal(408, 'Request timeout'), 'Request timeout'],
    ['a server error', () => refusal(500, 'Internal server error'), 'Internal server error'],
  ])('says it could not check after %s', async (_, failing, reason) => {
    post.mockImplementation(failing as any)
    const w = open()
    await choose(w)
    expect(text(w, 'devices-file-failure')).toBe(`The file could not be checked. Nothing was imported. ${reason}`)
  })
})

describe('importing', () => {
  it('sends the ticked keys once, and shows the answer of the import, not of the check', async () => {
    answers(full, report({
      new_devices: ['Kitchen plug (AABBCC000001)'], different: [device, { ...template, replaced: true }],
      send_again: ['Desk plug (AABBCC000003)'], need_password: ['template all: wifi.password'],
    }))
    const w = open()
    await choose(w)
    await replace(w, 'template-all')
    importButton(w).element.dispatchEvent(new Event('click'))
    importButton(w).element.dispatchEvent(new Event('click'))
    await settle()

    expect(sent('/devices-file/import')).toEqual([
      { file: 'format: made up', replace_devices: [], replace_templates: ['all'] },
    ])
    expect(text(w, 'devices-file-outcome')).toContain('Imported 1 device and 1 template. Nothing was sent to a device.')
    expect(text(w, 'devices-file-outcome')).toContain('Show devices')
    expect(text(w, 'not-replaced')).toContain('Hall plug')
    expect(text(w, 'send-again')).toContain('Press Send again for')
    expect(text(w, 'send-again')).toContain('Desk plug (AABBCC000003)')
    expect(text(w, 'need-password')).toContain('template all: wifi.password')
    expect(byId(w, 'new-devices').exists()).toBe(false)
    expect((w.vm as any).fileText).toBe('')
    expect(byId(w, 'devices-file-import').exists()).toBe(false)
  })

  it('says so where nothing had to be written', async () => {
    answers(full, report({ same_devices: 5 }))
    const w = open()
    await choose(w)
    await importButton(w).trigger('click')
    await settle()
    expect(text(w, 'devices-file-outcome')).toContain('Nothing had to be written.')
  })

  it('takes no other file and no press while it runs', async () => {
    const w = open()
    await choose(w)
    post.mockImplementationOnce(() => new Promise(() => {}))
    await importButton(w).trigger('click')

    expect(disabled(w.get('[data-testid="devices-file-choose"]'))).toBe(true)
    expect(disabled(importButton(w))).toBe(true)
    expect(disabled(w.get('[data-testid="replace-template-all"]'))).toBe(true)
  })

  it('says nothing was imported for a refusal', async () => {
    const w = open()
    await choose(w)
    post.mockImplementationOnce(() => refusal(400, 'replace_devices: two records have this key'))
    await importButton(w).trigger('click')
    await settle()
    expect(text(w, 'devices-file-failure')).toBe('Nothing was imported. replace_devices: two records have this key')
  })

  it.each([
    ['no answer', noAnswer, 'No answer from the server.'],
    ['a timeout answer', () => refusal(408, 'Request timeout'), 'Request timeout'],
    ['a gateway error', () => refusal(502), 'The server answered 502.'],
  ])('does not say what happened after %s, and the file can be chosen again', async (_, failing, reason) => {
    const w = open()
    await choose(w)
    post.mockImplementationOnce(failing as any)
    await importButton(w).trigger('click')
    await settle()

    expect(text(w, 'devices-file-failure')).toBe(
      `It is not known whether the file was imported. Choose it again: the check shows what is still missing. ${reason}`,
    )
    expect(disabled(w.get('[data-testid="devices-file-choose"]'))).toBe(false)
    await choose(w)
    expect(text(w, 'new-devices')).toContain('Kitchen plug')
  })

  it('says it is not known after a success answer that holds no report', async () => {
    const w = open()
    await choose(w)
    post.mockImplementationOnce(() => Promise.resolve({ data: '<html></html>' }))
    await importButton(w).trigger('click')
    await settle()
    expect(text(w, 'devices-file-failure')).toBe(
      'It is not known whether the file was imported. Choose it again: the check shows what is still missing. The server sent no report.',
    )
  })

  it('drops the text of the first file when another is chosen', async () => {
    const w = open()
    await choose(w, made('first file', 'one.yaml'))
    expect((w.vm as any).fileText).toBe('first file')
    await choose(w, new File([], 'none.yaml'))
    expect((w.vm as any).fileText).toBe('')
  })
})
