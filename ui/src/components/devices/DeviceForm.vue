<template>
  <form @submit.prevent="handleSubmit" class="device-form">
    <p v-if="isEdit" class="edit-scope">This changes the entry in Shelly Manager. Nothing is sent to the device.</p>

    <div class="form-group">
      <label for="name">Device Name *</label>
      <input
        id="name"
        v-model="formData.name"
        type="text"
        class="form-input"
        :required="isRequired('name')"
        placeholder="Living Room Light"
      />
    </div>

    <div class="form-group">
      <label for="type">Device Type *</label>
      <!-- Free text: the server takes any type, and a search stores names of its own. -->
      <input
        id="type"
        v-model="formData.type"
        type="text"
        class="form-input"
        list="device-form-types"
        :required="isRequired('type')"
        placeholder="Smart Plug"
      />
      <datalist id="device-form-types">
        <option v-for="type in deviceTypes" :key="type" :value="type" />
      </datalist>
    </div>

    <div class="form-group">
      <label for="ip">IP Address *</label>
      <!-- No pattern: the server takes a host name and a port too, and says why it refuses one. -->
      <input
        id="ip"
        v-model="formData.ip"
        type="text"
        class="form-input"
        :required="isRequired('ip')"
        placeholder="192.168.1.100"
      />
    </div>

    <div class="form-group">
      <label for="mac">MAC Address</label>
      <input
        id="mac"
        v-model="formData.mac"
        type="text"
        class="form-input"
        placeholder="AA:BB:CC:DD:EE:FF"
      />
    </div>

    <div class="form-actions">
      <button type="submit" class="primary-button" :disabled="isSubmitting">
        {{ isSubmitting ? 'Saving...' : (isEdit ? 'Update Device' : 'Create Device') }}
      </button>
      <button type="button" class="secondary-button" @click="$emit('cancel')">
        Cancel
      </button>
    </div>

    <div v-if="error" class="error-message">{{ error }}</div>
  </form>
</template>

<script setup lang="ts">
import { ref, reactive, watch } from 'vue'
import type { Device } from '@/api/types'

interface Props {
  device?: Device | null
  isEdit?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  device: null,
  isEdit: false
})

const emit = defineEmits<{
  submit: [data: Partial<Device>]
  cancel: []
}>()

// The names a search gives a device (GetDeviceType in internal/discovery), offered as suggestions.
const deviceTypes = [
  '3-Input Controller', 'Button Controller', 'Dimmer', 'Door/Window Sensor', 'Dual Relay/Roller',
  'Energy Meter', 'Flood Sensor', 'Gas Detector', 'Gas Sensor', 'Humidity/Temperature', 'Motion Sensor',
  'Plus Device', 'Plus Sensor', 'Plus Smart Home', 'Plus Switch', 'Power Meter Device',
  'Power Meter Switch', 'Pro Device', 'RGBW Controller', 'RGBW Light', 'Relay Switch', 'Roller Shutter',
  'Shelly Device', 'Smart Bulb', 'Smart Plug', 'Smoke Detector', 'TRV Controller', 'Universal Module',
  'Valve Controller'
]

const formData = reactive({
  name: '',
  type: '',
  ip: '',
  mac: ''
})

type Field = keyof typeof formData

const fields: Field[] = ['name', 'type', 'ip', 'mac']

function storedValue(field: Field): string {
  return (props.isEdit && props.device?.[field]) || ''
}

// A new device needs the field. An edit never asks for what the stored device does not have.
function isRequired(field: Field): boolean {
  return !props.isEdit || storedValue(field) !== ''
}

const isSubmitting = ref(false)
const error = ref('')

// Populate form if editing
watch(() => props.device, (device) => {
  if (device) {
    formData.name = device.name || ''
    formData.type = device.type || ''
    formData.ip = device.ip || ''
    formData.mac = device.mac || ''
  }
}, { immediate: true })

function handleSubmit() {
  error.value = ''

  // Only what was changed goes out, so a stored value that was not touched is never judged again.
  const data: Partial<Device> = {}
  for (const field of fields) {
    if (formData[field] !== storedValue(field)) data[field] = formData[field]
  }

  // The separators that the server takes out of a MAC.
  if (data.mac && !/^[0-9a-f]{12}$/i.test(data.mac.replace(/[:.\- \t]/g, ''))) {
    error.value = 'The MAC address needs 12 hexadecimal digits, for example AA:BB:CC:DD:EE:FF.'
    return
  }

  isSubmitting.value = true
  emit('submit', data)
}

defineExpose({
  reset: () => {
    formData.name = ''
    formData.type = ''
    formData.ip = ''
    formData.mac = ''
    error.value = ''
    isSubmitting.value = false
  },
  setError: (msg: string) => {
    error.value = msg
    isSubmitting.value = false
  }
})
</script>

<style scoped>
.device-form { max-width: 500px; }
.edit-scope { margin: 0 0 16px; font-size: 14px; color: #64748b; }
.form-group { margin-bottom: 16px; }
.form-group label { display: block; font-weight: 500; color: #374151; margin-bottom: 6px; }
.form-input { width: 100%; padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-family: inherit; font-size: 14px; }
.form-input:focus { outline: none; border-color: #2563eb; box-shadow: 0 0 0 3px rgba(37, 99, 235, 0.1); }
.form-actions { display: flex; gap: 12px; margin-top: 20px; }
.primary-button { padding: 10px 20px; background: #2563eb; color: white; border: none; border-radius: 6px; cursor: pointer; font-weight: 500; }
.primary-button:disabled { opacity: 0.5; cursor: not-allowed; }
.secondary-button { padding: 10px 20px; background: #e5e7eb; border: none; border-radius: 6px; cursor: pointer; }
.error-message { margin-top: 12px; padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
</style>
