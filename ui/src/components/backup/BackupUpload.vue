<template>
  <section class="backup-upload" data-testid="backup-upload">
    <button
      type="button"
      class="upload-button"
      data-testid="backup-upload-button"
      :disabled="uploading"
      @click="input?.click()"
    >
      {{ uploading ? 'Uploading...' : 'Upload a backup file' }}
    </button>
    <input ref="input" type="file" accept=".sqlite,.db,.gz,.zip" hidden data-testid="backup-upload-input" @change="chosen" />
    <span v-if="status?.live" class="note">
      Stored exports and backups are kept for 30 days, the newest 50. An upload counts as one.
    </span>
    <p v-if="message" :class="['upload-message', { failed }]" role="status" data-testid="backup-upload-message">
      {{ message }}
    </p>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { uploadBackup, type RestoreStatus } from '@/api/export'

const props = defineProps<{ status: RestoreStatus | null }>()
const emit = defineEmits<{ uploaded: [] }>()

const input = ref<HTMLInputElement | null>(null)
const uploading = ref(false)
const message = ref('')
const failed = ref(false)

async function chosen() {
  const file = input.value?.files?.[0]
  if (!file) return
  input.value!.value = '' // the same file can be chosen again
  uploading.value = true
  message.value = ''
  try {
    const name = await uploadBackup(file, !!props.status?.supported && !props.status.live)
    failed.value = false
    const restorable = props.status?.supported !== false
    message.value = `Uploaded "${name}".${restorable ? ' Restore it from the list.' : ''}`
  } catch (err: any) {
    failed.value = true
    message.value = err.message
  } finally {
    uploading.value = false
    // Also after no answer: the file may have arrived.
    emit('uploaded')
  }
}
</script>

<style scoped>
.backup-upload {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  margin-bottom: 16px;
}

.upload-button {
  padding: 8px 16px;
  border-radius: 6px;
  border: 1px solid #d1d5db;
  background: white;
  color: #374151;
  cursor: pointer;
}

.upload-button:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.note {
  font-size: 0.875rem;
  color: #6b7280;
}

.upload-message {
  flex-basis: 100%;
  margin: 0;
  padding: 10px 14px;
  border-radius: 6px;
  font-size: 0.875rem;
  background: #ecfdf5;
  border: 1px solid #a7f3d0;
  color: #065f46;
}

.upload-message.failed {
  background: #fee2e2;
  border-color: #fecaca;
  color: #991b1b;
}
</style>
