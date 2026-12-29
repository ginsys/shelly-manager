<template>
  <div v-if="state && state.automatic !== undefined" class="search-switch">
    <label>
      <input
        type="checkbox"
        :checked="state.automatic"
        :disabled="switching"
        data-testid="search-automatic"
        @change="setAutomatic"
      />
      Search by itself every 15 minutes
    </label>
    <p v-if="!state.automatic" class="small">
      Finds new devices and changed addresses every 15 minutes, reads the settings of each device found, and sends the
      login of the base template to a device that asks for one.
    </p>
    <p v-if="state.automatic && state.base_template_unreadable" class="error">
      The base template could not be read, so no search starts by itself. See the server log.
    </p>
    <p v-if="switchError" class="error" role="alert">The switch could not be saved.</p>
  </div>

  <div v-if="shown" class="search-state" role="status" data-testid="search-state">
    <p v-if="unread" data-testid="search-unread">The state of the {{ isCheck ? 'check' : 'search' }} could not be read.</p>
    <p v-if="notUsed !== null" data-testid="search-already-running">
      <template v-if="isCheck">A check of the devices was running, so the search did not start.</template>
      <template v-else>A search was already running.</template>
      <template v-if="notUsed"> The login you entered was not used.</template>
    </p>
    <p v-if="checkRefused" data-testid="check-already-running">
      <template v-if="isCheck">A check was already running.</template>
      <template v-else>A search for devices was running, so the check did not start.</template>
    </p>
    <p v-if="checkError" class="error" role="alert">{{ checkError }}</p>

    <!-- Only what the check did. What the devices are now is in the column and the line above the table. -->
    <p v-if="someChecked" data-testid="check-ticked-result">
      <template v-if="someChecked.found === 0">None of the ticked devices exists any more. Nothing was checked.</template>
      <template v-else>Check of the ticked devices finished {{ outcome(someChecked) }}</template>
    </p>
    <p v-if="lastCheck" data-testid="check-result">
      Last check{{ someChecked ? ' of all devices' : '' }} finished {{ outcome(lastCheck) }}
    </p>

    <template v-if="isCheck">
      <p v-if="state?.status === 'running'" data-testid="check-running">
        Checking devices: {{ state.read }} of {{ state.found }}.
      </p>
      <p v-else-if="state?.status === 'stopped'">The last check stopped before it finished. Start it again.</p>
      <p v-else-if="state?.status === 'failed'">The last check failed. See the server log.</p>
      <p v-if="state?.last_search_at" data-testid="search-last">
        Last search finished {{ when(state.last_search_at) }}.
      </p>
    </template>

    <template v-else-if="state?.status === 'running'">
      <p data-testid="search-running">
        Searching for devices<template v-if="state.networks.length"> on {{ state.networks.join(', ') }}</template>…
      </p>
      <p v-if="state.phase === 'reading'">Reading device settings: {{ state.read }} of {{ state.found }}.</p>
    </template>

    <template v-else-if="state?.status === 'done'">
      <p data-testid="search-result">
        Last search finished {{ finished }}:
        <template v-if="state.found === 0">no devices found.</template>
        <template v-else>{{ devices(state.found) }} found, {{ state.new }} new.</template>
      </p>
      <!-- An ended search has tried every found device, so the others are those without a problem. -->
      <p v-if="state.found > 0" data-testid="search-read">
        Settings were read for {{ devices(state.found - state.problems.length) }}.
      </p>
      <p v-if="state.timed_out" data-testid="search-timed-out">
        The search ran out of time. Some addresses were not searched.
      </p>
      <template v-if="state.problems.length">
        <p>Settings could not be read for {{ devices(state.problems.length) }}:</p>
        <ul data-testid="search-problems">
          <li v-for="(p, i) in state.problems" :key="i">
            <router-link v-if="p.reason === 'stored_login_refused'" :to="`/devices/${p.device_id}`">
              {{ p.name }} ({{ p.ip }})
            </router-link>
            <template v-else>{{ p.name }}<template v-if="p.ip"> ({{ p.ip }})</template></template>:
            {{ reasons[p.reason] }}<template v-if="p.reason === 'stored_login_refused'">. Change it on the device's page.</template>
          </li>
        </ul>
      </template>
      <p v-if="needLogin > 0" data-testid="search-need-login">
        {{ devices(needLogin) }} still {{ needLogin === 1 ? 'needs' : 'need' }} a login. Search again with
        {{ needLogin === 1 ? 'its' : 'their' }} password.
      </p>
    </template>

    <p v-else-if="state?.status === 'stopped'">The last search stopped before it finished. Start it again.</p>
    <p v-else-if="state?.status === 'failed'">The last search failed. See the server log.</p>

    <div v-if="state?.last_change" data-testid="search-change">
      <p>Last change, {{ when(state.last_change.at) }}:</p>
      <p v-if="state.last_change.new.length">New: {{ state.last_change.new.join(', ') }}.</p>
      <p v-for="(m, i) in state.last_change.moved" :key="i">
        <template v-if="!m.to">Address not known: {{ m.name }} (was {{ m.from }}).</template>
        <template v-else-if="!m.from">Address found again: {{ m.name }}, {{ m.to }}.</template>
        <template v-else>New address: {{ m.name }}, {{ m.from }} → {{ m.to }}.</template>
      </p>
    </div>
  </div>

  <div v-if="dialog" class="modal-overlay" @click.self="close">
    <form class="dialog-card" data-testid="search-dialog" @submit.prevent="start" @keydown.esc="close">
      <h2>Search for devices</h2>
      <p v-if="state && state.configured_networks.length">
        Shelly Manager searches these networks: {{ state.configured_networks.join(', ') }}.
      </p>
      <p v-else-if="state">No network is set in discovery.networks.</p>
      <p>If a device asks for a login, enter it here. It is saved for each device that accepts it.</p>
      <p v-if="state?.base_login_template" data-testid="search-base-login">
        A device that asks for a login and has none saved gets the one you enter here first, then the one of the base
        template "{{ state.base_login_template }}".
      </p>
      <label>
        Username
        <input v-model="username" type="text" autocomplete="off" data-testid="search-username" />
      </label>
      <label>
        Password
        <input v-model="password" type="password" autocomplete="new-password" data-testid="search-password" />
      </label>
      <p class="small">A Gen1 device receives the login unencrypted.</p>
      <p v-if="startError" class="error" role="alert">{{ startError }}</p>
      <div class="buttons">
        <button type="button" class="btn" @click="close">Cancel</button>
        <button type="submit" class="primary-button" :disabled="starting" data-testid="search-start">
          Start search
        </button>
      </div>
    </form>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  getDeviceSearch,
  setSearchByItself,
  startDeviceCheck,
  startDeviceSearch,
  type DeviceSearch,
} from '../../api/discovery'
import { reasons } from './searchReasons'

