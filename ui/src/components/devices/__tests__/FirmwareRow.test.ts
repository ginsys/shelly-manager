import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import FirmwareRow from '../FirmwareRow.vue'
import { firmwareStates } from '../firmwareUpdate'
import { afterApply, applyStarted, readSettingsOf, settingsReads } from '../settingsReads'

vi.mock('../../../api/firmware', () => ({ readFirmware: vi.fn(), startFirmwareUpdate: vi.fn() }))
vi.mock('../../../api/deviceConfig', () => ({ readDeviceSettings: vi.fn() }))

import { readFirmware, startFirmwareUpdate, type Firmware } from '../../../api/firmware'
import { readDeviceSettings } from '../../../api/deviceConfig'

const OLD = '20190516-000000/v1.5.0'
const NEW = '20230913-114008/v1.14.0-gcb84623'
const old: Firmware = { mac: 'AA', version: OLD, updating: false }
const offered: Firmware = { ...old, offered: { version: NEW } }
const device = { id: 7, ip: '10.0.0.7', mac: 'BB',type: 'SHPLG-S', name: 'Porch', firmware: OLD, status: 'online', last_seen: '' }

const refusal = (status: number, message: string) => ({
  response: { status, data: { success: false, error: { code: 'X', message } } },
})

const asked = 'The update was asked for. Waiting for the device to report the new version. This can take about 5 minutes.'

// visible is false where the page shows another tab, which keeps the line out of sight.
function open(visible = true): VueWrapper {
  return mount(FirmwareRow, { props: { device, visible } })
}
const button = (w: VueWrapper, name: string) => w.findAll('button').find((b) => b.text() === name)
async function press(w: VueWrapper, name: string) {
  const b = button(w, name)
  expect(b, `button "${name}"`).toBeDefined()
  await b!.trigger('click')
  await flushPromises()
}
async function pass(minutes: number) {
  await vi.advanceTimersByTimeAsync(minutes * 60_000)
  await flushPromises()
}
// Checks, and agrees to the offered update.
async function update(w: VueWrapper) {
  vi.mocked(readFirmware).mockResolvedValueOnce(offered)
  await press(w, 'Check for update')
  await press(w, 'Update firmware')
  await press(w, 'Update firmware')
}

enableAutoUnmount(afterEach)

