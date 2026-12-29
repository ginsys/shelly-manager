<template>
  <section id="create-backup" class="create-section">
    <h2>Create Backup or Content Export</h2>
    <div class="grid-2">
      <div class="form-field">
        <label class="field-label">Create Type</label>
        <select v-model="localCreateType" class="form-select">
          <option value="backup">Backup file</option>
          <option value="json">Content Export: JSON</option>
          <option value="yaml">Content Export: YAML</option>
          <option value="sma">Content Export: SMA</option>
        </select>
        <!-- The backup file has its own notes below. -->
        <div class="field-help format-text" data-testid="format-text" v-if="localCreateType !== 'backup'">
          {{ formatText(localCreateType) }}
        </div>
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

    <!-- Backup options -->
    <div class="grid-2" v-if="localCreateType === 'backup'">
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
    <div class="backup-notes" data-testid="backup-notes" v-if="localCreateType === 'backup'">
      <p v-if="otherDatabase">
        The file holds all data of Shelly Manager except the stored export files, passwords included: the files made
        earlier on this page and on the export page are not in it. Keep it as you keep a password.
      </p>
      <p v-else>The file holds all data of Shelly Manager, passwords included. Keep it as you keep a password.</p>
      <p>
        To put it back, run <code>shelly-manager restore</code> with the file on an installation that uses SQLite.<template
          v-if="otherDatabase"> With PostgreSQL or MySQL, Restore in the list below puts it back too.</template>
      </p>
      <template v-if="otherDatabase">
        <p>A backup of the database itself is made by whoever runs the database.</p>
        <p>
          Shelly Manager removes this file from its list when a newer export is stored and the file is older than 30
          days, or when 50 newer ones are there. Download it to keep it.
        </p>
      </template>
    </div>

    <!-- Content export options -->
    <div class="grid-2" v-if="localCreateType === 'json'">
      <div class="form-field">
        <label class="field-label">JSON Options</label>
        <label class="checkbox-label">
          <input type="checkbox" v-model="localJsonOptions.pretty" />
          <span>Pretty-print JSON</span>
        </label>
        <label class="checkbox-label">
          <input type="checkbox" v-model="localJsonOptions.include_discovered" />
          <span>Include discovered devices</span>
        </label>
        <label class="field-label" style="margin-top:8px">Compression</label>
        <select v-model="localJsonCompression" class="form-select">
          <option value="none">None</option>
          <option value="gzip">Gzip</option>
          <option value="zip">Zip</option>
        </select>
      </div>
      <div class="form-field">
        <label class="field-label">Output Directory</label>
        <input v-model="localExportOutputDir" class="form-input" placeholder="Directory under the export directory (empty: the export directory)" />
      </div>
    </div>

    <div class="grid-2" v-if="localCreateType === 'yaml'">
      <div class="form-field">
        <label class="field-label">YAML Options</label>
        <label class="checkbox-label">
          <input type="checkbox" v-model="localYamlOptions.include_discovered" />
          <span>Include discovered devices</span>
        </label>
        <label class="field-label" style="margin-top:8px">Compression</label>
        <select v-model="localYamlCompression" class="form-select">
          <option value="none">None</option>
          <option value="gzip">Gzip</option>
          <option value="zip">Zip</option>
        </select>
      </div>
      <div class="form-field">
        <label class="field-label">Output Directory</label>
        <input v-model="localExportOutputDir" class="form-input" placeholder="Directory under the export directory (empty: the export directory)" />
      </div>
    </div>

    <div class="grid-2" v-if="localCreateType === 'sma'">
      <div class="form-field">
        <label class="field-label">SMA Options</label>
        <div class="grid-2">
          <div>
            <label class="field-label">Compression level (1-9)</label>
            <input class="form-input" type="number" min="1" max="9" v-model.number="localSmaOptions.compression_level" />
          </div>
        </div>
        <div class="grid-2">
          <label class="checkbox-label">
            <input type="checkbox" v-model="localSmaOptions.include_discovered" />
            <span>Include discovered devices</span>
          </label>
          <label class="checkbox-label">
            <input type="checkbox" v-model="localSmaOptions.exclude_sensitive" />
            <span>Exclude sensitive data</span>
          </label>
        </div>
      </div>
      <div class="form-field">
        <label class="field-label">Output Directory</label>
        <input v-model="localExportOutputDir" class="form-input" placeholder="Directory under the export directory (empty: the export directory)" />
      </div>
    </div>

    <div class="form-actions">
      <button class="primary-button" :disabled="submitting" @click="emit('submit')">
        {{ submitting ? 'Creating...' : 'Create' }}
      </button>
      <span v-if="error" class="form-error" style="margin-left:12px"><strong>Error:</strong> {{ error }}</span>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch } from 'vue'