const emit = defineEmits<{ finished: [] }>()

const state = ref<DeviceSearch | null>(null)
const unread = ref(false)
// Set when a start met a running search: true when a password was entered, and so not used.
const notUsed = ref<boolean | null>(null)
const dialog = ref(false)
const starting = ref(false)
const startError = ref('')
const username = ref('admin')
const password = ref('')

// Set when the check was pressed while a search or a check ran, and why it did not start.
const checkRefused = ref(false)
const checkError = ref('')

const running = computed(() => state.value?.status === 'running')
// The search and the check share one state: it says which of the two ran last.
const isCheck = computed(() => state.value?.kind === 'check')
const shown = computed(
  () =>
    unread.value ||
    notUsed.value !== null ||
    checkRefused.value ||
    checkError.value !== '' ||
    (state.value !== null && state.value.status !== 'never'),
)
const when = (time?: string) => (time ? new Date(time).toLocaleString() : '')
const finished = computed(() => when(state.value?.ended_at))
interface Checked {
  ended_at?: string
  found: number
  problems: number
}

// The check of the last run, where that run is a check that is done.
const checked = computed<Checked | null>(() => {
  const s = state.value
  if (!s || !isCheck.value || s.status !== 'done') return null
  return { ended_at: s.ended_at, found: s.found, problems: s.problems.length }
})
const someChecked = computed(() => (state.value?.some_devices ? checked.value : null))
// The check of all devices: the one that just ended, or the one kept from before while a search or a
// check of some devices is the last run.
const lastCheck = computed<Checked | null>(() => {
  const s = state.value
  if (!s) return null
  if (!isCheck.value || someChecked.value) return s.last_check ?? null
  return checked.value
})
const outcome = (c: Checked) => {
  const at = `${when(c.ended_at)}: `
  if (c.found === 0) return `${at}no devices to check.`
  const failed = c.problems ? ` ${c.problems} could not be checked.` : ''
  return `${at}${c.found - c.problems} of ${devices(c.found)} checked.${failed}`
}

