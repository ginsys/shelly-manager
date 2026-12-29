<template>
  <div class="line">
    <span class="mono" :title="shown?.build || shown?.version">{{ shown ? datedVersion(shown) : '-' }}</span>
    <button type="button" class="btn" :disabled="state?.busy || noAddress" :title="why" @click="check">
      {{ state?.checking ? 'Checking…' : 'Check for update' }}
    </button>
  </div>
  <!-- Always in the page, so that its first text is announced. -->
  <div role="status">
    <p v-if="state" :class="state.failed ? 'error' : 'hint'">{{ state.text }}</p>
    <!-- A line about a silent device is not said of a record that has no address. -->
    <p v-if="state?.note && !noAddress" class="hint">{{ state.note }}</p>
  </div>
  <template v-if="state?.offered && state.read && !state.busy">
    <template v-if="asking">
      <p>
        Update {{ device.name || device.ip }} from {{ shortVersion(state.read) }} to {{ shortVersion(state.offered) }}{{
          state.fromList ? ", the version in Shelly's list" : '' }}?
        The device restarts, and its output can go off. It must stay powered until this is done.
        {{ state.fromList ? NOT_TAKEN : '' }}
      </p>
      <div class="line">
        <button type="button" class="btn primary" :disabled="noAddress" :title="why" @click="update">Update firmware</button>
        <button type="button" class="btn" @click="asking = false">Cancel</button>
      </div>
    </template>
    <button v-else type="button" class="btn" :disabled="noAddress" :title="why" @click="asking = true">Update firmware</button>
  </template>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watchEffect } from 'vue'
import type { Device } from '../../api/types'
import { NO_ADDRESS } from '../../utils/deviceStatus'
import { datedVersion, shortVersion } from '../../utils/firmwareLabel'
import {
  checkFirmwareOf, firmwareStateOf, firmwareStates, NOT_TAKEN, updateFirmwareOf, type FirmwareState,
} from './firmwareUpdate'

// The page makes one of these per device, and keeps it, out of sight, while another tab is shown.
const props = defineProps<{ device: Device; visible: boolean }>()

const state = computed(() => firmwareStateOf(props.device.id))

// A result that was visible is not shown again on a later visit. One reached while the reader was
// away stays until it has been.
let seen: FirmwareState | undefined
watchEffect(() => {
  if (props.visible && state.value && !state.value.busy) seen = state.value
})
onBeforeUnmount(() => {
  if (seen && seen === state.value) firmwareStates.value.delete(props.device.id)
})

// A result goes where the record has since been read with another device, and a check's result also
// with another firmware.
watchEffect(() => {
  const found = state.value
  const now = record()
  if (!found?.over) return
  const moved = now.mac !== found.over.mac && now.mac !== found.mac
  let other = false
  if (found.over.firmware !== undefined) {
    // Once the record names what the device answered, only that counts as unchanged: an older version
    // that the record held before means a rollback.
    if (now.firmware === found.read?.version) found.over.firmware = now.firmware
    other = now.firmware !== found.over.firmware && now.firmware !== found.read?.version
  }
  if (moved || other) firmwareStates.value.delete(props.device.id)
})

function record() {
  return { firmware: props.device.firmware ?? '', mac: props.device.mac }
}

const shown = computed(() =>
  state.value?.read ?? (props.device.firmware ? { version: props.device.firmware } : undefined))
const asking = ref(false)
const noAddress = computed(() => props.device.ip === '')
const why = computed(() => (noAddress.value ? NO_ADDRESS : undefined))

function check() {
  asking.value = false
  void checkFirmwareOf(props.device.id, record())
}

function update() {
  asking.value = false
  void updateFirmwareOf(props.device.id)
}
</script>

<style scoped>
.line { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
p { margin: 6px 0; }
.btn { padding: 4px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.primary { background: #2563eb; border-color: #2563eb; color: #fff; }
.hint { color: #64748b; font-size: 13px; }
.error { color: #b91c1c; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 13px; }
</style>
