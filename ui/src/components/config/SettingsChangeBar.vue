<template>
  <section ref="region" class="foot" tabindex="-1" aria-label="Save and send">
    <!-- Announced once, when the first change is made: not at each letter. -->
    <span class="said" role="status">{{ changed ? 'You have changes that are not saved.' : '' }}</span>
    <p v-if="!changed && saved && !sending && !end" class="saved" role="status" data-testid="saved-here">{{ saved }}</p>
    <!-- The role=status is always here, so that what comes to stand in it is read out. -->
    <div :class="progress || end ? ['end', progress ? '' : end!.kind] : undefined"
         :data-kind="!progress && end ? end.kind : undefined"
         :data-testid="!progress && end ? 'apply-result' : undefined">
      <div role="status">
        <p v-if="progress" data-testid="sending">{{ progress }}</p>
        <template v-else-if="end">
          <p>{{ end.text }}</p>
          <ul v-if="end.lines.length > 0">
            <li v-for="(line, at) in end.lines" :key="at">{{ line }}</li>
          </ul>
          <p v-for="(warning, at) in end.warnings" :key="at" data-testid="send-warning">{{ warning }}</p>
        </template>
      </div>
      <button v-if="!progress && end" class="btn" data-testid="apply-result-dismiss" @click="emit('dismiss')">Dismiss</button>
    </div>
    <div v-if="changed" class="change-bar" data-testid="change-bar">
      <div class="list">
        <strong>{{ changes.length === 1 ? '1 change, not saved:' : changes.length > 1 ? `${changes.length} changes, not saved:` : 'Changes not saved.' }}</strong>
        <ul>
          <li v-for="change in changes" :key="change.path">{{ change.name }}: {{ change.text }}</li>
        </ul>
        <p v-if="alsoSent" class="also" data-testid="also-sent">{{ alsoSent }}</p>
        <p v-if="networkWarning" class="warn" data-testid="network-warning">{{ networkWarning }}</p>
        <p v-if="stale" class="failed" role="alert" data-testid="overrides-stale">
          The saved overrides changed while you were editing (a rollback does this). Your changes are kept, but saving is off:
          Discard loads the saved overrides, and you can enter your changes again.
        </p>
        <p v-if="unparsed" class="failed" data-testid="save-off-why">Save is off: the JSON text does not parse.</p>
        <ul v-if="errors.length > 0" class="failed" data-testid="override-save-errors">
          <li v-for="err in errors" :key="`${err.path} ${err.message}`">{{ err.name }}: {{ err.message }}</li>
        </ul>
        <p v-if="sendOff" class="warn" data-testid="send-off-why">{{ sendOff }}</p>
      </div>
      <div class="buttons">
        <button class="btn" data-testid="discard-changes" :disabled="saving || sending" @click="emit('discard')">Discard</button>
        <button
          class="btn"
          data-testid="save-overrides"
          :disabled="saving || sending || stale || !valid"
          :title="offWhy"
          @click="emit('save')"
        >
          {{ saving && !sending ? 'Saving...' : 'Save only' }}
        </button>
        <button
          class="btn primary"
          data-testid="save-and-send"
          :disabled="saving || sending || stale || !valid || !!sendOff"
          :title="offWhy ?? sendOff"
          @click="send"
        >
          {{ saving && sending ? 'Saving...' : 'Save and send to device' }}
        </button>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { FieldError } from '@/api/templates'
import type { SettingsChange } from '@/utils/settingsChanges'
import type { SendEnd } from '@/utils/sendOutcome'

// The foot of the Settings tab: the open changes with what can be done with them, and what came of a send.
const props = defineProps<{
  changed: boolean
  changes: SettingsChange[]
  // What to say once a save worked.
  saved?: string
  saving: boolean
  stale: boolean
  valid: boolean
  // What the server refused on the last save, and what keeps Save off now.
  errors: (FieldError & { name: string })[]
  // Text in the JSON view that does not parse.
  unparsed: boolean
  // What a send writes beside the changes, and the risk to the connection.
  alsoSent: string
  networkWarning: string
  // Why no send can start now.
  sendOff?: string
  // True from the press to the end of a send, and what to say while the device has not answered.
  sending: boolean
  progress: string
  end: SendEnd | null
}>()
const emit = defineEmits<{ save: []; send: []; discard: []; dismiss: [] }>()

const offWhy = computed(() =>
  props.stale ? 'The saved overrides changed: Discard to load them' : props.valid ? undefined : 'Fix the invalid fields first')

// The pressed button goes away with the change bar, so the focus goes to where the end will stand.
const region = ref<HTMLElement | null>(null)
const focus = () => region.value?.focus({ preventScroll: true })
function send() {
  focus()
  emit('send')
}
defineExpose({ focus })
</script>

<style scoped>
.foot { position: sticky; bottom: 0; z-index: 10; display: flex; flex-direction: column; gap: 8px; }
.said { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
.saved { margin: 0; padding: 12px; background: #f0fdf4; border: 1px solid #86efac; color: #166534; border-radius: 8px; }
.end { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; max-height: 40vh; overflow: auto; padding: 12px 16px; background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; font-size: 14px; overflow-wrap: anywhere; }
.end.success { background: #f0fdf4; border-color: #86efac; color: #166534; }
.end.unconfirmed { background: #fffbeb; border-color: #fcd34d; color: #92400e; }
.end.failed { background: #fef2f2; border-color: #fca5a5; color: #991b1b; }
.end p { margin: 0; }
.change-bar { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 12px; padding: 12px 16px; background: #fffbeb; border: 1px solid #fcd34d; border-radius: 8px; box-shadow: 0 -2px 8px rgba(0, 0, 0, 0.08); font-size: 14px; }
.list { flex: 1 1 320px; max-height: 40vh; overflow: auto; overflow-wrap: anywhere; }
ul { margin: 4px 0 0; padding-left: 20px; }
.also { margin: 8px 0 0; }
.warn { margin: 8px 0 0; color: #92400e; font-weight: 600; }
.failed { margin: 8px 0 0; color: #991b1b; }
.buttons { display: flex; flex-wrap: wrap; gap: 8px; margin-left: auto; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
</style>
