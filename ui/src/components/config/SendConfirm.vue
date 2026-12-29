<template>
  <div class="modal-overlay" @keydown.esc="emit('cancel')">
    <div class="modal" role="dialog" aria-modal="true" aria-labelledby="send-confirm-title" data-testid="send-confirm">
      <h2 id="send-confirm-title">Send to {{ devices.length === 1 ? '1 device' : `${devices.length} devices` }}?</h2>
      <ul>
        <li v-for="d in devices" :key="d.id" data-testid="send-confirm-name">{{ nameOf(d) }}</li>
      </ul>
      <p>
        Each device gets everything that is saved for it now and that it has, not only the lines shown here. Saved
        settings may have changed since this page was opened.
      </p>
      <p v-if="joining.length" class="warning" data-testid="send-network">
        This changes how {{ joining.length === 1 ? 'this device joins' : 'these devices join' }} your network:
        {{ joining.join(', ') }}. {{ CUT_OFF }}
      </p>
      <p v-if="unknown.length" class="warning" data-testid="send-network-unknown">
        This page cannot tell whether the network settings change for: {{ unknown.join(', ') }}.
      </p>
      <p class="warning">
        A saved Wi-Fi password is sent along where one is set. This page cannot show or compare it, and a wrong one cuts
        the device off from Shelly Manager.
      </p>
      <div class="modal-actions">
        <button ref="cancel" class="btn" data-testid="send-confirm-cancel" @click="emit('cancel')">Cancel</button>
        <button class="btn primary" data-testid="send-confirm-send" @click="emit('send')">Send</button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { DifferingDevice } from '@/api/devices'
import { CUT_OFF, joinsNetwork } from '@/utils/settingsTable'

const props = defineProps<{ devices: DifferingDevice[] }>()
const emit = defineEmits<{ send: []; cancel: [] }>()

const nameOf = (d: DifferingDevice) => d.name || `Device ${d.id}`
const joining = computed(() => props.devices.filter((d) => d.lines.some(joinsNetwork)).map(nameOf))
// Nothing of these was compared, so no line can tell.
const unknown = computed(() => props.devices.filter((d) => d.reason || !d.read_at).map(nameOf))

// Enter must not send: the focus starts on Cancel.
const cancel = ref<HTMLButtonElement>()
onMounted(() => cancel.value?.focus())
</script>

<style scoped>
.modal-overlay { position: fixed; inset: 0; background: rgba(15, 23, 42, 0.35); display: flex; align-items: center; justify-content: center; padding: 16px; z-index: 50; }
.modal { width: min(640px, 100%); max-height: calc(100vh - 32px); overflow-y: auto; background: #fff; border-radius: 12px; border: 1px solid #e5e7eb; padding: 14px; }
h2 { font-size: 16px; margin: 0; }
ul { max-height: 220px; overflow-y: auto; margin: 8px 0; padding-left: 20px; }
p { margin: 8px 0; }
.warning { color: #92400e; }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; padding-top: 12px; border-top: 1px solid #e5e7eb; margin-top: 12px; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
</style>
