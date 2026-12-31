<template>
  <section id="create-backup" class="create-section">
    <h2>Backup</h2>
    <div class="form-actions" data-testid="backup-actions">
      <button class="primary-button" :disabled="submitting" @click="emit('submit')">
        {{ submitting ? 'Making the backup…' : 'Make a backup' }}
      </button>
      <slot />
      <p v-if="error" class="form-error" role="alert"><strong>Error:</strong> {{ error }}</p>
    </div>

    <details class="options">
      <summary>Options</summary>
      <div class="form-field passwords-field">
        <label class="field-label">
          <input v-model="localCreatePasswords" type="checkbox" data-testid="backup-passwords" /> Include passwords
        </label>
        <div class="field-help">
          Off: the file holds no password, key or token. Texts with an @, such as e-mail addresses, are left out too. What
          stands after a ? in an address, such as a token, stays in the file.
        </div>
      </div>
      <div class="grid-2">
        <div class="form-field">
          <label class="field-label">Name</label>
          <input v-model="localCreateName" class="form-input" placeholder="e.g. Pre-maintenance snapshot" />
        </div>
        <div class="form-field">
          <label class="field-label">Description</label>
          <input v-model="localCreateDesc" class="form-input" placeholder="Optional description" />
        </div>
      </div>

      <div class="grid-2">
        <div class="form-field">
          <label class="field-label">Compression</label>
          <select v-model="localCreateCompression" class="form-select">
            <option value="none">None</option>
            <option value="gzip">Gzip</option>
            <option value="zip">Zip</option>
          </select>
          <div class="field-help" v-if="providerName">
            Database: {{ providerName }} {{ providerVersion }}
          </div>
        </div>
        <div class="form-field" v-if="!otherDatabase">
          <label class="field-label">Output Directory</label>
          <input v-model="localCreateOutputDir" class="form-input" placeholder="./data/backups" />
        </div>
      </div>
    </details>
    <div class="backup-notes" data-testid="backup-notes">
      <p v-if="otherDatabase">
        The file holds all data of Shelly Manager except the stored export files, {{ held }}: the files made earlier on
        this page are not in it.{{ advice }}
      </p>
      <p v-else-if="providerName">The file holds all data of Shelly Manager, {{ held }}.{{ advice }}</p>
      <p v-else-if="localCreatePasswords">The file holds passwords.{{ advice }}</p>
      <p v-else>The file is made without passwords.</p>
      <p>To put it back, press Restore in the list below. On another installation, upload it there first.</p>
      <template v-if="otherDatabase">
        <p>A backup of the database itself is made by whoever runs the database.</p>
        <p>
          Shelly Manager removes this file from its list when a newer export is stored and the file is older than 30
          days, or when 50 newer ones are there. Download it to keep it.
        </p>
        <p>
          The file is a SQLite file, also when the server runs on PostgreSQL or MySQL. Restore puts its data back into
          the server's own database.
        </p>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'

interface Props {
  createName: string
  createDesc: string
  createCompression: string
  createOutputDir: string
  createPasswords: boolean
  submitting: boolean
  error: string
  providerName?: string
  providerVersion?: string
}

const props = defineProps<Props>()

// A database other than SQLite has no backup file of its own: the server copies it.
const otherDatabase = computed(() => ['PostgreSQL', 'MySQL'].includes(props.providerName ?? ''))

const emit = defineEmits<{
  'update:createName': [value: string]
  'update:createDesc': [value: string]
  'update:createCompression': [value: string]
  'update:createOutputDir': [value: string]
  'update:createPasswords': [value: boolean]
  submit: []
}>()

// Local state with watchers for two-way binding
const localCreateName = ref(props.createName)
const localCreateDesc = ref(props.createDesc)
const localCreateCompression = ref(props.createCompression)
const localCreateOutputDir = ref(props.createOutputDir)
const localCreatePasswords = ref(props.createPasswords)
const held = computed(() => (localCreatePasswords.value ? 'passwords included' : 'without passwords'))
const advice = computed(() => (localCreatePasswords.value ? ' Keep it as you keep a password.' : ''))

// Watch local changes and emit
watch(localCreateName, (val) => emit('update:createName', val))
watch(localCreateDesc, (val) => emit('update:createDesc', val))
watch(localCreateCompression, (val) => emit('update:createCompression', val))
watch(localCreateOutputDir, (val) => emit('update:createOutputDir', val))
watch(localCreatePasswords, (val) => emit('update:createPasswords', val))

</script>

<style scoped>
.create-section {
  margin-bottom: 24px;
  padding: 16px;
  background: #f9fafb;
  border: 1px solid #e5e7eb;
  border-radius: 6px;
}

.grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.backup-notes {
  font-size: 0.875rem;
  color: #374151;
  margin-top: 8px;
}

.backup-notes p {
  margin: 4px 0;
}

.form-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.field-label {
  font-size: 0.875rem;
  font-weight: 500;
  color: #374151;
}

.field-help {
  font-size: 0.75rem;
  color: #6b7280;
  margin-top: 4px;
}

.form-select, .form-input {
  padding: 8px 12px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
  background: white;
  font-size: 0.875rem;
}


.form-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 12px;
}

.options {
  margin-top: 12px;
}

.options summary {
  cursor: pointer;
  margin-bottom: 8px;
}

.passwords-field {
  margin-bottom: 12px;
}

.primary-button {
  background-color: #3b82f6;
  color: white;
  border: none;
  padding: 10px 20px;
  border-radius: 6px;
  font-weight: 500;
  cursor: pointer;
  transition: background-color 0.2s;
}

.primary-button:hover:not(:disabled) {
  background-color: #2563eb;
}

.primary-button:disabled {
  background-color: #9ca3af;
  cursor: not-allowed;
}

.form-error {
  flex-basis: 100%;
  margin: 0;
  color: #dc2626;
  font-size: 0.875rem;
}
</style>
