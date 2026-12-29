<template>
  <dt>Name</dt>
  <dd>
    <form :id="formId" class="name" @submit.prevent="save" @keydown.esc="drop">
      <input
        ref="input"
        class="field"
        aria-label="Name"
        autocomplete="off"
        :value="edit?.typed.name ?? device.name"
        :readonly="edit?.saving"
        @input="type('name', ($event.target as HTMLInputElement).value)"
      />
      <span class="hint">in Shelly Manager</span>
    </form>
    <slot />
  </dd>
  <dt>Host name</dt>
  <dd data-testid="hostname">{{ device.hostname || 'Not known' }}</dd>
  <dt>Description</dt>
  <dd class="name" @keydown.esc="drop">
    <textarea
      ref="area"
      :form="formId"
      class="field area"
      aria-label="Description"
      data-testid="description"
      rows="2"
      :value="edit?.typed.description ?? device.description ?? ''"
      :readonly="edit?.saving"
      @input="type('description', ($event.target as HTMLTextAreaElement).value)"
    />
    <span class="hint">in Shelly Manager</span>
    <template v-if="edit">
      <button type="submit" :form="formId" class="btn" :disabled="edit.saving">{{ edit.saving ? 'Saving...' : 'Save' }}</button>
      <button type="button" :form="formId" class="btn" @click="drop">Cancel</button>
    </template>
    <div v-if="edit && (edit.missing || failure)" class="error" role="alert">
      {{ edit.missing ? 'Enter a name.' : failure?.message }}
    </div>
  </dd>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { updateDevice } from '@/api/devices'
import { usePageError } from '@/composables/useNotice'
import type { Device } from '@/api/types'
import type { ErrorContext } from '@/types/errors'

// The rows of the card for what Shelly Manager keeps about a device by name: the name and the
// description, saved together and changed in their own places, and the host name, which is only read.
const props = defineProps<{
  device: Device
  // The card is on screen.
  shown: boolean
  // What the save stored.
  saved: (device: Device) => void
  reload: () => Promise<unknown>
  // Where the failure of an edit goes that is no longer in the fields.
  pageError: (err: unknown, context: ErrorContext) => void
}>()

// An edit holds the record the typing started on: a later read of the device leaves the typed text alone, and
// a save over a newer record is refused by its updated_at. Only what was typed in is sent.
type Typed = { name?: string; description?: string }
type Edit = { updatedAt?: string; typed: Typed; saving: boolean; missing: boolean }
const edit = ref<Edit | null>(null)
const input = ref<HTMLInputElement | null>(null)
const area = ref<HTMLTextAreaElement | null>(null)
const formId = computed(() => `device-texts-${props.device.id}`)
const { error: failure, setError, clearError } = usePageError(() => !props.shown)

function type(field: keyof Typed, text: string) {
  if (!edit.value) {
    clearError()
    edit.value = { updatedAt: props.device.updated_at, typed: { [field]: text }, saving: false, missing: false }
    return
  }
  edit.value.typed[field] = text
  edit.value.missing = false
}

// Where the focus goes back to: the field that was typed in, the name where both were.
function home(typed: Typed) {
  return typed.name === undefined ? area.value : input.value
}

function close() {
  edit.value = null
  clearError()
}

function drop() {
  if (!edit.value) return
  const field = home(edit.value.typed)
  close()
  field?.focus()
}

async function save() {
  const mine = edit.value
  if (!mine || mine.saving) return
  if (mine.typed.name !== undefined && !mine.typed.name.trim()) {
    mine.missing = true
    return
  }
  mine.saving = true
  clearError()
  // The Save button goes off now: the focus stays in the form until somebody moves it.
  home(mine.typed)?.focus()
  const id = String(props.device.id)
  try {
    props.saved(await updateDevice(id, { ...mine.typed, updated_at: mine.updatedAt }))
    await props.reload()
    // A late answer touches only the edit it was opened for.
    if (edit.value !== mine) return
    // Somebody typing elsewhere, a password perhaps, keeps the focus there.
    const form = input.value?.form
    const here = !!form && (document.activeElement as HTMLInputElement | null)?.form === form
    close()
    if (here) home(mine.typed)?.focus()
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
.area { flex-basis: 100%; resize: vertical; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.hint { color: #64748b; font-size: 13px; }
.error { flex-basis: 100%; color: #b91c1c; font-size: 14px; }
</style>