describe('the firmware line', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    firmwareStates.value.clear()
    settingsReads.value.clear()
    afterApply.value.clear()
    vi.resetAllMocks()
    vi.mocked(readFirmware).mockResolvedValue(old)
    vi.mocked(startFirmwareUpdate).mockResolvedValue()
    vi.mocked(readDeviceSettings).mockResolvedValue()
  })
  afterEach(() => { vi.useRealTimers() })

  it('shows the version short, with the date and the full name, and asks the device nothing by itself', async () => {
    const w = open()
    await pass(10)
    expect(w.text()).toContain('1.5.0 (2019-05-16)')
    expect(w.find(`[title="${OLD}"]`).exists()).toBe(true)
    expect(readFirmware).not.toHaveBeenCalled()
    expect(startFirmwareUpdate).not.toHaveBeenCalled()
  })

  it('turns both buttons off for a record without an address, and says why', async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce(offered)
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, ip: '' } })
    for (const name of ['Check for update', 'Update firmware']) {
      expect(button(w, name)!.attributes('disabled'), name).toBeDefined()
      expect(button(w, name)!.attributes('title'), name).toBe(
        'The address of this device is not known. Search for devices to find it.')
    }
  })

  it('turns the confirming button off where the address goes while it asks', async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce(offered)
    const w = open()
    await press(w, 'Check for update')
    await press(w, 'Update firmware')
    await w.setProps({ device: { ...device, ip: '' } })
    const confirm = button(w, 'Update firmware')!
    expect(confirm.attributes('disabled')).toBeDefined()
    expect(confirm.attributes('title')).toBe('The address of this device is not known. Search for devices to find it.')
    await confirm.trigger('click')
    expect(startFirmwareUpdate).not.toHaveBeenCalled()
  })

  it('says what the server says, not silence, while it refuses a follow-up read', async () => {
    const w = open()
    await update(w)
    const refused = 'The address of this device is not known. Search for devices to find it.'
    vi.mocked(readFirmware).mockRejectedValue(refusal(409, refused))
    await pass(1)
    expect(w.text()).toContain(refused)
    expect(w.text()).not.toContain('does not answer')
  })

  it('drops the line about a silent device where the record lost its address', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockRejectedValue(refusal(504, 'did not answer'))
    await pass(1)
    expect(w.text()).toContain('does not answer now')
    await w.setProps({ device: { ...device, ip: '' } })
    expect(w.text()).not.toContain('does not answer')
  })

  it('dates a second generation version by its build', async () => {
    vi.mocked(readFirmware).mockResolvedValue({ version: '1.0.3', build: '20231031-165617/1.0.3-geb51a17', updating: false })
    const w = open()
    await press(w, 'Check for update')
    expect(w.text()).toContain('1.0.3 (2023-10-31)')
    expect(w.text()).toContain('The device knows of no newer firmware.')
    expect(readFirmware).toHaveBeenCalledWith(7, true)
    expect(button(w, 'Update firmware')).toBeUndefined()
  })

  it('says that nothing is known where the device cannot be read', async () => {
    vi.mocked(readFirmware).mockRejectedValue(refusal(504, 'device "Porch" (10.0.0.7) did not answer'))
    const w = open()
    await press(w, 'Check for update')
    expect(w.text()).toContain('The device could not be read, so nothing is known about newer firmware.')
    expect(w.text()).toContain('did not answer')
    expect(w.text()).not.toContain('no newer firmware.')
  })

  it('asks before it updates, and Cancel sends nothing', async () => {
    vi.mocked(readFirmware).mockResolvedValue(offered)
    const w = open()
    await press(w, 'Check for update')
    expect(w.text()).toContain('The device offers 1.14.0 (2023-09-13).')
    await press(w, 'Update firmware')
    expect(w.text()).toContain('Update Porch from 1.5.0 to 1.14.0? The device restarts, and its output can go off. ' +
      'It must stay powered until this is done.')
    await press(w, 'Cancel')
    expect(startFirmwareUpdate).not.toHaveBeenCalled()
    expect(w.text()).not.toContain('Update Porch')
  })

  it('sends one request, and none for a second press or a return to the page', async () => {
    vi.mocked(startFirmwareUpdate).mockReturnValue(new Promise(() => {}))
    const w = open()
    await update(w)
    // The MAC is the one the check answered for, not the page's copy of the record.
    expect(startFirmwareUpdate).toHaveBeenCalledExactlyOnceWith(7, 'AA', OLD, NEW, false)
    expect(button(w, 'Update firmware')).toBeUndefined()
    expect(button(w, 'Check for update')!.attributes('disabled')).toBeDefined()
    w.unmount()
    const again = open()
    expect(button(again, 'Check for update')!.attributes('disabled')).toBeDefined()
    expect(button(again, 'Update firmware')).toBeUndefined()
  })

  it('says Updated once the device reports the new version, and reads the settings once', async () => {
    const w = open()
    await update(w)
    expect(w.text()).toContain(asked)
    vi.mocked(readFirmware).mockResolvedValueOnce({ mac: 'AA', version: OLD, updating: true })
      .mockRejectedValueOnce(refusal(504, 'did not answer'))
    await pass(0.1)
    expect(w.text()).toContain(asked)
    await pass(0.1)
    expect(w.text()).toContain('The device does not answer now. It may be restarting.')
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    await pass(10)
    expect(w.text()).toContain('Updated to 1.14.0 (2023-09-13).')
    expect(w.find(`[title="${NEW}"]`).exists()).toBe(true)
    expect(readDeviceSettings).toHaveBeenCalledExactlyOnceWith(7)
    expect(readFirmware).toHaveBeenLastCalledWith(7, false)
  })

  it('keeps Updated where the settings cannot be read after it, and says so', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    vi.mocked(readDeviceSettings).mockRejectedValue(refusal(504, 'did not answer'))
    await pass(1)
    expect(w.text()).toContain('Updated to 1.14.0 (2023-09-13).')
    expect(w.text()).toContain('The settings could not be read from the device after the update.')
  })

  it('leaves the reading of the settings to a send that still runs when the update ends', async () => {
    const w = open()
    await update(w)
    applyStarted(device.id, undefined)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    await pass(1)
    expect(w.text()).toContain('Updated to 1.14.0 (2023-09-13).')
    // A read now could hold what the send replaces, and the send would take it for its own.
    expect(readDeviceSettings).not.toHaveBeenCalled()
  })

  it('reads the settings again where a send ended before the update did, whatever it came to', async () => {
    const w = open()
    await update(w)
    applyStarted(device.id, undefined)
    // The read that follows every send, a refused or failed one too.
    await readSettingsOf(device.id)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    await pass(1)
    expect(readDeviceSettings).toHaveBeenCalledTimes(2)
  })

  it('keeps the version read last where a later check fails', async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce({ mac: 'AA', version: NEW, updating: false })
      .mockRejectedValue(refusal(504, 'did not answer'))
    const w = open()
    await press(w, 'Check for update')
    await press(w, 'Check for update')
    expect(w.text()).toContain('The device could not be read')
    expect(w.find(`[title="${NEW}"]`).exists()).toBe(true)
  })

  it('drops what a check found where the record is then read with another firmware', async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce(offered)
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, name: 'Porch light' } })
    expect(button(w, 'Update firmware')).toBeDefined()
    // Updated by another program, then read again from this page.
    await w.setProps({ device: { ...device, firmware: '20210101-000000/v1.9.4' } })
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeUndefined()
    expect(w.text()).not.toContain('The device offers')
    expect(w.text()).toContain('1.9.4 (2021-01-01)')
  })

  it('keeps Updated where the record is then read with the new firmware', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ ...old, version: NEW })
    await pass(1)
    // The read after the update stores the new firmware, and a later one may store yet another.
    for (const firmware of [NEW, '20240101-000000/v1.15.0']) {
      await w.setProps({ device: { ...device, firmware } })
      await flushPromises()
      expect(w.text()).toContain('Updated to 1.14.0 (2023-09-13).')
    }
  })

  it('keeps a running update where the record is read with another firmware', async () => {
    const w = open()
    await update(w)
    await w.setProps({ device: { ...device, firmware: '20210101-000000/v1.9.4' } })
    await flushPromises()
    expect(w.text()).toContain(asked)
  })

  it('calls a version that is neither the old nor the offered one an update too', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: '20210101-000000/v1.9.4', updating: false })
    await pass(1)
    expect(w.text()).toContain('Updated to 1.9.4 (2021-01-01).')
    expect(w.text()).not.toContain('Not updated')
  })

  it('says Not updated where the device answers with the old version until the end', async () => {
    const w = open()
    await update(w)
    await pass(4.8)
    expect(w.text()).not.toContain('Not updated')
    await pass(1)
    expect(w.text()).toContain('Not updated. The device still answers and has 1.5.0 (2019-05-16). You can try again.')
    expect(readDeviceSettings).not.toHaveBeenCalled()
    expect(startFirmwareUpdate).toHaveBeenCalledOnce()
    const reads = vi.mocked(readFirmware).mock.calls.length
    await pass(5)
    expect(readFirmware).toHaveBeenCalledTimes(reads)
  })

  it('says Not known where the device does not come back', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockRejectedValue(refusal(504, 'did not answer'))
    await pass(6)
    expect(w.text()).toContain('Not known: the device does not answer. Check that it has power and Wi-Fi, then press Check for update.')
    expect(w.text()).not.toContain('Not updated')
  })

  it('says Not known where the device still says that it is updating', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: OLD, updating: true })
    await pass(6)
    expect(w.text()).toContain('Not known: the device still says that it is updating. Wait, then press Check for update.')
  })

  it('does not end on a changed version while the device still says that it is updating', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: true })
    await pass(1)
    expect(w.text()).not.toContain('Updated to')
    expect(readDeviceSettings).not.toHaveBeenCalled()
    await pass(5)
    expect(w.text()).toContain('Not known: the device still says that it is updating.')
    // The line shows what the device said last, not the version it had before.
    expect(w.find(`[title="${NEW}"]`).exists()).toBe(true)
  })

  it('keeps the version read last where the device then falls silent', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValueOnce({ mac: 'AA', version: NEW, updating: true })
      .mockRejectedValue(refusal(504, 'did not answer'))
    await pass(6)
    expect(w.text()).toContain('Not known: the device does not answer.')
    expect(w.find(`[title="${NEW}"]`).exists()).toBe(true)
  })

  it('keeps an end that was never visible, also after the page was left from another tab', async () => {
    const w = open()
    await update(w)
    await w.setProps({ visible: false })
    await pass(6)
    w.unmount()
    open(false).unmount()
    const back = open()
    expect(back.text()).toContain('Not updated.')
    back.unmount()
    expect(open().text()).not.toContain('Not updated.')
  })

  it('keeps an end reached while the page was closed until it has been shown', async () => {
    const w = open()
    await update(w)
    w.unmount()
    await pass(6)
    const back = open()
    expect(back.text()).toContain('Not updated.')
    back.unmount()
    expect(open().text()).not.toContain('Not updated.')
  })

  it('follows an update whose answer was lost, and shows no error first', async () => {
    vi.mocked(startFirmwareUpdate).mockRejectedValue(new Error('Network Error'))
    const w = open()
    await update(w)
    expect(w.text()).toContain(asked)
    expect(w.text()).not.toContain('Network Error')
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    await pass(1)
    expect(w.text()).toContain('Updated to 1.14.0 (2023-09-13).')
  })

  it('shows a refusal at once and follows nothing', async () => {
    vi.mocked(startFirmwareUpdate).mockRejectedValue(refusal(409, 'The device no longer offers that version'))
    const w = open()
    await update(w)
    expect(w.text()).toContain('Nothing was sent. The device no longer offers that version')
    const reads = vi.mocked(readFirmware).mock.calls.length
    await pass(6)
    expect(readFirmware).toHaveBeenCalledTimes(reads)
  })

  it('says which version the device has where that is no longer the agreed one', async () => {
    vi.mocked(startFirmwareUpdate).mockRejectedValue({
      response: { status: 409, data: { success: false, error: {
        code: 'FIRMWARE_CHANGED', message: 'The device now has x', details: { version: '20210101-000000/v1.9.4' },
      } } },
    })
    const w = open()
    await update(w)
    expect(w.text()).toContain('Nothing was sent. The device now has 1.9.4 (2021-01-01).')
    expect(w.find('[title="20210101-000000/v1.9.4"]').exists()).toBe(true)
    expect(button(w, 'Update firmware')).toBeUndefined()
  })

  it('shows a refused login at once and follows nothing', async () => {
    vi.mocked(startFirmwareUpdate).mockRejectedValue(refusal(502, 'The device rejected the stored credentials'))
    const w = open()
    await update(w)
    expect(w.text()).toContain('The update did not start. The device rejected the stored credentials')
    const reads = vi.mocked(readFirmware).mock.calls.length
    await pass(6)
    expect(readFirmware).toHaveBeenCalledTimes(reads)
  })

  const listed: Firmware = { ...offered, from_list: true, model: 'SHPLG-S' }
  const notTaken = "Some old firmware cannot take the file from Shelly's server."

  it("names Shelly's list and the model, asks with its version, and says so to the server", async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce(listed)
    const w = open()
    await press(w, 'Check for update')
    expect(w.text()).toContain('The device finds no newer firmware itself. ' +
      "Shelly's list has 1.14.0 (2023-09-13) for this model (SHPLG-S).")
    expect(w.text()).not.toContain('The device offers')
    await press(w, 'Update firmware')
    expect(w.text()).toContain("Update Porch from 1.5.0 to 1.14.0, the version in Shelly's list? " +
      'The device restarts, and its output can go off. It must stay powered until this is done. ' + notTaken)
    await press(w, 'Update firmware')
    expect(startFirmwareUpdate).toHaveBeenCalledExactlyOnceWith(7, 'AA', OLD, NEW, true)
    await pass(6)
    expect(w.text()).toContain('Not updated. The device still answers and has 1.5.0 (2019-05-16). ' + notTaken)
    expect(w.text()).not.toContain('You can try again.')
  })

  it("says that Shelly's list could not be read", async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce({ ...old, list_unread: true })
    const w = open()
    await press(w, 'Check for update')
    expect(w.text()).toContain("The device knows of no newer firmware. Shelly's list could not be read.")
    expect(button(w, 'Update firmware')).toBeUndefined()
  })

  it('does not take the answers of another device for the end of an update', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'CC', version: NEW, updating: false })
    await pass(1)
    expect(w.text()).toContain('Not known: this entry now belongs to another device. Press Check for update again.')
    expect(w.text()).not.toContain('Updated to')
    expect(readDeviceSettings).not.toHaveBeenCalled()
  })

  it('drops an offer when the record moves to another device with the same firmware', async () => {
    vi.mocked(readFirmware).mockResolvedValueOnce(offered)
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, mac: 'CC' } })
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeUndefined()
    expect(w.text()).not.toContain('The device offers')
  })

  it('drops an offer when the record is read with the old firmware again', async () => {
    // The record is behind the device: it names an older version than the device answers with.
    const behind = '20180101-000000/v1.0.0'
    vi.mocked(readFirmware).mockResolvedValueOnce(offered)
    const w = mount(FirmwareRow, { props: { device: { ...device, firmware: behind }, visible: true } })
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, firmware: OLD } })
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeDefined()
    // Rolled back on the device, then read again.
    await w.setProps({ device: { ...device, firmware: behind } })
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeUndefined()
  })

  it('drops a late answer where the record moved to another device during the check', async () => {
    let answer: (f: Firmware) => void = () => {}
    vi.mocked(readFirmware).mockReturnValueOnce(new Promise((resolve) => { answer = resolve }))
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, mac: 'CC' } })
    answer(offered)
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeUndefined()
    expect(w.text()).not.toContain('The device offers')
  })

  it('drops how an update ended when the record moves to another device', async () => {
    const w = open()
    await update(w)
    vi.mocked(readFirmware).mockResolvedValue({ mac: 'AA', version: NEW, updating: false })
    await pass(1)
    expect(w.text()).toContain('Updated to')
    await w.setProps({ device: { ...device, firmware: NEW } })
    await flushPromises()
    expect(w.text()).toContain('Updated to')
    await w.setProps({ device: { ...device, mac: 'CC' } })
    await flushPromises()
    expect(w.text()).not.toContain('Updated to')
  })

  it('drops a late answer where the record got a newer version during the check', async () => {
    let answer: (f: Firmware) => void = () => {}
    vi.mocked(readFirmware).mockReturnValueOnce(new Promise((resolve) => { answer = resolve }))
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, firmware: NEW } })
    answer(offered)
    await flushPromises()
    expect(button(w, 'Update firmware')).toBeUndefined()
    expect(w.text()).not.toContain('The device offers')
  })

  it('drops a late failure where the record got another version during the check', async () => {
    let fail: (e: unknown) => void = () => {}
    vi.mocked(readFirmware).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    const w = open()
    await press(w, 'Check for update')
    await w.setProps({ device: { ...device, firmware: '20210101-000000/v1.9.4' } })
    fail(refusal(504, 'did not answer'))
    await flushPromises()
    expect(w.text()).not.toContain('The device could not be read')
  })
})
