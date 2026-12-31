<template>
  <div v-if="offer || wait" class="card" data-testid="device-wait">
    <!-- In the page before its first text, so that a change is announced. -->
    <div role="status">
      <template v-if="open">
        <p v-if="open.running">The device woke at {{ clock(open.woke_at) }}. {{ open.send ? 'Sending the settings…' : 'Reading it…' }}</p>
        <template v-else>
          <p>{{ waiting }}</p>
          <p class="hint">The button on the device wakes it at once. Stops at {{ clock(open.until) }}.</p>
        </template>
      </template>
      <template v-else-if="ended">
        <p :class="{ error: ended.failed }">{{ ended.text }}</p>
        <p v-for="line in ended.lines" :key="line" class="line">{{ line }}</p>
      </template>
    </div>
    <p v-if="offer && !open">A device on a battery is awake only for a few seconds at a time.</p>
    <p v-if="refused" class="error" data-testid="device-wait-refused">{{ refused }}</p>
    <div class="buttons">
      <button v-if="offer && !open" type="button" class="btn" :disabled="pressing" data-testid="wait-read" @click="start(false)">
        Read it when it wakes
      </button>
      <button v-if="sendable && (open ? !open.send && !open.running : offer)" type="button" class="btn" :disabled="pressing"
        data-testid="wait-send" @click="start(true)">Send when it wakes</button>
      <button v-if="open && !open.running" type="button" class="btn" :disabled="pressing" data-testid="wait-stop" @click="stop">
        Stop waiting
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { getDeviceWait, startDeviceWait, stopDeviceWait, type DeviceWait } from '@/api/deviceWait'
import { isAbortError } from '@/api/devices'
import { readFailureText } from './settingsReads'
import { sendAnswered, sendFailed } from '@/utils/sendOutcome'

const props = defineProps<{
  deviceId: number
  // This visit's read got no answer.
  offer: boolean
  // Something saved here was not sent.
  sendable: boolean
}>()
// A wait that this page showed as open has ended.
const emit = defineEmits<{ ended: [wait: DeviceWait] }>()

const POLL_MS = 2000
const wait = ref<DeviceWait | null>(null)
// A job that was running at a stop goes on to its end.
const live = (of: DeviceWait) => !of.ended_at || of.running
const open = computed(() => (wait.value && live(wait.value) ? wait.value : null))
const pressing = ref(false)
const refused = ref('')
const abort = new AbortController()
let timer: ReturnType<typeof setTimeout> | null = null
// Only the answer to the newest request is shown: an older one could bring back a wait that was stopped.
let asked = 0

function show(next: DeviceWait | null) {
  const before = open.value
  wait.value = next
  if (before && next && !live(next)) emit('ended', next)
}

// A request that failed says nothing of what the server has: it is asked until a read succeeds.
// A start that failed this way may have started the wait all the same.
let unknown: 'read' | 'start' | null = null

// Asks again while a wait is open or unknown. A read that fails leaves what is shown.
function follow() {
  if (timer) clearTimeout(timer)
  timer = (open.value || unknown) && !abort.signal.aborted ? setTimeout(load, POLL_MS) : null
}

async function load() {
  const seq = ++asked
  try {
    const next = await getDeviceWait(props.deviceId, abort.signal)
    if (seq !== asked) return
    // A start whose answer was lost made the wait that this finds: one still open, one that began since
    // the wait shown here, or that one with the send it did not have. The last two can have ended already.
    const added = open.value && !open.value.send && (next?.send || next?.answer?.status === 200)
    const made = unknown === 'start' && next && (live(next) || next.since !== wait.value?.since || added) ? next : null
    if (made) refused.value = ''
    // An end that no look saw open is told to the page here.
    const unseen = made && !live(made) && !open.value
    unknown = null
    show(next)
    if (unseen) emit('ended', made)
  } catch (e) {
    if (isAbortError(e) || seq !== asked) return
    console.warn('Failed to load the wait for the device:', e)
    unknown ??= 'read'
  }
  follow()
}

