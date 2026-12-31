<template>
  <section class="session">
    <h2>Set up new devices</h2>

    <p v-if="unread" class="warning" role="alert" data-testid="session-unread">
      {{ answer ? 'The session could not be read. What you see may be old.' : 'The session could not be read.' }}
    </p>
    <p v-if="actionError" class="error" role="alert" data-testid="session-error">{{ actionError }}</p>

    <template v-if="running">
      <p>
        Session running since {{ time(running.startedAt) }}. Template: {{ running.templateName }}. Wi-Fi:
        {{ running.wifiName }}.<template v-if="running.asks"> Asks before each device.</template>
        <template v-if="running.reserve"> Reserves an address for each device.</template>
      </p>
      <p v-if="running.id === notReserving" class="warning" role="alert">
        This session reserves no addresses: an older server started it. Stop it and start again when the update is
        over.
      </p>
      <p v-for="warning in runningWarnings" :key="warning" class="warning">{{ warning }}</p>
      <p>Power a new device on near the agent.</p>
      <button type="button" class="secondary-button" :disabled="busy" data-testid="session-stop" @click="stop">
        Stop session
      </button>
      <p class="help-text">
        Stop ends the search for new devices. A device that already got your Wi-Fi is still finished.
      </p>
    </template>

    <template v-else-if="answer">
      <p v-if="answer.cannotStart" class="warning">{{ answer.cannotStart }}</p>
      <p v-else-if="templatesFailed" class="error" role="alert">The templates could not be read. Load the page again.</p>
      <template v-else-if="templates && !templates.length">
        <p>
          No template can be used yet. A session needs a template for all models that fits every device
          and has a Wi-Fi name and password.
        </p>
        <router-link to="/templates" class="secondary-button">Open templates</router-link>
      </template>
      <form v-else-if="templates" @submit.prevent="start">
        <label for="sessionTemplate">Template</label>
        <select id="sessionTemplate" v-model="templateId">
          <option :value="null" disabled>Choose a template</option>
          <option v-for="template in templates" :key="template.id" :value="template.id">{{ template.name }}</option>
        </select>
        <template v-if="chosen">
          <p>Wi-Fi: {{ chosen.config.wifi.ssid }}</p>
          <p v-if="chosen.has_auth_password">The login of the template is sent after the device has joined.</p>
        </template>
        <label class="check"><input v-model="ask" type="checkbox" /> Ask before each device</label>
        <p class="help-text">
          <template v-if="ask">Each new device waits until you press Set up or Skip.</template>
          The session ends after 30 minutes with no press, no new device and no finished setup.
        </p>
        <!-- A ticked box stays: an older server's answer, during an update, names no router. -->
        <template v-if="answer.canReserve || reserve">
          <label class="check"><input v-model="reserve" type="checkbox" /> Reserve an address for each device</label>
          <p class="help-text">
            For each new reservation the DHCP service of the router restarts for a moment, which also puts into effect
            what somebody saved there and did not apply.
          </p>
        </template>
        <p v-if="answer.agentWarning && !(quietNoAgent && answer.agentWarning === NO_AGENT)" class="warning">
          {{ answer.agentWarning }}
        </p>
        <p v-if="ask" class="warning">
          A device gets your Wi-Fi password only when you press Set up. A network name can be imitated: set up only a
          device you just powered on.
        </p>
        <p v-else class="warning">
          While the session runs, every new Shelly in range gets your Wi-Fi password, also a neighbour's. Somebody
          nearby who imitates a Shelly network can get it too.
        </p>
        <button type="submit" class="primary-button" :disabled="busy || !chosen" data-testid="session-start">
          Start session
        </button>
      </form>
    </template>

    <template v-if="shown">
      <p v-if="!shown.running && shown.endedAt" class="ended">
        Last session ended {{ time(shown.endedAt) }}: {{ sentence(shown.endReason) }}
      </p>
      <!-- A running session shows its warnings above. -->
      <p v-for="warning in shown.running ? [] : shown.warnings" :key="warning" class="warning">{{ warning }}</p>
      <template v-if="shown.devices.length">
        <table>
          <thead>
            <tr>
              <th>Network</th>
              <th>Model</th>
              <th>Hardware address</th>
              <th>State</th>
            </tr>
          </thead>
          <tbody>
            <template v-for="device in shown.devices" :key="device.id">
              <tr>
                <td>{{ device.network }}</td>
                <td>{{ device.model }}</td>
                <td>{{ device.mac }}</td>
                <td>
                  {{ stateText(device) }}
                  <span v-if="device.typedRemoved" class="help-text">What you typed for this device was removed.</span>
                  <button
                    v-if="shown.running && canRetry(device)"
                    type="button"
                    class="secondary-button"
                    :disabled="busy"
                    @click="retry(device.id)"
                  >
                    {{ again[device.state] }}
                  </button>
                  <button
                    v-if="shown.running && canAllow(device)"
                    type="button"
                    class="secondary-button"
                    :disabled="busy"
                    @click="allow(device.id)"
                  >
                    Set up
                  </button>
                  <button
                    v-if="shown.running && device.state === 'asking'"
                    type="button"
                    class="secondary-button"
                    :disabled="busy"
                    @click="leave(device.id)"
                  >
                    Skip
                  </button>
                  <button
                    v-if="shown.running && canAllow(device)"
                    type="button"
                    class="secondary-button"
                    :aria-expanded="!!choices[device.id]"
                    @click="change(device.id)"
                  >
                    Change for this device
                  </button>
                  <button
                    v-if="device.state === 'not_seen'"
                    type="button"
                    class="secondary-button"
                    :disabled="busy"
                    @click="search(device.id)"
                  >
                    Look again
                  </button>
                  <router-link v-if="listed(device)" :to="`/devices/${device.deviceId}`" class="secondary-button">
                    Open device
                  </router-link>
                  <div
                    v-if="device.reservation"
                    class="reservation"
                    :class="device.dhcpDown ? 'warning' : 'help-text'"
                    data-testid="reservation"
                  >
                    {{ device.reservation }}
                  </div>
                </td>
              </tr>
              <tr v-if="choices[device.id]" class="choice-row" data-testid="device-choice">
                <td colspan="4">
                  <form class="choice" @submit.prevent="allow(device.id)">
                    <label :for="`template-${device.id}`">Template</label>
                    <select :id="`template-${device.id}`" v-model="choices[device.id].typed.templateId">
                      <option :value="undefined">As the session</option>
                      <option v-for="template in templates" :key="template.id" :value="template.id">
                        {{ template.name }}
                      </option>
                    </select>
                    <template v-for="[key, label, type] in typedFields" :key="key">
                      <label :for="`${key}-${device.id}`">{{ label }}</label>
                      <input
                        :id="`${key}-${device.id}`"
                        v-model="choices[device.id].typed[key]"
                        :type="type"
                        :autocomplete="type === 'password' ? 'new-password' : 'off'"
                      />
                    </template>
                  </form>
                  <p class="help-text">
                    An empty field is as in the template. A Wi-Fi network needs its password. A login without a name,
                    here or in the template, is admin. Without a name the device gets its usual one.
                  </p>
                  <p v-if="choices[device.id].refusal" class="error" role="alert">{{ choices[device.id].refusal }}</p>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
      </template>
    </template>

    <DevicesSetUp v-if="answer?.devicesSetUp?.length" :devices="answer.devicesSetUp" @saved="named" @refused="read" />
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  getSession,
  lookAgain,
  setUp,
  setUpAgain,
  setUpWith,
  skip,
  startSession,
  stopSession,
  type SessionAnswer,
  type SessionChoice,
  type SessionDevice,
  type SessionDeviceState,
} from '@/api/session'
import type { Device } from '@/api/types'
import DevicesSetUp from './DevicesSetUp.vue'
import { listTemplates, type ConfigTemplate } from '@/api/templates'
import { errorEnvelopeDetails, errorEnvelopeMessage, retryAfter } from '@/api/errorBody'
import { useLateFailure } from '@/composables/useNotice'

