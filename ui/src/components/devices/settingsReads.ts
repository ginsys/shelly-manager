import { ref } from 'vue'
import { readDeviceSettings, type StoredDeviceConfig } from '@/api/deviceConfig'
import { errorEnvelopeDetails } from '@/api/errorBody'
import { NO_ADDRESS } from '../../utils/deviceStatus'
import { reasons } from './searchReasons'

// What the device page knows about the reads of each device into the manager. It is kept outside the page, so a
// person who leaves during a read or an apply and comes back cannot start a second read, or apply during one
// (ginsys/shelly-manager#1044). A reload of the browser forgets it.
export interface SettingsRead {
  // What the Overview says of the read.
  text: string
  busy?: boolean
  failed?: boolean
  // The read failed because the device gave no answer, or none in time.
  unanswered?: boolean
  // The server's own words for a failed read, and the status of its answer.
  reason?: string
  status?: number
  // What a read answered with.
  row?: StoredDeviceConfig
  done?: Promise<void>
}
// The id of a device, as a number from its record or as text from the address.
type DeviceId = number | string
// One key per device, however its id arrives. A Map has no prototype that an id could reach.
const keyOf = (id: DeviceId): number => Number(id)
export const settingsReads = ref(new Map<number, SettingsRead>())
export const settingsReadOf = (id: DeviceId): SettingsRead | undefined => settingsReads.value.get(keyOf(id))
export const forgetSettingsRead = (id: DeviceId): void => { settingsReads.value.delete(keyOf(id)) }

// An apply changes the device, so a reading from before it is old until the device is read again. over is the
// date of the reading shown when the apply started.
export interface AfterApply {
  busy: boolean
  note: string
  over?: string | null
  // The device was read after the apply, and the page has not shown that reading yet.
  reread?: boolean
  // What stood before this apply, for one that the server refuses.
  before?: AfterApply
}
export const afterApply = ref(new Map<number, AfterApply>())
export const afterApplyOf = (id: DeviceId): AfterApply | undefined => afterApply.value.get(keyOf(id))

// No second read and no apply while this holds: of two reads at once, the one with the older settings can be
// stored last.
export const deviceBusy = (id: DeviceId): boolean => !!settingsReadOf(id)?.busy || !!afterApplyOf(id)?.busy

// The server puts the reason of a failed read in the error's details.
async function failureText(e: any): Promise<string> {
  return readFailureText(e?.response?.status, await errorEnvelopeDetails(e?.response?.data))
}

// What the page says of a read that the server answered with this status and reason.
export function readFailureText(status: number | undefined, reason: unknown): string {
  if (status === 408) {
    return 'Reading the settings took too long. It can still finish. Wait a little before you press the button again.'
  }
  const could = 'The settings could not be read'
  // Before the 409 below, whose advice is for another device.
  if (reason === 'no_address') return `${could}. ${NO_ADDRESS}`
  if (status === 409) {
    return `${could}: this record has no MAC address, or another device answers at its address. ` +
      'Without a MAC address, first check that the record\'s address is still this device\'s. ' +
      'If it is not, delete the record on the Devices page, which also deletes its stored login and settings, and search again. ' +
      'Otherwise "Search for devices" on the Devices page corrects the record.'
  }
  switch (reason) {
    case 'login_needed':
      return `${could}: ${reasons.login_needed}. Enter it under Login on the Overview tab.`
    case 'login_refused':
      return `${could}: ${reasons.login_refused}. Enter this device's own login under Login on the Overview tab.`
    case 'stored_login_refused':
      return `${could}: ${reasons.stored_login_refused}. Change it under Login on the Overview tab.`
    case 'no_answer':
      return `${could}: ${reasons.no_answer}.`
    case 'base_template_unreadable':
      return `${could}: the base template could not be read.`
    default:
      return `${could}.`
  }
}

async function read(id: DeviceId): Promise<void> {
  try {
    const row = (await readDeviceSettings(id)) || undefined
    settingsReads.value.set(keyOf(id), { text: 'Settings were read from the device.', row })
    const apply = afterApplyOf(id)
    if (apply) {
      apply.busy = false
      apply.reread = true
    }
  } catch (e: any) {
    const reason: string = e?.response?.data?.error?.message || e?.message || 'Unknown error'
    const unanswered = e?.response?.status === 408 ||
      (await errorEnvelopeDetails(e?.response?.data)) === 'no_answer'
    const status: number | undefined = e?.response?.status
    settingsReads.value.set(keyOf(id), { failed: true, unanswered, reason, status, text: await failureText(e) })
    const apply = afterApplyOf(id)
    if (apply) {
      apply.busy = false
      apply.note = `Read before the last send. Reading it again failed: ${reason}`
    }
  }
}

// Reads the device into the manager. A read that already runs is not started twice. It never rejects: the outcome
// is in settingsReads.
export function readSettingsOf(id: DeviceId): Promise<void> {
  const now = settingsReadOf(id)
  if (now?.busy) return now.done ?? Promise.resolve()
  settingsReads.value.set(keyOf(id), { busy: true, text: 'Reading the settings from the device…' })
  const done = read(id)
  settingsReadOf(id)!.done = done
  return done
}

// A page that was left can still save or send for its device. It counts that here, and the page that shows the
// device now loads it again.
export const lateWrites = ref(new Map<number, number>())
export const lateWritesOf = (id: DeviceId): number => lateWrites.value.get(keyOf(id)) ?? 0
export const wroteLate = (id: DeviceId): void => { lateWrites.value.set(keyOf(id), lateWritesOf(id) + 1) }

export function applyStarted(id: DeviceId, over: string | null | undefined): void {
  const now = afterApplyOf(id)
  // One level only: a refused apply goes back to what stood just before it.
  const before = now && { ...now, before: undefined }
  afterApply.value.set(keyOf(id), { busy: true, note: 'Read before the last send, reading again...', over, before })
}

// The server refused the apply before it did anything, so the reading is as old as it was.
export function applyRefused(id: DeviceId): void {
  const before = afterApplyOf(id)?.before
  if (before) afterApply.value.set(keyOf(id), before)
  else afterApply.value.delete(keyOf(id))
}

// The page shows a reading of this date. The reading made after the apply ends the note, and so does any other
// later one than the apply was started over, whoever read it.
export function readingShown(id: DeviceId, date: string | null | undefined): void {
  const apply = afterApplyOf(id)
  if (!apply) return
  // A first reading shown after the apply started may be the one from before it: it is no later one.
  if (!apply.busy && (apply.reread || (apply.over !== undefined && apply.over !== date))) {
    afterApply.value.delete(keyOf(id))
  } else if (apply.over === undefined) {
    apply.over = date
  }
}
