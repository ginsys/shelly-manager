<template>
  <section class="check" data-testid="check-card">
    <h2>Scheduled check</h2>
    <p class="note">A check reads each device that has saved settings and compares it with them.</p>
    <div v-if="loadError" class="err" role="alert" data-testid="check-load-error">
      {{ loadError }} <button type="button" data-testid="check-retry" @click="load">Retry</button>
    </div>
    <template v-else-if="check">
      <p v-if="!check.allowed" class="refused" data-testid="check-refused">
        This server checks no device automatically: its configuration sets <code>drift.scheduler_enabled</code> to false,
        in its file or in the variable <code>SHELLY_DRIFT_SCHEDULER_ENABLED</code>. Remove that setting, or set it to
        true, and restart the server.
      </p>
      <p>
        <label>
          <input
            v-model="enabled"
            type="checkbox"
            role="switch"
            data-testid="check-enabled"
            :disabled="locked"
            @change="save({ enabled })"
          />
          Check all devices automatically
        </label>
      </p>
      <p class="times">
        <label for="check-often">How often</label>
        <select id="check-often" v-model="often" data-testid="check-often" :disabled="locked" @change="saveOften">
          <option value="hour">Every hour</option>
          <option value="six">Every 6 hours</option>
          <option value="day">Every day</option>
          <option value="week">Every week, on {{ WEEKDAYS[stored.weekday] }}</option>
          <option v-if="often === 'other'" value="other" disabled>Another time</option>
        </select>
        <template v-if="stored.often === 'day' || stored.often === 'week'">
          <span class="at">
            <label for="check-time">At</label>
            <input
              id="check-time"
              v-model="time"
              type="time"
              data-testid="check-time"
              :disabled="locked"
              @blur="saveTime"
              @keydown.enter="saveTime"
            />
          </span>
          <span data-testid="check-zone">server time ({{ check.time_zone }})</span>
        </template>
      </p>
      <p v-if="stored.often === 'other'" data-testid="check-other">
        Another time is stored: <code>{{ check.cron_spec }}</code>. It stays until you choose one of the four.
      </p>
      <p v-if="saving" role="status" data-testid="check-saving">Saving...</p>
      <p v-if="saveError" class="err" role="alert" data-testid="check-save-error">Saving was not confirmed: {{ saveError }}</p>
      <p data-testid="check-last">{{ check.last_run ? `Last check: ${date(check.last_run)}` : 'No check yet.' }}</p>
      <p v-if="!check.allowed || !check.enabled" data-testid="check-next">Off. No device is read automatically.</p>
      <p v-else-if="check.next_run" data-testid="check-next">Next check: {{ date(check.next_run) }}</p>
      <p><router-link to="/drift/reports">Recent checks</router-link></p>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { getDriftCheck, setDriftCheck, type DriftCheck } from '@/api/drift'
import { cronFor, readCron, WEEKDAYS, type Often } from '@/utils/checkTimes'

const check = ref<DriftCheck | null>(null)
const loadError = ref('')
const saveError = ref('')
const saving = ref(false)

// What the controls show. They are set from the server's answer, and read again when a save fails.
const enabled = ref(false)
const often = ref<Often>('day')
const time = ref('')

const stored = computed(() => readCron(check.value?.cron_spec ?? ''))
const locked = computed(() => saving.value || !check.value?.allowed)

function show() {
  if (!check.value) return
  // A server that may not check shows the switch off, whatever is stored.
  enabled.value = check.value.allowed && check.value.enabled
  often.value = stored.value.often
  time.value = stored.value.time
}

async function load() {
  loadError.value = ''
  // Nothing read earlier is shown, or changed, while this reads.
  check.value = null
  try {
    check.value = await getDriftCheck()
    show()
  } catch (e: any) {
    loadError.value = `The scheduled check could not be read: ${e?.message || 'unknown error'}`
  }
}

async function save(change: { enabled?: boolean; cron_spec?: string }) {
  saving.value = true
  saveError.value = ''
  try {
    check.value = await setDriftCheck(change)
  } catch (e: any) {
    saveError.value = e?.message || 'unknown error'
    // The change may have reached the server, with only the answer lost.
    await load()
  } finally {
    show()
    saving.value = false
  }
}

function saveOften() {
  if (often.value === 'other') return
  void save({ cron_spec: cronFor(often.value, stored.value.time, stored.value.weekday) })
}

// The time is saved when the field is left or on Enter, never on a key press: half a time is a time too.
function saveTime() {
  const { often: kind, time: was, weekday } = stored.value
  if (saving.value || (kind !== 'day' && kind !== 'week')) return
  if (!time.value) time.value = was
  if (time.value !== was) void save({ cron_spec: cronFor(kind, time.value, weekday) })
}

const date = (value: string) => new Date(value).toLocaleString()

onMounted(load)
</script>

<style scoped>
.check { margin-top: 24px; }
.check h2 { font-size: 16px; margin: 0 0 4px; }
.check p { margin: 8px 0; max-width: 40rem; }
.note { color: #4b5563 }
.times { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.at { display: inline-flex; align-items: center; gap: 8px; }
.refused { padding: 8px 12px; background: #fef9c3; border: 1px solid #eab308; border-radius: 6px; color: #713f12; }
.err { color: #b91c1c }
</style>