// How long until the next read, with and without a running session.
const RUNNING_MS = 10_000
const IDLE_MS = 60_000

// The page says that no Wi-Fi agent is online, so the session does not say it a second time.
const props = defineProps<{ quietNoAgent?: boolean }>()
// Every answer of the session, for the page around it.
const emit = defineEmits<{ read: [answer: SessionAnswer] }>()
// Written by agentWarning in internal/api/session_handlers.go.
const NO_AGENT = 'No approved agent is online.'

const reportLate = useLateFailure()

const answer = ref<SessionAnswer | null>(null)
const unread = ref(false)
// The templates a session can use; null until they are read.
const templates = ref<ConfigTemplate[] | null>(null)
const templatesFailed = ref(false)
const templateId = ref<number | null>(null)
const ask = ref(false)
const reserve = ref(false)
// The session that was started with the choice to reserve, and does not: an older server dropped it.
const notReserving = ref<number | null>(null)
const busy = ref(false)
const actionError = ref('')

const shown = computed(() => answer.value?.session ?? null)
const running = computed(() => (shown.value?.running ? shown.value : null))
const chosen = computed(() => templates.value?.find((t) => t.id === templateId.value))
const runningWarnings = computed(() =>
  (running.value?.warnings ?? []).filter((w) => !(props.quietNoAgent && w === NO_AGENT)),
)
watch(answer, (next) => next && emit('read', next))

