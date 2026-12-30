import { computed, onUnmounted, ref } from 'vue'
import { applyDeviceConfigNew } from '@/api/configNew'
import type { DifferingDevice } from '@/api/devices'
import { useLateResult } from '@/composables/useNotice'
import { notSentWords } from '@/utils/notSent'
import { deviceSilent, sendAnswered, sendFailed, type SendEnd } from '@/utils/sendOutcome'
import { applyRefused, applyStarted, deviceBusy, readSettingsOf, settingsReadOf, wroteLate } from './settingsReads'

// Sends the saved settings to several devices, one after another, each through the route of one device
// (ginsys/shelly-manager#1112). Leaving the page starts no further device.
export interface SendRow {
  id: number
  name: string
  state: 'waiting' | 'running' | 'done' | 'left_out'
  // A send went to the device, or was tried: what the heading counts.
  contacted: boolean
  // The server said it wrote and the device matches.
  sent: boolean
  // The reading after the send failed.
  unread: boolean
  // The send left settings out or came with a warning.
  remarks: boolean
  words: string
}

const CHECK = 'Check it on the Settings tab of the device.'
const STOPPED = 'Not sent: stopped.'
const BUSY = 'Not sent: the device is being read or sent to.'
// Answers that the next device would get too: they end the run.
const ENDS: Record<number, string> = {
  401: 'Not sent: the admin key is missing or wrong.',
  429: 'Not sent: the server takes no more requests for now.',
}
const endOf = (status: number | undefined): string | undefined => (status ? ENDS[status] : undefined)
const wordsOf = (end: SendEnd) => [end.text, ...end.lines, ...end.warnings].join(' ')

export function useSendRun(onEnd: () => Promise<void>) {
  const rows = ref<SendRow[]>([])
  const running = ref(false)
  const stopped = ref(false)
  // Stop or an answer of the server left a device out.
  const cut = ref(false)
  const reportLate = useLateResult()
  let left = false
  onUnmounted(() => {
    left = true
    stopped.value = true
  })

  // Gives the words for the devices that are not reached, where the run has to end.
  async function sendOne(device: DifferingDevice, row: SendRow): Promise<string | undefined> {
    if (deviceBusy(device.id)) {
      Object.assign(row, { state: 'left_out', words: BUSY })
      return
    }
    Object.assign(row, { state: 'running', contacted: true, words: 'Sending to the device...' })
    applyStarted(device.id, device.read_at)
    let end: SendEnd
    let wrote = false
    let remarks = false
    try {
      const result = await applyDeviceConfigNew(device.id)
      // A send that left out all it had, as its model lacks it, wrote nothing and is still sent.
      wrote = result.applied_count > 0 || !!result.not_sent?.model?.length
      end = sendAnswered(result, false, CHECK)
      remarks = end.warnings.length > 0 || !!notSentWords(result.not_sent, true)
    } catch (e: any) {
      end = sendFailed(e, false, CHECK)
      const rest = endOf(e?.response?.status)
      // Nothing was written, so the reading is not old, and a silent device is not asked again.
      if (rest || deviceSilent(e)) {
        applyRefused(device.id)
        if (rest) cut.value = true
        Object.assign(row, { state: 'done', contacted: !rest, words: wordsOf(end) })
        return rest
      }
    }
    wroteLate(device.id)
    row.words = 'Reading it again...'
    await readSettingsOf(device.id)
    const read = settingsReadOf(device.id)
    const unread = !!read?.failed
    const words = wordsOf(end) + (unread ? ` Reading it again failed: ${read.reason}` : '')
    Object.assign(row, { state: 'done', sent: wrote && end.kind === 'success', unread, remarks, words })
    return endOf(read?.status)
  }

  function report() {
    const sent = rows.value.filter((row) => row.sent).length
    const others = rows.value.filter((row) => !row.sent || row.unread || row.remarks)
      .map((row) => `${row.name}: ${row.words}`)
    reportLate(others.length ? 'warning' : 'info',
      [`${sent} of ${rows.value.length} sent and matching.`, ...others].join(' '),
      { action: 'Send to device', resource: 'Device' })
  }

  async function start(devices: DifferingDevice[]) {
    if (running.value || devices.length === 0) return
    running.value = true
    stopped.value = false
    cut.value = false
    rows.value = devices.map((d) => ({ id: d.id, name: d.name || `Device ${d.id}`, state: 'waiting',
      contacted: false, sent: false, unread: false, remarks: false, words: 'Waiting' }))
    let ended: string | undefined
    for (const [i, device] of devices.entries()) {
      const why = ended ?? (stopped.value ? STOPPED : undefined)
      if (why) {
        cut.value = true
        Object.assign(rows.value[i], { state: 'left_out', words: why })
      } else ended = await sendOne(device, rows.value[i])
    }
    // Busy until the list is loaded again, so that a later run cannot be overtaken by this one's reload.
    if (!left) await onEnd()
    // The page was left before the end, or while the list was loaded: its results are gone with it.
    if (left) report()
    running.value = false
  }

  const heading = computed(() => {
    const of = `${rows.value.filter((row) => row.contacted).length} of ${rows.value.length}`
    if (running.value) return `Sending: ${of}`
    return cut.value ? `Send stopped: ${of}` : `Send finished: ${of}`
  })

  return { rows, running, heading, stopped, start, stop: () => { stopped.value = true } }
}
