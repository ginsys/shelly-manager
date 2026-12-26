<template>
  <form @submit.prevent="handleSubmit" class="device-form">
    <div class="form-group">
      <label for="name">Device Name *</label>
      <input
        id="name"
        v-model="formData.name"
        type="text"
        class="form-input"
        required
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
        required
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
        required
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
        {{ isSubmitting ? 'Saving...' : 'Create Device' }}
      </button>
      <button type="button" class="secondary-button" @click="$emit('cancel')">
        Cancel
      </button>
    </div>

    <div v-if="error" class="error-message">{{ error }}</div>
  </form>
</template>

<script setup lang="ts">
import { ref, reactive } from 'vue'
import type { Device } from '@/api/types'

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

const isSubmitting = ref(false)
const error = ref('')

function handleSubmit() {
  error.value = ''

  // A field left empty is not sent.
  const data: Partial<Device> = Object.fromEntries(Object.entries(formData).filter(([, value]) => value !== ''))

  // The separators that the server takes out of a MAC.
  if (data.mac && !/^[0-9a-f]{12}$/i.test(data.mac.replace(/[:.\- \t]/g, ''))) {
    error.value = 'The MAC address needs 12 hexadecimal digits, for example AA:BB:CC:DD:EE:FF.'
    return
  }

  isSubmitting.value = true
  emit('submit', data)
}

defineExpose({
  setError: (msg: string) => {
    error.value = msg
    isSubmitting.value = false
  }
})
</script>

<style scoped src="./deviceForm.css"></style>
