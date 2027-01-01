<template>
  <div v-if="show" class="modal-overlay" @click="emit('close')">
    <div class="modal-content restore-modal" @click.stop>
      <div class="modal-header">
        <h3>Restore Backup</h3>
        <button class="close-button" @click="emit('close')">✖</button>
      </div>

      <div class="restore-content">
        <div class="backup-info">
          <h4>{{ backup?.name }}</h4>
          <p>{{ backup?.description }}</p>
          <div class="backup-details">
            <span>Format: {{ backup?.format.toUpperCase() }}</span> •
            <span>Size: {{ formatFileSize(backup?.file_size || 0) }}</span>
          </div>
        </div>

        <div v-if="staged && atOnce" class="restore-notice">
          {{ backup?.name }} was put back. What was there was kept as '{{ keptAs }}'.
        </div>
        <div v-else-if="staged" class="restore-notice" data-testid="restore-staged">
          The restore is applied when the server next starts. Restart the server to apply it.
        </div>
        <div v-else-if="atOnce" class="restore-notice">
          Everything in Shelly Manager is replaced by what this file holds, except the list of backups and exports
          with their files, and the setup of new devices. Putting it back contacts no device. Timed searches and
          checks then follow the schedules in the file and the settings of the server.
        </div>
        <div v-else class="restore-notice" data-testid="restore-two-steps">
          <strong>A restore is applied when the server next starts.</strong>
          Staging checks the backup and keeps a copy; the running database is not touched until you
          restart the server.
        </div>

        <div v-if="staged && dropped" class="restore-notice">
          The passwords of this backup are not restored. Type them again afterwards.
        </div>

        <div v-if="!restoreSupported" class="form-error" data-testid="restore-sqlite-only">
          {{ RESTORE_SQLITE_ONLY }}. The check below still works.
        </div>

        <div v-if="preview && !(staged && atOnce)" class="restore-preview">
          <h4>{{ preview.valid ? 'The backup file can be opened' : 'The backup file is not usable' }}</h4>
          <div v-if="preview.content" class="preview-stats">
            <div>Added to the list: {{ new Date(preview.created_at).toLocaleString() }}</div>
            <div>Devices: {{ preview.content.devices }}</div>
            <div>Templates: {{ preview.content.templates }}</div>
            <div>{{ devicesAre(preview.content.devices_only_here, 'here') }} not in the file</div>
            <div>{{ devicesAre(preview.content.devices_only_in_file, 'in the file') }} not here</div>
          </div>
          <div v-else class="preview-stats">
            <div>Size on disk: {{ formatFileSize(preview.file_size) }}</div>
            <div>Records when created: {{ preview.record_count }}</div>
          </div>

          <div v-if="preview.warnings?.length" class="warnings">
            <h5>Notes</h5>
            <ul>
              <li v-for="warning in preview.warnings" :key="warning">
                {{ warning }}
              </li>
            </ul>
          </div>

          <div v-if="preview.errors?.length" class="conflicts">
            <h5>Problems</h5>
            <ul>
              <li v-for="problem in preview.errors" :key="problem">
                {{ problem }}
              </li>
            </ul>
          </div>
        </div>

        <div v-if="needPassword.length" class="warnings" data-testid="need-passwords">
          <h5>These need a password:</h5>
          <ul>
            <li v-for="line in needPassword" :key="line">{{ line }}</li>
          </ul>
        </div>

        <div v-if="otherKey" class="other-key">
          <p>This backup's passwords are encrypted with another key ({{ otherKey }}).</p>
          <label for="old-key">Old key</label>
          <input id="old-key" v-model="oldKey" type="password" autocomplete="new-password" data-testid="old-key" />
          <p class="other-key-help">
            The key the server had when this backup was made. Without it, the passwords, hidden action addresses,
            texts with an @ and stored export files encrypted with it are
            lost<template v-if="!atOnce">, and unfinished set-up tasks fail</template>.
          </p>
        </div>

        <div v-if="error" class="form-error">
          <strong>Error:</strong> {{ error }}
        </div>

        <p v-if="canStage && replacesPending && !staged" class="replaces-note">
          This replaces the restore already staged.
        </p>

        <div class="modal-actions">
          <button type="button" @click="emit('close')" class="secondary-button">
            Close
          </button>
          <template v-if="!staged">
            <button
              v-if="!preview?.content"
              type="button"
              class="primary-button"
              :disabled="loading || staging"
              @click="emit('preview-restore')"
            >
              {{ loading ? 'Checking...' : 'Check backup' }}
            </button>
            <template v-if="otherKey">
              <button
                type="button"
                class="secondary-button"
                data-testid="restore-without-passwords"
                :disabled="staging"
                @click="restoreOtherKey({ without_passwords: true })"
              >
                {{ staging && dropped ? busy : 'Restore without the passwords' }}
              </button>
              <button
                type="button"
                class="primary-button"
                data-testid="restore-with-old-key"
                :disabled="staging || !oldKey"
                @click="restoreOtherKey({ old_key: oldKey })"
              >
                {{ staging && !dropped ? busy : 'Restore' }}
              </button>
            </template>
            <button
              v-else-if="canStage"
              type="button"
              class="primary-button stage-button"
              :disabled="staging"
              @click="emit('stage-restore')"
            >
              {{ staging ? busy : atOnce ? 'Put back' : 'Stage restore' }}
            </button>
          </template>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RESTORE_SQLITE_ONLY, type BackupItem, type RestoreChoice, type RestorePreview } from '@/api/export'

