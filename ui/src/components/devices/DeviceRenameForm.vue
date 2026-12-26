<template>
  <form @submit.prevent="handleSubmit" class="device-form">
    <p class="scope">
      This is the name in Shelly Manager. It does not change the device's own name, its hostname or its MQTT ID.
    </p>

    <div class="form-group">
      <label for="device-name">Device Name *</label>
      <input id="device-name" v-model="formData.name" type="text" class="form-input" required />
    </div>

    <div class="form-actions">
      <button type="submit" class="primary-button" :disabled="isSubmitting">
        {{ isSubmitting ? 'Saving...' : 'Rename' }}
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

const props = defineProps<{ name: string }>()

const emit = defineEmits<{
  submit: [name: string]
  cancel: []
}>()

// Taken once: a later read of the device leaves the typed text alone.
const formData = reactive({ name: props.name })
const isSubmitting = ref(false)
const error = ref('')

function handleSubmit() {
  error.value = ''
  // `required` lets blanks through.
  if (!formData.name.trim()) {
    error.value = 'Enter a name.'
    return
  }
  isSubmitting.value = true
  emit('submit', formData.name)
}

defineExpose({
  setError: (msg: string) => {
    error.value = msg
    isSubmitting.value = false
  }
})
</script>

<style scoped src="./deviceForm.css"></style>
<style scoped>
.scope { margin: 0 0 16px; font-size: 14px; color: #64748b; }
</style>
