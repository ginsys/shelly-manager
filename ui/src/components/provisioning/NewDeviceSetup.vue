<template>
  <section class="new-device">
    <h2>Set up a new device</h2>
    <p class="help-text">
      The Wi-Fi agent connects to the new device's own network and sends it your Wi-Fi settings.
    </p>

    <button v-if="!showForm" class="primary-button" @click="showForm = true">New device</button>

    <form v-else @submit.prevent="handleSubmit">
      <label for="deviceNetwork">Device's network name</label>
      <input id="deviceNetwork" v-model="deviceNetwork" maxlength="32" placeholder="shelly1-AABBCC" required />

      <label for="targetSsid">Your Wi-Fi name</label>
      <input id="targetSsid" v-model="targetSsid" maxlength="32" autocomplete="off" required />

      <label for="password">Your Wi-Fi password</label>
      <input id="password" v-model="password" type="password" minlength="8" maxlength="63" autocomplete="new-password" />
      <p class="help-text">Leave empty for an open network.</p>

      <div class="form-actions">
        <button type="submit" class="primary-button" :disabled="isSubmitting">
          {{ isSubmitting ? 'Creating Task...' : 'Set up device' }}
        </button>
        <button type="button" class="secondary-button" @click="handleCancel">Cancel</button>
      </div>

      <div v-if="error" class="error-message">{{ error }}</div>
      <div v-if="taskId" class="success-message">
        Task created.
        <router-link :to="`/provisioning/tasks/${taskId}`">See what the agent reports</router-link>
      </div>
    </form>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useProvisioningStore } from '@/stores/provisioning'
import { errorEnvelopeDetails, errorEnvelopeMessage } from '@/api/errorBody'
import { useLateFailure } from '@/composables/useNotice'

const store = useProvisioningStore()
const reportLate = useLateFailure()
const showForm = ref(false)
const deviceNetwork = ref('')
const targetSsid = ref('')
const password = ref('')
const isSubmitting = ref(false)
const error = ref('')
const taskId = ref('')
let formNumber = 0 // Cancel starts a new form: the answer to an older one changes nothing in it

async function handleSubmit() {
  error.value = ''
  taskId.value = ''
  isSubmitting.value = true
  const sentFrom = formNumber
  try {
    const task = await store.addTask({
      taskType: 'provision_named_device',
      deviceNetwork: deviceNetwork.value,
      targetSsid: targetSsid.value,
      password: password.value,
    })
    if (sentFrom !== formNumber) return
    taskId.value = task.id
    password.value = ''
  } catch (e) {
    // The server says in `details` which value it refuses.
    const body = (e as { response?: { data?: unknown } }).response?.data
    const reason = (await errorEnvelopeDetails(body)) || (await errorEnvelopeMessage(body)) || (e as Error).message
    const cancelled = sentFrom !== formNumber
    if (!cancelled) error.value = reason
    // The store keeps no action failure (ginsys/shelly-manager#701): a form closed with Cancel while the
    // request ran, or a page that was left, says it in the app notice.
    reportLate(e, { action: 'Create setup task', resource: 'Provisioning task' }, cancelled)
  } finally {
    if (sentFrom === formNumber) isSubmitting.value = false
  }
}

function handleCancel() {
  formNumber++
  isSubmitting.value = false
  showForm.value = false
  password.value = ''
  error.value = ''
  taskId.value = ''
}
</script>

<style scoped>
.new-device { border: 1px solid #e5e7eb; padding: 20px; border-radius: 8px; background: white; }
form { display: flex; flex-direction: column; gap: 6px; max-width: 420px; margin-top: 16px; }
label { font-weight: 500; color: #374151; margin-top: 10px; }
input { padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-size: 14px; }
.help-text { margin: 4px 0 8px; font-size: 14px; color: #6b7280; }
.form-actions { display: flex; gap: 12px; margin-top: 16px; }
.primary-button { padding: 10px 20px; background: #2563eb; color: white; border: none; border-radius: 6px; cursor: pointer; font-weight: 500; }
.primary-button:disabled { opacity: 0.5; cursor: not-allowed; }
.secondary-button { padding: 10px 20px; background: #e5e7eb; border: none; border-radius: 6px; cursor: pointer; }
.error-message { margin-top: 12px; padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.success-message { margin-top: 12px; padding: 12px; background: #d1fae5; color: #065f46; border-radius: 6px; }
</style>