interface Props {
  show: boolean
  backup: BackupItem | null
  preview: RestorePreview | null
  loading: boolean
  error: string
  // Staging is offered after a usable check, on a database that supports it. The check itself
  // works on every database.
  restoreSupported?: boolean
  staging?: boolean
  staged?: boolean
  replacesPending?: boolean
  // The server puts a backup back at once, and names the copy it kept of what was there.
  live?: boolean
  keptAs?: string
  // What the restore's own answer says is not saved here.
  restoredNeedPassword?: string[]
}

const props = withDefaults(defineProps<Props>(), {
  restoreSupported: true,
  staging: false,
  staged: false,
  replacesPending: false,
  live: false,
  keptAs: '',
  restoredNeedPassword: () => [],
})

// Before the yes what the check found; after it what the restore itself found.
const needPassword = computed(() => (props.staged ? props.restoredNeedPassword : (props.preview?.need_password ?? [])))

// The check of a backup also says so, so the button never promises a restart that does not come.
const atOnce = computed(() => props.live || !!props.preview?.content)

function devicesAre(count: number, where: string): string {
  return count === 1 ? `1 device ${where} is` : `${count} devices ${where} are`
}

// Not while a check runs: a stage call would make that check's answer stale and leave it pending.
const canStage = computed(() => props.restoreSupported && props.preview?.valid === true && !props.loading)

const emit = defineEmits<{
  close: []
  'preview-restore': []
  'stage-restore': [choice?: RestoreChoice]
}>()

const busy = computed(() => (atOnce.value ? 'Putting back...' : 'Staging...'))

// A backup of another key is restored with that key or without its passwords, so the one button is two.
const otherKey = computed(() => (canStage.value && !props.staged ? props.preview?.other_key : undefined))

// The old key lives in this window only, and goes when the window closes.
const oldKey = ref('')
const dropped = ref(false) // the last press was the one without the passwords
watch(
  () => [props.show, props.backup?.backup_id],
  () => {
    oldKey.value = ''
    dropped.value = false
  },
)

function restoreOtherKey(choice: RestoreChoice) {
  dropped.value = 'without_passwords' in choice
  emit('stage-restore', choice)
}

/**
 * Format file size for display
 */
function formatFileSize(bytes: number): string {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}
</script>

<style scoped>
.modal-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: rgba(0, 0, 0, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1000;
  padding: 16px;
}

.modal-content {
  background: white;
  border-radius: 8px;
  max-width: 800px;
  width: 100%;
  max-height: 90vh;
  overflow: auto;
}

.restore-modal {
  max-width: 600px;
}

.modal-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 24px;
  border-bottom: 1px solid #e5e7eb;
}

.modal-header h3 {
  margin: 0;
  color: #1f2937;
}

.close-button {
  background: none;
  border: none;
  color: #6b7280;
  cursor: pointer;
  font-size: 1.2rem;
  padding: 4px;
  line-height: 1;
  transition: color 0.2s;
}

.close-button:hover {
  color: #374151;
}

.restore-content {
  padding: 24px;
}

.backup-info {
  margin-bottom: 24px;
  padding: 16px;
  background: #f3f4f6;
  border-radius: 6px;
}

.backup-info h4 {
  margin: 0 0 8px 0;
  color: #1f2937;
}

.backup-info p {
  margin: 0 0 12px 0;
  color: #4b5563;
}

.backup-details {
  font-size: 0.875rem;
  color: #6b7280;
}

.restore-notice {
  margin-bottom: 24px;
  padding: 12px 16px;
  background: #fffbeb;
  border: 1px solid #fde68a;
  border-radius: 6px;
  color: #92400e;
  font-size: 0.875rem;
}

.restore-preview {
  margin-bottom: 24px;
  padding: 16px;
  background: #f0f9ff;
  border: 1px solid #bae6fd;
  border-radius: 6px;
}

.restore-preview h4 {
  margin: 0 0 12px 0;
  color: #1f2937;
}

.preview-stats {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 8px;
  margin-bottom: 16px;
  font-size: 0.875rem;
}

.warnings, .conflicts {
  margin-bottom: 12px;
}

.warnings h5, .conflicts h5 {
  margin: 0 0 8px 0;
  color: #1f2937;
}

.warnings ul, .conflicts ul {
  margin: 0;
  padding-left: 20px;
  font-size: 0.875rem;
}

.warnings {
  color: #d97706;
}

.conflicts {
  color: #dc2626;
}

.other-key {
  margin-bottom: 16px;
  font-size: 0.875rem;
  color: #1f2937;
}

.other-key label {
  display: block;
  font-weight: 500;
}

.other-key input {
  box-sizing: border-box;
  width: 100%;
  padding: 8px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
}

.other-key-help {
  margin: 4px 0 0;
  color: #4b5563;
}

.replaces-note {
  margin: 0 0 16px;
  color: #92400e;
  font-size: 0.875rem;
}

.form-error {
  margin-bottom: 16px;
  padding: 12px;
  background: #fee2e2;
  border: 1px solid #fecaca;
  border-radius: 4px;
  color: #991b1b;
  font-size: 0.875rem;
}

.modal-actions {
  display: flex;
  gap: 8px;
  justify-content: flex-end;
}

.primary-button, .secondary-button {
  padding: 10px 20px;
  border-radius: 6px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s;
}

.primary-button {
  background-color: #3b82f6;
  color: white;
  border: none;
}

.primary-button:hover:not(:disabled) {
  background-color: #2563eb;
}

.primary-button:disabled {
  background-color: #9ca3af;
  cursor: not-allowed;
}

.secondary-button {
  background: white;
  border: 1px solid #d1d5db;
  color: #374151;
}

.secondary-button:hover:not(:disabled) {
  background: #f3f4f6;
}

.secondary-button:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
