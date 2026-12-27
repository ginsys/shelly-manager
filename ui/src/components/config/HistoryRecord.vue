<template>
  <div class="history-item">
    <div class="history-head">
      <span class="when">{{ formatDate(entry.timestamp) }}</span>
      <div class="what"><slot /></div>
      <button class="btn" :data-testid="`history-toggle-${entry.id}`" @click="open = !open">
        {{ open ? 'Hide' : 'Show' }}
      </button>
    </div>
    <template v-if="open">
      <slot name="shown" />
      <ConfigView v-if="isSettings(entry.config)" :config="entry.config" :expand-all="true" />
      <pre v-else-if="entry.config" class="code-view">{{ entry.config }}</pre>
      <div v-else class="empty-state">No configuration was recorded for this change.</div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import ConfigView from './ConfigView.vue'
import type { ConfigHistoryEntry } from '@/api/deviceConfig'
import { isSettings } from '@/utils/config-form'

// One stored record of a device: its time, what the caller says of it, and on demand the configuration it holds.
defineProps<{ entry: ConfigHistoryEntry }>()
const open = ref(false)

function formatDate(iso: string) {
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}
</script>

<style scoped>
.history-item { padding: 12px; background: #f9fafb; border: 1px solid #e5e7eb; border-radius: 6px; }
.history-head { display: flex; align-items: flex-start; gap: 12px; }
.when { color: #64748b; font-size: 13px; min-width: 130px; }
.what { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:hover { background: #f8fafc; }
.code-view { background: #f8fafc; padding: 12px; border-radius: 6px; overflow-x: auto; font-family: ui-monospace, monospace; font-size: 13px; margin: 0; }
.empty-state { padding: 24px; text-align: center; color: #64748b; }
</style>