import { formatText } from '@/utils/format-texts'

interface JsonOptions {
  pretty: boolean
  include_discovered: boolean
}

interface YamlOptions {
  include_discovered: boolean
}

interface SmaOptions {
  compression_level: number
  include_discovered: boolean
  exclude_sensitive: boolean
}

interface Props {
  createType: string
  createName: string
  createDesc: string
  createCompression: string
  createOutputDir: string
  exportOutputDir: string
  jsonOptions: JsonOptions
  yamlOptions: YamlOptions
  jsonCompression: string
  yamlCompression: string
  smaOptions: SmaOptions
  submitting: boolean
  error: string
  providerName?: string
  providerVersion?: string
}

const props = defineProps<Props>()

// A database other than SQLite has no backup file of its own: the server copies it.
const otherDatabase = computed(() => ['PostgreSQL', 'MySQL'].includes(props.providerName ?? ''))

const emit = defineEmits<{
  'update:createType': [value: string]
  'update:createName': [value: string]
  'update:createDesc': [value: string]
  'update:createCompression': [value: string]
  'update:createOutputDir': [value: string]
  'update:exportOutputDir': [value: string]
  'update:jsonOptions': [value: JsonOptions]
  'update:yamlOptions': [value: YamlOptions]
  'update:jsonCompression': [value: string]
  'update:yamlCompression': [value: string]
  'update:smaOptions': [value: SmaOptions]
  submit: []
}>()

// Local state with watchers for two-way binding
const localCreateType = ref(props.createType)
const localCreateName = ref(props.createName)
const localCreateDesc = ref(props.createDesc)
const localCreateCompression = ref(props.createCompression)
const localCreateOutputDir = ref(props.createOutputDir)
const localExportOutputDir = ref(props.exportOutputDir)
const localJsonOptions = reactive({ ...props.jsonOptions })
const localYamlOptions = reactive({ ...props.yamlOptions })
const localJsonCompression = ref(props.jsonCompression)
const localYamlCompression = ref(props.yamlCompression)
const localSmaOptions = reactive({ ...props.smaOptions })

// Watch local changes and emit
watch(localCreateType, (val) => emit('update:createType', val))
watch(localCreateName, (val) => emit('update:createName', val))
watch(localCreateDesc, (val) => emit('update:createDesc', val))
watch(localCreateCompression, (val) => emit('update:createCompression', val))
watch(localCreateOutputDir, (val) => emit('update:createOutputDir', val))
watch(localExportOutputDir, (val) => emit('update:exportOutputDir', val))
watch(localJsonOptions, (val) => emit('update:jsonOptions', { ...val }), { deep: true })
watch(localYamlOptions, (val) => emit('update:yamlOptions', { ...val }), { deep: true })
watch(localJsonCompression, (val) => emit('update:jsonCompression', val))
watch(localYamlCompression, (val) => emit('update:yamlCompression', val))
watch(localSmaOptions, (val) => emit('update:smaOptions', { ...val }), { deep: true })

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

.format-text { margin-bottom: 8px; }

.form-select, .form-input {
  padding: 8px 12px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
  background: white;
  font-size: 0.875rem;
}

.checkbox-label {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  cursor: pointer;
}

.form-actions {
  margin-top: 12px;
  display: flex;
  align-items: center;
  gap: 8px;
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
  color: #dc2626;
  font-size: 0.875rem;
}
</style>
