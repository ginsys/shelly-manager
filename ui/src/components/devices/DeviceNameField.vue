<template>
  <form class="name" @submit.prevent="save" @keydown.esc="drop">
    <input
      ref="input"
      class="field"
      aria-label="Name"
      autocomplete="off"
      :value="edit?.text ?? device.name"
      :readonly="edit?.saving"
      @input="type(($event.target as HTMLInputElement).value)"
    />
    <template v-if="edit">
      <button type="submit" class="btn" :disabled="edit.saving">{{ edit.saving ? 'Saving...' : 'Save' }}</button>
      <button type="button" class="btn" @click="drop">Cancel</button>
    </template>
    <span class="hint">in Shelly Manager</span>
    <div v-if="edit && (edit.missing || failure)" class="error" role="alert">
      {{ edit.missing ? 'Enter a name.' : failure?.message }}
    </div>
  </form>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { updateDevice } from '@/api/devices'
import { usePageError } from '@/composables/useNotice'
import type { Device } from '@/api/types'
import type { ErrorContext } from '@/types/errors'

// The name of a device, changed in its own place.
const props = defineProps<{
  device: Device
  // The card is on screen.
  shown: boolean
  // What the save stored.
  saved: (device: Device) => void
  reload: () => Promise<unknown>
  // Where the failure of an edit goes that is no longer in the field.
  pageError: (err: unknown, context: ErrorContext) => void
}>()

// An edit holds the record the typing started on: a later read of the device leaves the typed text alone, and
// a save over a newer record is refused by its updated_at.
type Edit = { updatedAt?: string; text: string; saving: boolean; missing: boolean }
const edit = ref<Edit | null>(null)
const input = ref<HTMLInputElement | null>(null)
const { error: failure, setError, clearError } = usePageError(() => !props.shown)

function type(text: string) {
  if (!edit.value) {
    clearError()
    edit.value = { updatedAt: props.device.updated_at, text, saving: false, missing: false }
    return
  }
  edit.value.text = text
  edit.value.missing = false
}

function close() {
  edit.value = null
  clearError()
}

function drop() {
  if (!edit.value) return
  close()
  input.value?.focus()
}

async function save() {
  const mine = edit.value
  if (!mine || mine.saving) return
  if (!mine.text.trim()) {
    mine.missing = true
    return
  }
  mine.saving = true
  clearError()
  // The Save button goes off now: the focus stays in the form until somebody moves it.
  input.value?.focus()
  const id = String(props.device.id)
  try {
    props.saved(await updateDevice(id, { name: mine.text, updated_at: mine.updatedAt }))
    await props.reload()
    // A late answer touches only the edit it was opened for.
    if (edit.value !== mine) return
    // Somebody typing elsewhere, a password perhaps, keeps the focus there.
    const here = input.value?.form?.contains(document.activeElement)
    close()
    if (here) input.value?.focus()
  } catch (e) {
    mine.saving = false
    const context = { action: 'Save device', resource: 'Device', resourceId: id }
    if (edit.value === mine) setError(e, context)
    else props.pageError(e, context)
  }
}
</script>

<style scoped>
.name { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 0; }
.field { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 6px; font: inherit; min-width: 0; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.hint { color: #64748b; font-size: 13px; }
.error { flex-basis: 100%; color: #b91c1c; font-size: 14px; }
</style>
