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
  // Set on the result of a check: the firmware the record named then. It no longer holds where the record
  // names another one.
  over?: string
}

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

// over is the firmware the record names now.
export async function checkFirmwareOf(id: number, over: string): Promise<void> {
  if (firmwareStateOf(id)?.busy) return
  show(id, { busy: true, checking: true, text: 'Asking the device…', read: firmwareStateOf(id)?.read })
  try {
    const found = await readFirmware(id, true)
    let text = found.offered ? `The device offers ${datedVersion(found.offered)}.` : 'The device knows of no newer firmware.'
    if (found.updating) text = 'The device is already updating.'
    show(id, { busy: false, text, read: found, offered: found.updating ? undefined : found.offered, mac: found.mac, over })
  } catch (e) {
    show(id, {
      busy: false,
      failed: true,
      text: 'The device could not be read, so nothing is known about newer firmware.',
      note: reason(e),
      read: firmwareStateOf(id)?.read,
      over,
    })
  }
}

export async function updateFirmwareOf(id: number): Promise<void> {
  const state = firmwareStateOf(id)
  if (!state || state.busy || !state.read || !state.offered || !state.mac) return
  const from = state.read
  const to = state.offered
  const mac = state.mac
  show(id, { busy: true, text: 'Asking the device to update…', read: from })
  try {
    await startFirmwareUpdate(id, mac, from.version, to.version)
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
  await follow(id, from)
}

// Only the version read from the device says how an update ended.
async function follow(id: number, from: FirmwareVersion): Promise<void> {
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
      state.note = undefined
      if (last.version) said = last
      // While it says that it is updating, a changed version is not the end yet.
      if (!last.updating && last.version && last.version !== from.version) return updated(id, last)
    } catch (e) {
      last = undefined
      failure = e
      state.note = 'The device does not answer now. It may be restarting.'
    }
  }
  let text = `Not updated. The device still answers and has ${datedVersion(from)}. You can try again.`
  if (last?.updating) {
    text = 'Not known: the device still says that it is updating. Wait, then press Check for update.'
  } else if (!last?.version) {
    // Another device at the address, or a refused login, is not silence.
    text = [409, 502].includes(failure?.response?.status)
      ? `Not known: ${reason(failure)}`
      : 'Not known: the device does not answer. Check that it has power and Wi-Fi, then press Check for update.'
  }
  show(id, { busy: false, failed: true, text, read: said ?? from })
}

async function updated(id: number, now: Firmware): Promise<void> {
  const state = show(id, { busy: false, text: `Updated to ${datedVersion(now)}.`, read: now })
  // A read that already runs may have started before the device restarted.
  const running = settingsReadOf(id)
  if (running?.busy) await running.done
  // A send that still runs reads the device when it ends, and that read is the later one.
  if (afterApplyOf(id)?.busy) return
  await readSettingsOf(id)
  if (settingsReadOf(id)?.failed) state.note = 'The settings could not be read from the device after the update.'
}