// What is typed for one device, by row. It is dropped as soon as the row has no Set up any more.
const choices = ref<Record<number, { typed: SessionChoice; refusal: string }>>({})
const typedFields = [
  ['name', 'Name', 'text'],
  ['wifiName', 'Wi-Fi network', 'text'],
  ['wifiPassword', 'Wi-Fi password', 'password'],
  ['loginName', 'Login name', 'text'],
  ['loginPassword', 'Login password', 'password'],
] as const
const canAllow = (device: SessionDevice) => device.state === 'asking' || device.state === 'skipped'
watch(shown, (session) => {
  for (const id of Object.keys(choices.value).map(Number)) {
    const row = session?.running ? session.devices.find((d) => d.id === id) : undefined
    if (!row || !canAllow(row)) delete choices.value[id]
  }
})
const change = (id: number) => {
  if (choices.value[id]) delete choices.value[id]
  else choices.value[id] = { typed: {}, refusal: '' }
}

const again: Partial<Record<SessionDeviceState, string>> = {
  failed: 'Try again',
  not_known: 'Try again',
  in_list: 'Set up again',
  not_seen: 'Try again',
}
// One that was not seen only where its setup was not known to have worked: the server says so with a reason.
const canRetry = (device: SessionDevice) =>
  again[device.state] && (device.state !== 'not_seen' || device.reason)
// A device that is in the list when its row has ended has a page to open.
const listed = (device: SessionDevice) => device.deviceId && ['configured', 'partly'].includes(device.state)

const words: Record<SessionDeviceState, string> = {
  waiting: 'Waiting',
  setting_up: 'Setting up',
  done: 'Waiting for it on your network',
  sending: 'Sending the settings',
  configured: 'Configured',
  partly: 'Some settings did not arrive',
  not_seen:
    'Not seen on your network. Check the Wi-Fi password, and that this server can reach that network.',
  failed: 'Failed',
  not_known: 'Not known',
  in_list: 'Already in your list',
  asking: 'Waiting for you',
  skipped: 'Skipped',
}

const stateText = (device: SessionDevice) => {
  // After the end nothing waits any more.
  if ((device.state === 'waiting' || device.state === 'asking') && !running.value) return 'Not set up'
  return device.reason && ['asking', 'configured', 'failed', 'not_known', 'partly'].includes(device.state)
    ? `${words[device.state]}: ${device.reason}`
    : words[device.state]
}

// A device that got the Wi-Fi is finished also after the session ended.
const changing = () =>
  running.value || shown.value?.devices.some((d) => d.state === 'done' || d.state === 'sending')

const time = (value: string) => new Date(value).toLocaleString()
const sentence = (text = '') => (text.endsWith('.') ? text : `${text}.`)

let timer: ReturnType<typeof setTimeout> | undefined
let gone = false
// Only the answer of the latest read counts.
let reads = 0
let templateReads = 0
// The server's request limit refused a read: none is made before this time.
let notBefore = 0

const hidden = () => document.visibilityState === 'hidden'

async function read() {
  clearTimeout(timer)
  if (gone || hidden()) return
  if (Date.now() < notBefore) {
    timer = setTimeout(read, notBefore - Date.now())
    return
  }
  const mine = ++reads
  try {
    const next = await getSession()
    if (gone || mine !== reads) return
    answer.value = next
    unread.value = false
  } catch (e) {
    if (gone || mine !== reads) return
    unread.value = true
    const seconds = retryAfter(e)
    if (seconds) notBefore = Date.now() + seconds * 1000
  }
  timer = setTimeout(read, Math.max(notBefore - Date.now(), changing() ? RUNNING_MS : IDLE_MS))
}

async function readTemplates() {
  const mine = ++templateReads
  try {
    const all = await listTemplates()
    if (gone || mine !== templateReads) return
    templates.value = all.filter((t) => !t.base_refused?.length && t.config?.wifi?.ssid)
    templatesFailed.value = false
    if (!chosen.value) templateId.value = templates.value.find((t) => t.base_template)?.id ?? null
  } catch {
    if (!gone && mine === templateReads) templatesFailed.value = true
  }
}