const switching = ref(false)
const switchError = ref(false)

async function setAutomatic(event: Event) {
  const input = event.target as HTMLInputElement
  const on = input.checked
  switching.value = true
  switchError.value = false
  try {
    await setSearchByItself(on)
    if (state.value) state.value = { ...state.value, automatic: on }
  } catch {
    switchError.value = true
    input.checked = !on
  }
  switching.value = false
  await read()
}
const needLogin = computed(
  () => (state.value?.problems ?? []).filter((p) => p.reason === 'login_needed' || p.reason === 'login_refused').length,
)

const devices = (n: number) => `${n} ${n === 1 ? 'device' : 'devices'}`

let timer: ReturnType<typeof setTimeout> | undefined
let gone = false
// Only the answer of the latest read counts.
let reads = 0
// A search or a check that this page saw running, or started: its end reloads the list.
let awaited = false

async function read() {
  clearTimeout(timer)
  const mine = ++reads
  const before = state.value
  try {
    const next = await getDeviceSearch()
    if (gone || mine !== reads) return
    state.value = next
    unread.value = false
    if (next.status === 'running') {
      awaited = true
    } else if (awaited || (before && before.ended_at !== next.ended_at)) {
      // Another end time is a run this page did not see end: the list can be older than it.
      awaited = false
      emit('finished')
    }
  } catch {
    if (gone || mine !== reads) return
    unread.value = true
  }
  // Often while a search runs, or one that was awaited could not be read; else once a minute, for a
  // search that the server starts by itself.
  timer = setTimeout(read, running.value || awaited ? 2000 : 60000)
}

function open() {
  username.value = 'admin'
  password.value = ''
  startError.value = ''
  dialog.value = true
  // The base template the window names can have changed since the last read: the window names one
  // only from a read made now.
  if (state.value) state.value = { ...state.value, base_login_template: undefined }
  void read()
}

function close() {
  password.value = ''
  dialog.value = false
}

async function start() {
  if (starting.value) return
  starting.value = true
  startError.value = ''
  notUsed.value = null
  checkRefused.value = false
  checkError.value = ''
  const typed = password.value
  try {
    const already = await startDeviceSearch(username.value, typed)
    notUsed.value = already ? typed !== '' : null
    awaited = true
    close()
    await read()
  } catch (e: any) {
    startError.value = e?.message || 'The search could not be started'
    // The answer can be lost after the server started the search, so ask what runs. One that has
    // ended already reloads the list too.
    awaited = true
    await read()
  } finally {
    starting.value = false
  }
}

// check starts a check of the named devices, or of all of them.
async function check(deviceIds?: number[]) {
  if (starting.value) return
  starting.value = true
  notUsed.value = null
  checkRefused.value = false
  checkError.value = ''
  try {
    checkRefused.value = await startDeviceCheck(deviceIds)
  } catch (e: any) {
    checkError.value = e?.response?.data?.error?.message || e?.message || 'The check could not be started'
  }
  // As for a search, an answer can be lost after the server started the check.
  awaited = true
  await read()
  starting.value = false
}

onMounted(read)
onBeforeUnmount(() => {
  gone = true
  clearTimeout(timer)
})

// `dialog` says that the search dialog covers the page; `read` asks for the last run again.
defineExpose({ open, check, read, running, dialog })
</script>

<style scoped>
.search-state { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 12px 16px; }
.search-state p { margin: 4px 0; }
.search-switch p { margin: 4px 0; }
.search-switch label { display: flex; align-items: center; gap: 6px; }
.search-state ul { margin: 4px 0; padding-left: 20px; }
.modal-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0,0,0,0.5); display: flex; align-items: center; justify-content: center; z-index: 1000; }
.dialog-card { background: white; padding: 24px; border-radius: 8px; max-width: 480px; width: 90%; max-height: 90vh; overflow-y: auto; display: flex; flex-direction: column; gap: 10px; }
.dialog-card h2, .dialog-card p { margin: 0; }
.dialog-card label { display: flex; flex-direction: column; gap: 4px; }
.dialog-card input { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 6px; }
.small { font-size: 12px; color: #475569; }
.error { color: #b91c1c; }
.buttons { display: flex; justify-content: flex-end; gap: 8px; }
.btn { padding: 6px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
.primary-button { padding: 8px 16px; background: #2563eb; color: white; border: none; border-radius: 6px; cursor: pointer; font-weight: 500; }
.primary-button:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
