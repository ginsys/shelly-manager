<template>
  <div class="run-result" :data-testid="`run-result-${runId}`">
    <p v-if="loading" class="hint">Loading the run...</p>
    <div v-else-if="error" class="failed" role="alert">
      <span>{{ error }}</span>
      <button class="retry" @click="load">Retry</button>
    </div>
    <template v-else-if="run">
      <p class="hint">
        What this run found. For how the devices are now, see
        <router-link to="/devices/differences" class="rowlink">Settings that differ</router-link>.
      </p>
      <DifferencesList :devices="run.devices" :schemas="run.schemas" />
      <section v-if="run.unchecked.length > 0" data-testid="run-unchecked">
        <h2>Could not be checked</h2>
        <ul>
          <li v-for="d in run.unchecked" :key="d.id">
            <span v-if="d.gone">{{ d.name || `Device ${d.id}` }} (deleted since this run)</span>
            <router-link v-else :to="`/devices/${d.id}/settings`" class="rowlink">{{ d.name || `Device ${d.id}` }}</router-link>:
            {{ words(d.reason) }}
          </li>
        </ul>
      </section>
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useDriftStore } from '@/stores/drift'
import DifferencesList from '@/components/config/DifferencesList.vue'
import type { DriftRunDetail, DriftRunFailure } from '@/api/drift'
import { FAILED } from '@/utils/settingsSent'

// One run of a schedule with what it found, read each time it is opened.
const props = defineProps<{ scheduleId: number; runId: number }>()

// The two reasons that only a run has; the others keep the words of the device list.
const RUN_ONLY = {
  other_device: 'Another device answers at its address, or it does not say which device it is.',
  device_removed: 'This device was removed.',
}

// A server of a newer version, running beside this one during an update, can send another reason.
const words = (reason: DriftRunFailure) =>
  reason === 'other_device' || reason === 'device_removed' ? RUN_ONLY[reason] : (FAILED[reason] ?? FAILED.read_failed)[0]

const store = useDriftStore()
const run = ref<DriftRunDetail | null>(null)
const loading = ref(false)
const error = ref('')

async function load() {
  loading.value = true
  error.value = ''
  try {
    run.value = await store.fetchRun(props.scheduleId, props.runId)
  } catch (e: any) {
    error.value = `The run could not be loaded: ${e?.message || 'unknown error'}`
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.run-result { padding: 4px 0 12px; }
h2 { font-size: 16px; margin: 12px 0 4px; }
.hint { margin: 0; color: #475569; }
ul { margin: 4px 0 0; padding-left: 20px; }
li { margin: 2px 0; }
.rowlink { color: #2563eb; text-decoration: none; }
.rowlink:hover { text-decoration: underline; }
.failed { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 8px 12px; background: #fee2e2; color: #b91c1c; border-radius: 6px; }
.retry { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
</style>