// One press at a time. Its answer is shown, so that Stop is there even when no read gets through, and the
// session is read again, also after a refusal.
async function press(
  action: string,
  send: () => Promise<SessionAnswer>,
  refused = (message: string) => {
    actionError.value = message
  },
) {
  if (busy.value) return
  busy.value = true
  actionError.value = ''
  try {
    const next = await send()
    reads++
    answer.value = next
    unread.value = false
    notBefore = 0
  } catch (e) {
    const body = (e as { response?: { data?: unknown } }).response?.data
    refused((await errorEnvelopeDetails(body)) || (await errorEnvelopeMessage(body)) || (e as Error).message)
    reportLate(e, { action, resource: 'Provisioning session' })
  }
  await read()
  busy.value = false
}

// A server from before a route, during an update, has no such route.
const older = (cannot: string) => (e: unknown) => {
  const status = (e as { response?: { status?: number } }).response?.status
  if (status === 404 || status === 405)
    throw new Error(`This server cannot ${cannot} yet. Try again when the update is over.`)
  throw e
}

const start = () =>
  press('Start session', async () => {
    const asked = ask.value
    const reserving = reserve.value
    const sent = startSession(templateId.value!, asked, reserving)
    const next = await (asked ? sent.catch(older('ask before each device')) : sent)
    notReserving.value = reserving && next.session && !next.session.reserve ? next.session.id : null
    return next
  })

function allow(id: number) {
  const entry = choices.value[id]
  const typed = Object.fromEntries(Object.entries(entry?.typed ?? {}).filter(([, value]) => value)) as SessionChoice
  if (!entry || !Object.keys(typed).length) return press('Set up', () => setUp(id))
  entry.refusal = ''
  return press(
    'Set up',
    () => setUpWith(id, typed).catch(older('change them for one device')),
    (message) => {
      entry.refusal = message
    },
  )
}
const leave = (id: number) => press('Skip', () => skip(id))
const stop = () => press('Stop session', stopSession)
const retry = (id: number) => press('Set up again', () => setUpAgain(id))
const search = (id: number) => press('Look again', () => lookAgain(id))

// A name was saved: it is shown at once, and an answer under way, which has the old one, is dropped.
function named(saved: Device) {
  const row = answer.value?.devicesSetUp?.find((d) => d.deviceId === saved.id)
  if (row) Object.assign(row, { name: saved.name, updatedAt: saved.updated_at })
  reads++
  void read()
}

// A hidden page reads nothing (see read); on return it reads at once.
function visibilityChanged() {
  if (hidden()) return
  void read()
  void readTemplates()
}

onMounted(() => {
  document.addEventListener('visibilitychange', visibilityChanged)
  void read()
  void readTemplates()
})

onBeforeUnmount(() => {
  gone = true
  clearTimeout(timer)
  document.removeEventListener('visibilitychange', visibilityChanged)
})
</script>

<style scoped>
.session { border: 1px solid #e5e7eb; padding: 20px; border-radius: 8px; background: white; }
.session p { margin: 8px 0; }
form { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; max-width: 520px; }
label { font-weight: 500; color: #374151; }
.check { display: flex; align-items: center; gap: 8px; }
select { padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-size: 14px; min-width: 260px; }
table { width: 100%; border-collapse: collapse; margin-top: 16px; }
th, td { text-align: left; padding: 8px; border-bottom: 1px solid #e5e7eb; }
td:nth-child(-n + 3) { white-space: nowrap; }
.help-text { font-size: 14px; color: #6b7280; }
.session .ended { margin-top: 24px; }
.warning { padding: 8px 12px; background: #fef3c7; color: #92400e; border-radius: 6px; }
.error { padding: 8px 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.primary-button { padding: 10px 20px; background: #2563eb; color: white; border: none; border-radius: 6px; cursor: pointer; font-weight: 500; }
.primary-button:disabled, .secondary-button:disabled { opacity: 0.5; cursor: not-allowed; }
.secondary-button { padding: 8px 16px; background: #e5e7eb; border: none; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; display: inline-block; }
td .secondary-button { padding: 4px 10px; margin-left: 8px; }
td span.help-text { margin-left: 8px; }
/* A sentence or three: without a width of its own the column gets a word or two a line on a narrow screen. */
.reservation { margin-top: 4px; min-width: 16rem; }
.choice-row td { white-space: normal; background: #f9fafb; }
.choice { display: grid; grid-template-columns: max-content minmax(0, 320px); align-items: center; gap: 6px 16px; max-width: none; }
.choice input { padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-size: 14px; }
</style>
