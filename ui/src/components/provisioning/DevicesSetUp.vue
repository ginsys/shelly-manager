<template>
  <div data-testid="set-up">
    <h3>Devices set up lately</h3>
    <p class="help-text">The name is kept in Shelly Manager. The device and its host name stay as they are.</p>
    <table>
      <thead>
        <tr>
          <th>Name</th>
          <th>Host name</th>
          <th>Model</th>
          <th>State</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="device in devices" :key="device.deviceId">
          <td>
            <form @submit.prevent="save(device, $event)" @keydown.esc="drop(device.deviceId, $event)">
              <input
                class="field"
                aria-label="Name"
                autocomplete="off"
                :value="edits[device.deviceId]?.name ?? device.name"
                :readonly="edits[device.deviceId]?.saving"
                @input="type(device, $event)"
              />
              <template v-if="edits[device.deviceId]">
                <button type="submit" class="btn" :disabled="edits[device.deviceId].saving">
                  {{ edits[device.deviceId].saving ? 'Saving...' : 'Save' }}
                </button>
                <button type="button" class="btn" :disabled="edits[device.deviceId].saving" @click="drop(device.deviceId, $event)">
                  Cancel
                </button>
              </template>
            </form>
            <div v-if="edits[device.deviceId]?.failure" class="error" role="alert">
              {{ edits[device.deviceId].failure }}
            </div>
          </td>
          <td>{{ device.hostname || 'Not known' }}</td>
          <td>{{ device.model }}</td>
          <td>{{ device.state === 'configured' ? 'Configured' : 'Some settings did not arrive' }}</td>
          <td><router-link :to="`/devices/${device.deviceId}`" class="btn">Open device</router-link></td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { reactive } from 'vue'
import { updateDevice } from '@/api/devices'
import type { SetUpDevice } from '@/api/session'
import type { Device } from '@/api/types'
import { useLateFailure } from '@/composables/useNotice'

defineProps<{ devices: SetUpDevice[] }>()
const emit = defineEmits<{ saved: [device: Device]; refused: [] }>()

// An edit holds the version of the record that the typing started on: a later read leaves the typed text
// alone, and a save over a newer record is refused. It is the rule of the page of a device (DeviceNameField).
type Edit = { name: string; updatedAt: string; saving: boolean; failure: string }
const edits = reactive<Record<number, Edit>>({})
const NO_NAME = 'Enter a name.'
const reportLate = useLateFailure()

function type(device: SetUpDevice, event: Event) {
  const name = (event.target as HTMLInputElement).value
  const edit = edits[device.deviceId]
  if (edit) {
    edit.name = name
    // A refusal of the server stays until the next press.
    if (edit.failure === NO_NAME) edit.failure = ''
  } else {
    edits[device.deviceId] = { name, updatedAt: device.updatedAt, saving: false, failure: '' }
  }
}

// The buttons of a row go away with its edit, so the focus goes to the field of the row first.
function focusField(event: Event) {
  ;(event.target as HTMLElement).closest('td')?.querySelector('input')?.focus()
}

// Not while the save is under way: its answer would remove what was typed after it.
function drop(id: number, event: Event) {
  if (edits[id]?.saving) return
  focusField(event)
  delete edits[id]
}

async function save(device: SetUpDevice, event: Event) {
  const id = device.deviceId
  const edit = edits[id]
  if (!edit || edit.saving) return
  if (!edit.name.trim()) {
    edit.failure = NO_NAME
    return
  }
  edit.saving = true
  edit.failure = ''
  focusField(event)
  try {
    emit('saved', await updateDevice(String(id), { name: edit.name, updated_at: edit.updatedAt }))
    delete edits[id]
  } catch (e) {
    edit.saving = false
    const refused = (e as { response?: { status?: number } }).response?.status === 409
    // The server says to reload, and a reload of the page would lose every typed text.
    edit.failure = refused
      ? 'The device changed while you typed. Press Cancel to see its present name, then type the name again.'
      : (e as Error).message
    reportLate(e, { action: 'Save device', resource: 'Device', resourceId: String(id) })
    if (refused) emit('refused')
  }
}
</script>

<style scoped>
h3 { margin-top: 24px; }
table { width: 100%; border-collapse: collapse; margin-top: 8px; }
th, td { text-align: left; padding: 8px; border-bottom: 1px solid #e5e7eb; }
td:nth-child(n + 2) { white-space: nowrap; }
/* Half for the name, so that Save and Cancel move no column. */
th:first-child { width: 50%; }
form { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 0; }
.field { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 6px; font: inherit; min-width: 220px; }
.btn { padding: 4px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; color: inherit; text-decoration: none; display: inline-block; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.help-text { font-size: 14px; color: #6b7280; }
.error { margin-top: 4px; color: #b91c1c; font-size: 14px; }
</style>