async function press(request: () => Promise<DeviceWait | null>, could: string, failed: 'read' | 'start') {
  const seq = ++asked
  // An ask sent now would count as newer, and the press's own answer would not be shown.
  if (timer) clearTimeout(timer)
  pressing.value = true
  refused.value = ''
  try {
    const next = await request()
    if (seq !== asked || abort.signal.aborted) return
    unknown = null
    wait.value = next
    // A press says itself what it did. An end that came by itself is told to the page, also one that
    // this answer is the first to show.
    if (next && !live(next) && next.reason !== 'stopped') emit('ended', next)
  } catch (e: any) {
    if (seq !== asked) return
    refused.value = `${could}: ${e?.response?.data?.error?.message || e?.message || 'Unknown error'}`
    unknown = failed
  } finally {
    pressing.value = false
  }
  follow()
}

const start = (send: boolean) => press(() => startDeviceWait(props.deviceId, send), 'Could not start waiting', 'start')
const stop = () => press(() => stopDeviceWait(props.deviceId), 'Could not stop waiting', 'read')

// The time of day, with the date where it is not today.
function clock(at?: number): string {
  const when = new Date(at ?? 0)
  const time = when.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return when.toDateString() === new Date().toDateString() ? time : `${when.toLocaleDateString()} ${time}`
}

const waiting = computed(() => {
  const now = open.value!
  const job = now.send ? 'send' : 'read'
  if (now.cut_at) return `At ${clock(now.cut_at)} the ${job} did not finish. Waiting to ${job} again.`
  const what = now.send ? 'to send the saved settings' : 'to read it'
  return `Waiting since ${clock(now.since)} for this device to wake, ${what}.`
})

interface Ended { text: string; lines: string[]; failed?: boolean }

const ended = computed((): Ended | null => {
  const now = wait.value
  if (!now?.ended_at) return null
  const at = clock(now.ended_at)
  switch (now.reason) {
    case 'stopped':
      return { text: `Stopped waiting at ${at}.`, lines: [] }
    case 'timed_out': {
      const why = now.woke_at ? `the ${now.send ? 'send' : 'read'} did not finish` : 'no answer'
      const text = `Stopped waiting at ${at}: ${why} in three hours.`
      // A send that was done before the time ran out is still said.
      if (now.send || !now.answer?.body?.data) return { text, lines: [] }
      const done = sendAnswered(now.answer.body.data, false)
      return { text, lines: [done.text, ...done.lines, ...done.warnings] }
    }
    case 'not_asked':
      return { text: `Stopped waiting at ${at}: ${(now.message ?? '').replace(/\.$/, '')}.`, lines: [], failed: true }
  }
  const woke = `The device woke at ${clock(now.woke_at)}`
  const answer = now.answer
  if (!answer) return { text: `${woke} and was read.`, lines: [] }
  if (!now.send && answer.status !== 200) {
    return { text: `${woke}. ${readFailureText(answer.status, answer.body?.error?.details)}`, lines: [], failed: true }
  }
  const sent = answer.status === 200 && answer.body?.data
    ? sendAnswered(answer.body.data, false)
    : sendFailed({ response: { status: answer.status, data: answer.body } }, false)
  const lines = [...sent.lines, ...sent.warnings, ...(now.message ? [now.message] : [])]
  return { text: `${woke}. ${sent.text}`, lines, failed: sent.kind === 'failed' }
})

onMounted(load)
onUnmounted(() => {
  abort.abort()
  if (timer) clearTimeout(timer)
})
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.card p { margin: 0 0 8px; overflow-wrap: anywhere; }
.buttons { display: flex; flex-wrap: wrap; gap: 8px; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.hint, .line { color: #64748b; font-size: 13px; }
.error { color: #b91c1c; }
</style>
