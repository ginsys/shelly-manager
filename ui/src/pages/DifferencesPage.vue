<template>
  <div class="page">
    <div class="head">
      <h1>Settings that differ</h1>
      <nav class="drift-pages" aria-label="Drift pages" data-testid="drift-pages">
        <router-link class="btn" to="/drift/reports">Past checks</router-link>
        <router-link class="btn" to="/drift/trends">Trends</router-link>
      </nav>
    </div>
    <p data-testid="differences-intro">
      From the last reading of each device. No device is contacted until you send. To read them all again, press Check
      all devices on the <router-link to="/">Devices page</router-link>.
    </p>
    <p v-if="checked" data-testid="differences-check">
      {{ checked }} <router-link v-if="canChange" to="/admin">Change</router-link>
    </p>
    <p v-if="nothing" data-testid="differences-nothing">{{ nothing }}</p>

    <div v-if="found?.devices.length">
      <button
        class="btn primary"
        data-testid="send-open"
        :disabled="run.running.value || chosen.length === 0"
        @click="confirming = true"
      >
        Send to device ({{ chosen.length }})
      </button>
    </div>
    <SendConfirm v-if="confirming" :devices="chosen" @cancel="confirming = false" @send="send" />
    <section v-if="run.rows.value.length" class="results" data-testid="send-results">
      <div class="results-head">
        <h2 role="status" data-testid="send-heading">{{ run.heading.value }}</h2>
        <button
          v-if="run.running.value"
          class="btn"
          data-testid="send-stop"
          :disabled="run.stopped.value"
          @click="run.stop"
        >
          Stop
        </button>
      </div>
      <ul>
        <li v-for="row in run.rows.value" :key="row.id" :data-testid="`send-row-${row.id}`">
          <strong>{{ row.name }}</strong>: {{ row.words }}
        </li>
      </ul>
      <p v-if="reloadFailed" data-testid="send-reload-failed">
        The list could not be loaded again. Reload the page to see it.
      </p>
    </section>

    <div v-if="loading" class="state">Loading...</div>
    <ErrorState
      v-else-if="error"
      title="Could not load the differences"
      :message="error"
      :retryable="true"
      @retry="load"
    />
    <template v-else-if="found">
      <DifferencesList
        v-if="found.devices.length"
        v-model:selected="selected"
        selectable
        :disabled="run.running.value"
        :devices="found.devices"
        :schemas="found.schemas"
      />
      <p v-else-if="!found.not_compared" data-testid="differences-none">
        No device is drifted or waits for a send.
      </p>
      <p v-if="notCompared" data-testid="differences-not-compared">{{ notCompared }}</p>
      <p class="legend" data-testid="differences-legend">
        Passwords, actions, switched-off values and the settings that a send leaves out are not compared.
      </p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { getDeviceDifferences, type DeviceDifferences } from '@/api/devices'
import { getDriftCheck } from '@/api/drift'
import { describeCron } from '@/utils/checkTimes'
import DifferencesList from '@/components/config/DifferencesList.vue'
import SendConfirm from '@/components/config/SendConfirm.vue'
import { useSendRun } from '@/components/devices/sendRun'
import { takeHandedOver } from '@/components/devices/handOver'
import ErrorState from '@/components/shared/ErrorState.vue'

const found = ref<DeviceDifferences | null>(null)
const loading = ref(true)
const error = ref('')

const selected = ref<number[]>([])

// Ticked on the Devices page: ticked here on the first list that loads, and named where it lists them not.
let handed = takeHandedOver()
const nothing = ref('')

function tickHanded(listed: number[]) {
  selected.value = handed.map((d) => d.id)
  const names = handed.filter((d) => !listed.includes(d.id)).map((d) => d.name || `Device ${d.id}`)
  handed = []
  if (names.length === 0) return
  const why = names.length === 1
    ? 'it has no saved settings, or it was sent and no difference is known.'
    : 'each has no saved settings, or was sent and no difference is known.'
  nothing.value = `Nothing to send to ${names.join(', ')}: ${why}`
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    found.value = await getDeviceDifferences()
    tickHanded(found.value.devices.map((d) => d.id))
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

// When the server checks the devices automatically, and when it last did.
const checked = ref('')
const canChange = ref(false)
onMounted(async () => {
  try {
    const check = await getDriftCheck()
    let words = 'This server does not check devices automatically.'
    if (check.allowed) {
      words = check.enabled
        ? `This server checks all devices ${describeCron(check.cron_spec)}.`
        : 'No device is checked automatically.'
    }
    if (check.last_run) words += ` Last check: ${new Date(check.last_run).toLocaleString()}.`
    checked.value = words
    canChange.value = true
  } catch {
    checked.value = 'When devices are checked automatically could not be read.'
  }
})

const chosen = computed(() => (found.value?.devices ?? []).filter((d) => selected.value.includes(d.id)))
const confirming = ref(false)
const reloadFailed = ref(false)

// After a run the list is loaded in place: the old one stays where that fails.
const run = useSendRun(async () => {
  try {
    found.value = await getDeviceDifferences()
  } catch {
    reloadFailed.value = true
  }
})

function send() {
  const devices = chosen.value
  confirming.value = false
  reloadFailed.value = false
  // Nothing stays ticked, so that a second press never sends again to a device a person forgot.
  selected.value = []
  nothing.value = ''
  void run.start(devices)
}

const notCompared = computed(() => {
  const count = found.value?.not_compared ?? 0
  if (count === 0) return ''
  return count === 1
    ? '1 sent device could not be compared. The Devices page lists it.'
    : `${count} sent devices could not be compared. The Devices page lists them.`
})
</script>

<style scoped>
.page { display: flex; flex-direction: column; gap: 8px; }
h1 { font-size: 20px; margin: 0; }
.head { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px; }
.drift-pages { display: flex; flex-wrap: wrap; gap: 8px; }
a.btn { color: inherit; text-decoration: none; }
p { margin: 0; }
.state { padding: 16px; text-align: center; color: #64748b; }
.legend { font-size: 12px; color: #475569; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
.results { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 12px; }
.results-head { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
h2 { font-size: 16px; margin: 0; }
ul { max-height: 320px; overflow-y: auto; margin: 8px 0 0; padding-left: 20px; }
</style>
