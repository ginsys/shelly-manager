<template>
  <!-- Announced once, when the first change is made: not at each letter. -->
  <span class="said" role="status">{{ changed ? 'You have changes that are not saved.' : '' }}</span>
  <p v-if="!changed && saved" class="saved" role="status" data-testid="saved-here">{{ saved }}</p>
  <div v-if="changed" class="change-bar" data-testid="change-bar">
    <div class="list">
      <strong>{{ changes.length === 1 ? '1 change, not saved:' : changes.length > 1 ? `${changes.length} changes, not saved:` : 'Changes not saved.' }}</strong>
      <ul>
        <li v-for="change in changes" :key="change.path">{{ change.name }}: {{ change.text }}</li>
      </ul>
      <p v-if="changes.some(joinsNetwork)" class="warn" data-testid="network-warning">
        This changes how the device joins your network. A wrong name, password or address cuts it off from Shelly Manager.
      </p>
      <p v-if="stale" class="failed" role="alert" data-testid="overrides-stale">
        The saved overrides changed while you were editing (a rollback does this). Your changes are kept, but saving is off:
        Discard loads the saved overrides, and you can enter your changes again.
      </p>
      <ul v-if="errors.length > 0" class="failed" data-testid="override-save-errors">
        <li v-for="err in errors" :key="`${err.path} ${err.message}`">{{ err.name }}: {{ err.message }}</li>
      </ul>
    </div>
    <div class="buttons">
      <button class="btn" data-testid="discard-changes" :disabled="saving" @click="emit('discard')">Discard</button>
      <button
        class="btn primary"
        data-testid="save-overrides"
        :disabled="saving || stale || !valid"
        :title="stale ? 'The saved overrides changed: Discard to load them' : valid ? undefined : 'Fix the invalid fields first'"
        @click="emit('save')"
      >
        {{ saving ? 'Saving...' : 'Save only' }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { FieldError } from '@/api/templates'
import { joinsNetwork, type SettingsChange } from '@/utils/settingsChanges'

// What the open changes of the Settings tab are, and the two things to do with them.
defineProps<{
  changed: boolean
  changes: SettingsChange[]
  // What to say once a save worked.
  saved?: string
  saving: boolean
  stale: boolean
  valid: boolean
  // What the server refused on the last save, and what keeps Save off now.
  errors: (FieldError & { name: string })[]
}>()
const emit = defineEmits<{ save: []; discard: [] }>()
</script>

<style scoped>
.said { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
.saved { margin: 0; padding: 12px; background: #f0fdf4; border: 1px solid #86efac; color: #166534; border-radius: 8px; }
.change-bar { position: sticky; bottom: 0; z-index: 10; display: flex; flex-wrap: wrap; align-items: flex-end; gap: 12px; padding: 12px 16px; background: #fffbeb; border: 1px solid #fcd34d; border-radius: 8px; box-shadow: 0 -2px 8px rgba(0, 0, 0, 0.08); font-size: 14px; }
.list { flex: 1 1 320px; max-height: 40vh; overflow: auto; overflow-wrap: anywhere; }
ul { margin: 4px 0 0; padding-left: 20px; }
.warn { margin: 8px 0 0; color: #92400e; font-weight: 600; }
.failed { margin: 8px 0 0; color: #991b1b; }
.buttons { display: flex; flex-wrap: wrap; gap: 8px; margin-left: auto; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
</style>
