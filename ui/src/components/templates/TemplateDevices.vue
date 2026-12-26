<template>
  <div class="card" data-testid="template-devices">
    <h2 class="h2">Devices for this template</h2>

    <ul v-if="results.length > 0" class="results" role="status" data-testid="assign-results">
      <li v-for="result in results" :key="result.id" :class="{ failed: result.failed }">{{ result.text }}</li>
    </ul>

    <ErrorDisplay :error="error" :show-retry="false" @dismiss="clearError" />
    <p v-if="loading && devices === null" class="hint">Checking the devices...</p>
    <p v-if="devices !== null && devices.length === 0" class="hint">No devices are known yet.</p>

    <section v-if="uses.length > 0" data-testid="group-uses">
      <h3>Uses it</h3>
      <ul>
        <li v-for="device in uses" :key="device.id">
          <span class="device">{{ label(device) }}</span>
          <button class="btn" :disabled="busy" :aria-label="`Remove from ${device.name}`" @click="remove(device)">
            Remove
          </button>
          <span v-for="note in notes(device)" :key="note" class="note">{{ note }}</span>
        </li>
      </ul>
    </section>

    <form v-if="canTake.length > 0" data-testid="group-can" @submit.prevent="assignSelected">
      <fieldset :disabled="busy">
        <legend>Can take it</legend>
        <ul>
          <li v-for="device in canTake" :key="device.id">
            <label class="device">
              <input v-model="selected" type="checkbox" :value="device.id" />
              {{ label(device) }}
            </label>
            <span v-for="note in notes(device)" :key="note" class="note">{{ note }}</span>
          </li>
        </ul>
        <button type="submit" class="btn primary" :disabled="selected.length === 0">Assign selected</button>
        <p class="hint">
          Added last: it is merged after the device's other templates, and the device's overrides after it. Stored
          only; nothing is sent before Apply. Apply reads the device and may still refuse.
        </p>
      </fieldset>
    </form>

    <section v-if="cannotTake.length > 0" data-testid="group-cannot">
      <h3>Cannot take it</h3>
      <ul>
        <li v-for="device in cannotTake" :key="device.id">
          <span class="device">{{ label(device) }}</span>
          <span v-for="note in notes(device)" :key="note" class="note">{{ note }}</span>
        </li>
      </ul>
    </section>

    <section v-if="unchecked.length > 0" data-testid="group-unchecked">
      <h3>Could not be checked</h3>
      <ul>
        <li v-for="device in unchecked" :key="device.id">
          <span class="device">{{ label(device) }}</span>
          <span v-for="note in notes(device)" :key="note" class="note">{{ note }}</span>
        </li>
      </ul>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  assignTemplateToDevice,
  getTemplateFit,
  type TemplateFitDevice,
  type TemplateFitSetting,
} from '@/api/templates'
import { removeDeviceTemplateNew } from '@/api/configNew'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import { useError } from '@/composables/useError'
import { useLateFailure } from '@/composables/useNotice'

// revision changes each time the page has read the template anew, after a save for one.
const props = defineProps<{ templateId: number; deviceType?: string; revision?: number }>()

// null until the first answer.
const devices = ref<TemplateFitDevice[] | null>(null)
const loading = ref(false)
const working = ref(false)
const selected = ref<number[]>([])
const results = ref<{ id: number; text: string; failed: boolean }[]>([])
// The one error here is a failed read. After the page was left it has nothing to tell, so it stays off
// the app notice, which may hold the failures of an assign.
const { error, setError, clearError } = useError()
const reportLate = useLateFailure()
// No action while the list is being read: what it shows may be out of date.
const busy = computed(() => working.value || loading.value)

const cannot = (d: TemplateFitDevice) => d.other_model || d.unknown_generation || d.blocked.length > 0
const uses = computed(() => (devices.value ?? []).filter(d => d.assigned))
const others = computed(() => (devices.value ?? []).filter(d => !d.assigned))
const unchecked = computed(() => others.value.filter(d => d.check_failed))
const cannotTake = computed(() => others.value.filter(d => !d.check_failed && cannot(d)))
const canTake = computed(() => others.value.filter(d => !d.check_failed && !cannot(d)))

