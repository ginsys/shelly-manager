<template>
  <div class="tab" data-testid="tab-history">
    <!-- The store sets its error only when a load fails. -->
    <div v-if="store.error" class="card error">{{ store.error }}</div>

    <div class="columns">
      <!-- A rollback replaces the overrides, so the card keeps it off while the editor is open. -->
      <DesiredRollbackCard
        :device-id="deviceId"
        :current="store.desiredConfig"
        :templates="store.templates"
        :schema="schema"
        :editing="editing"
        :ready="!store.loading && !store.error && store.status !== null"
        :ended-late="endedLate"
        @refresh="handleRefresh"
      />

      <div class="card" data-testid="history-card">
        <h2>What the device had</h2>
        <p class="hint">The first read, and each read that found a change.</p>
        <p v-if="history.length >= NEWEST" class="hint" data-testid="history-window">
          Only the newest {{ NEWEST }} stored records are listed.
        </p>
        <div v-if="historyError" class="live-error" data-testid="history-error">{{ historyError }}</div>
        <div v-else-if="reads.length > 0" class="history-list">
          <HistoryRecord v-for="entry in reads" :key="entry.id" :entry="entry" data-testid="history-entry">
            <ChangeList
              v-if="entry.read?.compared"
              :items="entry.read.settings ?? []"
              :own="entry.read.settings?.length ? undefined : entry.read.own"
              :schema="schema"
            />
            <template v-else>{{ entry.read?.first ? 'First read' : 'Read, with no earlier reading to compare with' }}</template>
            <template #shown>
              <p v-if="entry.read?.settings?.length && entry.read.own?.length" class="hint">
                Changed, in the device's own names: {{ entry.read.own.join(', ') }}
              </p>
            </template>
          </HistoryRecord>
        </div>
        <div v-else-if="historyLoaded" class="empty-state" data-testid="history-empty">
          {{ history.length >= NEWEST ? 'No read with a change is among them.' : 'No read of the device is stored.' }}
        </div>
      </div>
    </div>

    <!-- A template, an edit, settings that a read replaced, and reads that earlier versions stored without a change. -->
    <details v-if="others.length > 0" class="card" data-testid="history-other">
      <summary>Other stored records ({{ others.length }})</summary>
      <div class="history-list">
        <HistoryRecord v-for="entry in others" :key="entry.id" :entry="entry" data-testid="history-other-entry">
          <span class="pill">{{ entry.source }}</span> {{ entry.user || '-' }}
        </HistoryRecord>
      </div>
    </details>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import { settingsReadOf } from '@/components/devices/settingsReads'
import ChangeList from '@/components/config/ChangeList.vue'
import DesiredRollbackCard from '@/components/config/DesiredRollbackCard.vue'
import HistoryRecord from '@/components/config/HistoryRecord.vue'
import { getConfigHistory, type ConfigHistoryEntry } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'

// What was set for one device, and what its reads found. The frame makes this tab anew each time it is shown.
const props = defineProps<{
  deviceId: number | string
  // The overrides editor is open on the Settings tab.
  editing: boolean
  // For a rollback that ends after this tab is gone.
  endedLate?: () => boolean
}>()
const emit = defineEmits<{ changed: [] }>()
const store = useDeviceConfigNewStore()

// The history. Its card shows its own failed read, never an alert.
const history = ref<ConfigHistoryEntry[]>([])
const historyLoaded = ref(false)
const historyError = ref<string | null>(null)
// The server answers this many of the newest rows.
const NEWEST = 50
// A read of the device stores an "import" row. One that was compared and names nothing found no setting
// changed: earlier versions stored such rows.
const foundNothing = ({ read }: ConfigHistoryEntry) => !!read?.compared && !read.settings?.length && !read.own?.length
const reads = computed(() => history.value.filter((entry) => entry.source === 'import' && !foundNothing(entry)))
const others = computed(() => history.value.filter((entry) => !reads.value.includes(entry)))

// The names of the form. Without them a setting shows under its typed name.
const schema = ref<ConfigSchema | null>(null)

// Counts the reads of the history. An answer fills the card only while it is the newest read: an
// older refresh that answers last must not replace a newer one.
let historyReadSeq = 0
let gone = false
onUnmounted(() => {
  gone = true
})

async function loadHistory() {
  const seq = ++historyReadSeq
  try {
    const rows = await getConfigHistory(props.deviceId)
    if (gone || historyReadSeq !== seq) return
    history.value = rows
    historyError.value = null
    historyLoaded.value = true
  } catch (e: any) {
    if (gone || historyReadSeq !== seq) return
    history.value = []
    historyError.value = e?.response?.data?.error?.message || e?.message || 'Failed to read the configuration history'
  }
}

async function loadStore() {
  try {
    await store.refresh(props.deviceId)
  } catch (e: any) {
    console.error('Refresh failed:', e)
  }
}

async function loadSchema() {
  try {
    schema.value = await getConfigSchema(undefined, props.deviceId)
  } catch (e: any) {
    console.warn('Failed to load the names of the settings:', e)
  }
}

async function handleRefresh() {
  emit('changed')
  void loadHistory()
  await loadStore()
}

// A read that ends while this tab is shown may have added a row.
watch(() => settingsReadOf(props.deviceId), (now) => {
  if (now && !now.busy && !now.failed) void loadHistory()
})

onMounted(() => {
  void loadHistory()
  void loadSchema()
  // The Settings tab of this page may have loaded the store already.
  if (store.status === null && !store.loading) void loadStore()
})
</script>

<style scoped>
.tab { display: flex; flex-direction: column; gap: 12px; }
.columns { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(460px, 100%), 1fr)); gap: 12px; align-items: start; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.card h2 { margin: 0 0 8px; font-size: 16px; }
.hint { color: #475569; font-size: 13px; margin: 4px 0 8px; }
.error { color: #b91c1c; text-align: center; }
.live-error { padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.empty-state { padding: 24px; text-align: center; color: #64748b; background: #f9fafb; border-radius: 6px; }
.history-list { display: flex; flex-direction: column; gap: 8px; }
details summary { cursor: pointer; font-weight: 600; }
details .history-list { margin-top: 12px; }
.pill { padding: 2px 8px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #e0e7ff; color: #3730a3; }
</style>
