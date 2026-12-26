import { ref } from 'vue'
import { readDeviceSettings, type StoredDeviceConfig } from '@/api/deviceConfig'
import { errorEnvelopeDetails } from '@/api/errorBody'
import { reasons } from './searchReasons'

// What the device page knows about the reads of each device into the manager. It is kept outside the page, so a
// person who leaves during a read or an apply and comes back cannot start a second read, or apply during one
// (ginsys/shelly-manager#1044). A reload of the browser forgets it.
export interface SettingsRead {
  // What the Overview says of the read.
  text: string
  busy?: boolean
  failed?: boolean
  // The server's own words for a failed read.
  reason?: string
  // What a read answered with.
  row?: StoredDeviceConfig
  done?: Promise<void>
}
// The id of a device, as a number from its record or as text from the address.
type DeviceId = number | string
export const settingsReads = ref<Record<DeviceId, SettingsRead>>({})

// An apply changes the device, so a reading from before it is old until the device is read again. over is the
// date of the reading shown when the apply started.
export interface AfterApply {
  busy: boolean
  note: string
  over?: string | null
  // The device was read after the apply, and the page has not shown that reading yet.
  reread?: boolean
}
export const afterApply = ref<Record<DeviceId, AfterApply>>({})

// No second read and no apply while this holds: of two reads at once, the one with the older settings can be
// stored last.
export const deviceBusy = (id: DeviceId): boolean => !!settingsReads.value[id]?.busy || !!afterApply.value[id]?.busy

// The server puts the reason of a failed read in the error's details.
async function failureText(e: any): Promise<string> {
  const status = e?.response?.status
  if (status === 408) {
    return 'Reading the settings took too long. It can still finish. Wait a little before you press the button again.'
  }
  const could = 'The settings could not be read'
  if (status === 409) {
    return `${could}: this record has no MAC address, or another device answers at its address. ` +
      'Without a MAC address, first check that the record\'s address is still this device\'s. ' +
      'If it is not, delete the record on the Devices page, which also deletes its stored login and settings, and search again. ' +
      'Otherwise "Search for devices" on the Devices page corrects the record.'
  }
  switch (await errorEnvelopeDetails(e?.response?.data)) {
    case 'login_needed':
      return `${could}: ${reasons.login_needed}. Enter it in the Device Login card on the Overview tab.`
    case 'login_refused':
      return `${could}: ${reasons.login_refused}. Enter this device's own login in the Device Login card on the Overview tab.`
    case 'stored_login_refused':
      return `${could}: ${reasons.stored_login_refused}. Change it in the Device Login card on the Overview tab.`
    case 'no_answer':
      return `${could}: ${reasons.no_answer}.`
    default:
      return `${could}.`
  }
}

async function read(id: DeviceId): Promise<void> {
  try {
    const row = (await readDeviceSettings(id)) || undefined
    settingsReads.value[id] = { text: 'Settings were read from the device.', row }
    const apply = afterApply.value[id]
    if (apply) {
      apply.busy = false
      apply.reread = true
    }
  } catch (e: any) {
    const reason: string = e?.response?.data?.error?.message || e?.message || 'Unknown error'
    settingsReads.value[id] = { failed: true, reason, text: await failureText(e) }
    const apply = afterApply.value[id]
    if (apply) {
      apply.busy = false
      apply.note = `Read before the last apply. Reading it again failed: ${reason}`
    }
  }
}

// Reads the device into the manager. A read that already runs is not started twice. It never rejects: the outcome
// is in settingsReads.
export function readSettingsOf(id: DeviceId): Promise<void> {
  const now = settingsReads.value[id]
  if (now?.busy) return now.done ?? Promise.resolve()
  settingsReads.value[id] = { busy: true, text: 'Reading the settings from the device…' }
  const done = read(id)
  settingsReads.value[id].done = done
  return done
}

export function applyStarted(id: DeviceId, over: string | null | undefined): void {
  afterApply.value[id] = { busy: true, note: 'Read before the last apply, reading again...', over }
}

// The page shows a reading of this date. The reading made after the apply ends the note, and so does any other
// later one than the apply was started over, whoever read it.
export function readingShown(id: DeviceId, date: string | null | undefined): void {
  const apply = afterApply.value[id]
  if (!apply) return
  // A first reading shown after the apply started may be the one from before it: it is no later one.
  if (!apply.busy && (apply.reread || (apply.over !== undefined && apply.over !== date))) {
    delete afterApply.value[id]
  } else if (apply.over === undefined) {
    apply.over = date
  }
}
