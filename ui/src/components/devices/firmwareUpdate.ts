import { ref } from 'vue'
import { readFirmware, startFirmwareUpdate, type Firmware, type FirmwareVersion } from '@/api/firmware'
import { datedVersion } from '../../utils/firmwareLabel'
import { afterApplyOf, readSettingsOf, settingsReadOf } from './settingsReads'

// What the device page knows about the firmware of each device. It is kept outside the page, as the reads in
// settingsReads are, so a person who leaves during an update and comes back cannot ask for a second one.
// A reload of the browser forgets it; the device goes on by itself.
export interface FirmwareState {
  busy: boolean
  checking?: boolean
  text: string
  note?: string
  failed?: boolean
  // The version read last from the device.
  read?: FirmwareVersion
  // What the device offered at the last check, until it is asked to install it.
  offered?: FirmwareVersion
  // The MAC that the offer was made for.
  mac?: string
  // The offer is the version of Shelly's list.
  fromList?: boolean
  // Set on the result of a check and on the end of a followed update: what the page's record named. A
  // result no longer holds where the record then names another device, and a check's result (which
  // also has firmware) not where it names another firmware.
  over?: { mac: string; firmware?: string }
}

export interface RecordNames {
  firmware: string
  mac: string
}

export const NOT_TAKEN = "Some old firmware cannot take the file from Shelly's server."
const OTHER_DEVICE = 'Not known: this entry now belongs to another device. Press Check for update again.'

// How long an update is followed, and how often the device is read in that time.
export const FOLLOW_MS = 5 * 60_000
export const FOLLOW_EVERY_MS = 5_000

const ASKED = 'The update was asked for. Waiting for the device to report the new version. This can take about 5 minutes.'

export const firmwareStates = ref(new Map<number, FirmwareState>())
export const firmwareStateOf = (id: number): FirmwareState | undefined => firmwareStates.value.get(id)

function show(id: number, state: FirmwareState): FirmwareState {
  firmwareStates.value.set(id, state)
  return firmwareStateOf(id)!
}

const reason = (e: any): string => e?.response?.data?.error?.message || e?.message || 'Unknown error'

// The server answered that the device was not asked, or refused the login. No answer at all, a timeout or an
// error inside the server leaves it open whether the request went out.
function refused(e: any): boolean {
  const status = e?.response?.status
  return status !== 408 && status !== 500 && e?.response?.data?.success === false && !!e.response.data.error
}

function foundText(found: Firmware): string {
  if (found.updating) return 'The device is already updating.'
  if (found.offered && found.from_list) {
    return `The device finds no newer firmware itself. Shelly's list has ${datedVersion(found.offered)} for this model (${found.model}).`
  }
  if (found.offered) return `The device offers ${datedVersion(found.offered)}.`
  const none = 'The device knows of no newer firmware.'
  return found.list_unread ? `${none} Shelly's list could not be read.` : none
}

// record gives what the record names at the moment it is asked.
export async function checkFirmwareOf(id: number, record: () => RecordNames): Promise<void> {
  if (firmwareStateOf(id)?.busy) return
  show(id, { busy: true, checking: true, text: 'Asking the device…', read: firmwareStateOf(id)?.read })
  // The device that was asked: an answer can arrive after the record moved to another.
  const { mac } = record()
  try {
    const found = await readFirmware(id, true)
    const offered = found.updating ? undefined : found.offered
    const over = { ...record(), mac }
    show(id, { busy: false, text: foundText(found), read: found, offered, mac: found.mac, fromList: found.from_list, over })
  } catch (e) {
    show(id, {
      busy: false,
      failed: true,
      text: 'The device could not be read, so nothing is known about newer firmware.',
      note: reason(e),
      read: firmwareStateOf(id)?.read,
      over: { ...record(), mac },
    })
  }
}

export async function updateFirmwareOf(id: number): Promise<void> {
  const state = firmwareStateOf(id)
  if (!state || state.busy || !state.read || !state.offered || !state.mac) return
  const from = state.read
  const to = state.offered
  const mac = state.mac
  // What the page's record named at the check.
  const shown = state.over?.mac ?? mac
  const fromList = !!state.fromList
  show(id, { busy: true, text: 'Asking the device to update…', read: from })
  try {
    await startFirmwareUpdate(id, mac, from.version, to.version, fromList)
  } catch (e: any) {
    if (refused(e)) {
      const { code, details } = e.response.data.error
      if (code === 'FIRMWARE_CHANGED') {
        const text = `Nothing was sent. The device now has ${datedVersion(details)}.`
        show(id, { busy: false, failed: true, text, read: details })
        return
      }
      const what = e.response.status === 502 ? 'The update did not start.' : 'Nothing was sent.'
      show(id, { busy: false, failed: true, text: `${what} ${reason(e)}`, read: from })
      return
    }
  }
  await follow(id, from, { mac, over: { mac: shown } }, fromList)
}

// Only the version read from the device says how an update ended. device names the one that was asked.
async function follow(
  id: number, from: FirmwareVersion, device: { mac: string; over: { mac: string } }, fromList: boolean,
): Promise<void> {
  const state = show(id, { busy: true, text: ASKED, read: from })
  const end = Date.now() + FOLLOW_MS
  let last: Firmware | undefined
  // The last answer that named a version. A later silence does not take it back.
  let said: Firmware | undefined
  let failure: any
  while (Date.now() < end) {
    await new Promise((resolve) => setTimeout(resolve, FOLLOW_EVERY_MS))
    try {
      last = await readFirmware(id, false)
      // The record was given another device: what that one has says nothing of this update.
      if (last.mac !== device.mac) {
        show(id, { busy: false, failed: true, text: OTHER_DEVICE })
        return
      }
      state.note = undefined
      if (last.version) said = last
      // While it says that it is updating, a changed version is not the end yet.
      if (!last.updating && last.version && last.version !== from.version) return updated(id, last, device)
    } catch (e) {
      last = undefined
      failure = e
      state.note = 'The device does not answer now. It may be restarting.'
    }
  }
  let text = `Not updated. The device still answers and has ${datedVersion(from)}. ${fromList ? NOT_TAKEN : 'You can try again.'}`
  if (last?.updating) {
    text = 'Not known: the device still says that it is updating. Wait, then press Check for update.'
  } else if (!last?.version) {
    // Another device at the address, or a refused login, is not silence.
    text = [409, 502].includes(failure?.response?.status)
      ? `Not known: ${reason(failure)}`
      : 'Not known: the device does not answer. Check that it has power and Wi-Fi, then press Check for update.'
  }
  show(id, { busy: false, failed: true, text, read: said ?? from, ...device })
}

async function updated(id: number, now: Firmware, device: { mac: string; over: { mac: string } }): Promise<void> {
  const state = show(id, { busy: false, text: `Updated to ${datedVersion(now)}.`, read: now, ...device })
  // A read that already runs may have started before the device restarted.
  const running = settingsReadOf(id)
  if (running?.busy) await running.done
  // A send that still runs reads the device when it ends, and that read is the later one.
  if (afterApplyOf(id)?.busy) return
  await readSettingsOf(id)
  if (settingsReadOf(id)?.failed) state.note = 'The settings could not be read from the device after the update.'
}
