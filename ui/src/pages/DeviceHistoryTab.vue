<template>
  <div class="tab" data-testid="tab-history">
    <!-- The store sets its error only when a load fails. -->
    <div v-if="store.error" class="card error">{{ store.error }}</div>

    <!-- A rollback replaces the overrides, so the card keeps Roll back off while the editor is open. -->
    <DesiredRollbackCard
      :device-id="deviceId"
      :current="store.desiredConfig"
      :templates="store.templates"
      :editing="editing"
      :ready="!store.loading && !store.error && store.status !== null"
      :ended-late="endedLate"
      @refresh="handleRefresh"
    />

    <div class="card" data-testid="history-card">
      <div class="header-row">
        <h2>History</h2>
      </div>
      <div v-if="historyError" class="live-error" data-testid="history-error">{{ historyError }}</div>
      <div v-else-if="history.length > 0" class="history-list">
        <div v-for="entry in history" :key="entry.id" class="history-item" data-testid="history-entry">
          <div class="history-head">
            <span>{{ formatDate(entry.timestamp) }}</span>
            <span class="pill">{{ entry.source }}</span>
            <span class="history-user">{{ entry.user || '-' }}</span>
            <div class="spacer" />
            <button class="btn" :data-testid="`history-toggle-${entry.id}`" @click="toggleHistoryEntry(entry.id)">
              {{ openEntries.has(entry.id) ? 'Hide' : 'Show' }}
            </button>
          </div>
          <template v-if="openEntries.has(entry.id)">
            <ConfigView v-if="isSettings(entry.config)" :config="entry.config" :expand-all="true" />
            <pre v-else-if="entry.config" class="code-view">{{ entry.config }}</pre>
            <div v-else class="empty-state">No configuration was recorded for this change.</div>
          </template>
        </div>
      </div>
      <div v-else-if="historyLoaded" class="empty-state" data-testid="history-empty">
        No history yet.
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import { settingsReads } from '@/components/devices/settingsReads'
import ConfigView from '@/components/config/ConfigView.vue'
import DesiredRollbackCard from '@/components/config/DesiredRollbackCard.vue'
import { getConfigHistory, type ConfigHistoryEntry } from '@/api/deviceConfig'
import { isSettings } from '@/utils/config-form'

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
const openEntries = ref<Set<number>>(new Set())

function formatDate(iso: string) {
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

function toggleHistoryEntry(entryId: number) {
  const next = new Set(openEntries.value)
  if (!next.delete(entryId)) next.add(entryId)
  openEntries.value = next
}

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

async function handleRefresh() {
  emit('changed')
  void loadHistory()
  await loadStore()
}

// A read that ends while this tab is shown may have added a row.
watch(() => settingsReads.value[props.deviceId], (now) => {
  if (now && !now.busy && !now.failed) void loadHistory()
})

onMounted(() => {
  void loadHistory()
  // The Settings tab of this page may have loaded the store already.
  if (store.status === null && !store.loading) void loadStore()
})
</script>

<style scoped>
.tab { display: flex; flex-direction: column; gap: 12px; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.error { color: #b91c1c; text-align: center; }
.header-row { display: flex; align-items: center; margin-bottom: 16px; }
.header-row h2 { margin: 0; font-size: 16px; }
.spacer { flex: 1; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:hover { background: #f8fafc; }
.live-error { padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.empty-state { padding: 24px; text-align: center; color: #64748b; background: #f9fafb; border-radius: 6px; }
.history-list { display: flex; flex-direction: column; gap: 8px; }
.history-item { padding: 12px; background: #f9fafb; border: 1px solid #e5e7eb; border-radius: 6px; }
.history-head { display: flex; align-items: center; gap: 12px; }
.history-user { color: #64748b; }
.pill { padding: 2px 8px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #e0e7ff; color: #3730a3; }
.code-view { background: #f8fafc; padding: 12px; border-radius: 6px; overflow-x: auto; font-family: ui-monospace, monospace; font-size: 13px; margin: 0; }
</style>
