<template>
  <div class="page">
    <h1>Settings that differ</h1>
    <p data-testid="differences-intro">
      From the last reading of each device. No device is contacted here: to read them again, press Check all devices
      on the <router-link to="/">Devices page</router-link>.
    </p>

    <div v-if="loading" class="state">Loading...</div>
    <ErrorState
      v-else-if="error"
      title="Could not load the differences"
      :message="error"
      :retryable="true"
      @retry="load"
    />
    <template v-else-if="found">
      <p v-if="found.devices.length === 0" data-testid="differences-none">{{ none }}</p>
      <DifferencesList v-else :devices="found.devices" :schemas="found.schemas" />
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
import DifferencesList from '@/components/config/DifferencesList.vue'
import ErrorState from '@/components/shared/ErrorState.vue'

const found = ref<DeviceDifferences | null>(null)
const loading = ref(true)
const error = ref('')

async function load() {
  loading.value = true
  error.value = ''
  try {
    found.value = await getDeviceDifferences()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

const none = computed(() => (found.value?.not_compared
  ? 'No difference found in the devices that could be compared.'
  : 'No device has a setting that differs, and none waits for a send.'))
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
p { margin: 0; }
.state { padding: 16px; text-align: center; color: #64748b; }
.legend { font-size: 12px; color: #475569; }
</style>