const label = (d: TemplateFitDevice) => `${d.name || `Device ${d.id}`} (${d.model || 'unknown model'})`
const names = (settings: TemplateFitSetting[]) => settings.map(s => s.name).join(', ')

function notes(d: TemplateFitDevice): string[] {
  const lines: string[] = []
  if (d.check_failed) lines.push(`Could not be checked: ${d.check_failed}`)
  if (d.other_model) lines.push(`This template is made for ${props.deviceType}`)
  if (d.unknown_generation) lines.push('Its stored settings give no generation that Apply works with')
  if (d.blocked.length > 0) lines.push(`Apply refuses with this template: ${names(d.blocked)}`)
  if (d.already_refused.length > 0) {
    // A template of another model is not checked against a device that does not use it.
    const also = d.other_model && !d.assigned ? '' : ', also without this template'
    lines.push(`Apply refuses this device already${also}: ${names(d.already_refused)}`)
  }
  return lines
}

// Only the answer to the newest read counts: a save and an assign can each start one.
let reads = 0

async function load() {
  const read = ++reads
  loading.value = true
  try {
    const answer = await getTemplateFit(props.templateId)
    if (read !== reads) return
    clearError()
    devices.value = answer
    const open = new Set(canTake.value.map(d => d.id))
    selected.value = selected.value.filter(id => open.has(id))
  } catch (e) {
    if (read !== reads) return
    // The old lists may be wrong by now, so they go.
    devices.value = null
    setError(e, { action: 'Check devices', resource: 'Template' })
  } finally {
    if (read === reads) loading.value = false
  }
}

const reason = (e: unknown) =>
  (e as any)?.response?.data?.error?.message || (e as Error)?.message || 'unknown error'

// One request per device, in turn, and one result line for each: a failure leaves the others alone.
async function change(
  list: TemplateFitDevice[],
  send: (device: TemplateFitDevice) => Promise<unknown>,
  done: string,
  refused: string,
  action: string,
) {
  if (working.value) return
  working.value = true
  results.value = []
  clearError()
  const failures: string[] = []
  for (const device of list) {
    try {
      await send(device)
      results.value.push({ id: device.id, text: `${label(device)}: ${done}`, failed: false })
    } catch (e) {
      results.value.push({ id: device.id, text: `${label(device)}: ${refused}: ${reason(e)}`, failed: true })
      failures.push(`${label(device)}: ${reason(e)}`)
    }
  }
  await load()
  working.value = false
  // A page left meanwhile shows no result line. The app holds one notice, so it names every failure,
  // and it comes after the read, whose own failure it would otherwise be replaced by.
  if (failures.length > 0) reportLate(new Error(failures.join('; ')), { action, resource: 'Template' })
}

function assignSelected() {
  const list = canTake.value.filter(d => selected.value.includes(d.id))
  return change(
    list,
    d => assignTemplateToDevice({ deviceId: d.id, templateId: props.templateId }),
    'assigned',
    'not assigned',
    'Assign template',
  )
}

function remove(device: TemplateFitDevice) {
  return change(
    [device],
    d => removeDeviceTemplateNew(d.id, props.templateId),
    'removed',
    'not removed',
    'Remove template',
  )
}

onMounted(load)
watch(() => props.revision, load)
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; padding: 12px; }
.h2 { margin: 0 0 10px; font-size: 16px; }
h3, legend { font-size: 13px; font-weight: 600; margin: 12px 0 4px; padding: 0; }
fieldset { border: 0; margin: 0; padding: 0; }
ul { list-style: none; margin: 0 0 8px; padding: 0; }
li { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 4px 0; }
.device { min-width: 240px; font-size: 14px; }
.note { font-size: 12px; color: #92400e; }
.results li { color: #065f46; }
.results li.failed { color: #b91c1c; }
.hint { font-size: 12px; color: #64748b; margin: 8px 0 0; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
.btn.primary { background: #2563eb; border-color: #2563eb; color: #fff; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
