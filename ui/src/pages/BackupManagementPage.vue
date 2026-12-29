<template>
  <main style="padding:16px" data-testid="backup-management-page">
    <div class="page-header">
      <h1 data-testid="page-title">Backup Management</h1>
    </div>

    <!-- In-page Create Backup Panel -->
    <BackupCreateForm
      v-model:createType="createType"
      v-model:createName="createName"
      v-model:createDesc="createDesc"
      v-model:createCompression="createCompression"
      v-model:createOutputDir="createOutputDir"
      v-model:exportOutputDir="exportOutputDir"
      v-model:jsonOptions="jsonOptions"
      v-model:yamlOptions="yamlOptions"
      v-model:jsonCompression="jsonCompression"
      v-model:yamlCompression="yamlCompression"
      v-model:smaOptions="smaOptions"
      :submitting="createSubmitting"
      :error="createError2"
      :providerName="providerName"
      :providerVersion="providerVersion"
      @submit="createBackupPanel"
    />

    <!-- Backup Statistics -->
    <BackupStatisticsComponent :statistics="statistics" />

    <!-- Filters -->
    <BackupFilterBar
      v-model:filters="filters"
      :loading="loading"
      @filter-change="fetchBackups"
      @refresh="refreshData"
    />

    <!-- Staged restore and the result of the last start -->
    <RestoreStatus
      :status="restoreStatus"
      :read-failed="restoreReadFailed"
      :backups="backups"
      :cancelling="restoreCancelling"
      @cancel="cancelPendingRestore"
    />

    <BackupUpload :status="restoreStatus" @uploaded="refreshAfterUpload" />

    <!-- Backups Table -->
    <BackupList
      :backups="backups"
      :loading="loading"
      :error="error"
      :downloading="downloading"
      :restore-enabled="true"
      @download="downloadBackup"
      @restore="startRestore"
      @delete="confirmDelete"
    />

    <!-- Content Exports Table -->
    <ContentExportsList
      :content-exports="contentExports"
      @download="downloadContent"
    />


    <!-- Pagination -->
    <PaginationBar
      v-if="meta?.pagination"
      :page="meta.pagination.page"
      :totalPages="meta.pagination.total_pages"
      :hasNext="meta.pagination.has_next"
      :hasPrev="meta.pagination.has_previous"
      @update:page="(p: number) => { currentPage = p; fetchBackups() }"
    />

    <!-- Restore Modal -->
    <RestoreModal
      :show="showRestoreModal"
      :backup="restoreBackup"
      :preview="restorePreview"
      :loading="restoreLoading"
      :error="restoreError"
      :restore-supported="restoreStatus?.supported !== false"
      :staging="restoreStaging"
      :staged="restoreStaged"
      :replaces-pending="!!restoreStatus?.pending"
      :live="!!restoreStatus?.live"
      :kept-as="restoreKeptAs"
      @close="closeRestoreModal"
      @preview-restore="handlePreviewRestore"
      @stage-restore="handleStageRestore"
    />

    <!-- Delete Confirmation Modal -->
    <DeleteConfirmModal
      :backup="deleteConfirm"
      @confirm="performDelete"
      @cancel="deleteConfirm = null"
    />

    <!-- Success/Error Messages -->
    <div v-if="message.text" :class="['message', message.type]">
      {{ message.text }}
      <button class="message-close" @click="message.text = ''">✖</button>
    </div>
  </main>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, reactive, computed, watch } from 'vue'
import { useError } from '@/composables/useError'
import {
  listBackups,
  getBackupStatistics,
  createBackup,
  createJSONExport,
  createYAMLExport,
  createSMAExport,
  buildSMAExportConfig,
  outputPathField,
  deleteBackup,
  downloadBackupWithName,
  downloadExportWithName,
  previewRestore,
  stageRestore,
  putBack,
  getRestoreStatus,
  cancelRestore,
  type BackupItem,
  type BackupStatistics,
    type RestorePreview,
    type RestoreStatus as RestoreStatusData
  } from '@/api/export'
import api from '@/api/client'
import type { Device, Metadata } from '@/api/types'
import PaginationBar from '@/components/PaginationBar.vue'
import BackupStatisticsComponent from '@/components/backup/BackupStatistics.vue'
import BackupFilterBar from '@/components/backup/BackupFilterBar.vue'
import BackupList from '@/components/backup/BackupList.vue'
import ContentExportsList from '@/components/backup/ContentExportsList.vue'
import RestoreModal from '@/components/backup/RestoreModal.vue'
import RestoreStatus from '@/components/backup/RestoreStatus.vue'
import BackupUpload from '@/components/backup/BackupUpload.vue'
import DeleteConfirmModal from '@/components/backup/DeleteConfirmModal.vue'
import BackupCreateForm from '@/components/backup/BackupCreateForm.vue'

// State
const backups = ref<BackupItem[]>([])
const statistics = ref<BackupStatistics>({
  total: 0,
  success: 0, 
  failure: 0,
  total_size: 0,
  by_format: {}
})
const availableDevices = ref<Device[]>([])
const meta = ref<Metadata>()
const contentExports = ref<any[]>([])
// Create Export state
  const jsonOptions = reactive({ pretty: true, include_discovered: true })
  const yamlOptions = reactive({ include_discovered: true })
  const jsonCompression = ref<'none'|'gzip'|'zip'>('none')
  const yamlCompression = ref<'none'|'gzip'|'zip'>('none')
const smaOptions = reactive({
  compression_level: 6,
  include_discovered: true,
  exclude_sensitive: true,
})
const loading = ref(false)
const { error: errorObj, setError, clearError } = useError()
const error = computed(() => errorObj.value?.message || '')

// Filters
const filters = reactive({
  format: '',
  success: undefined as boolean | undefined
})
const currentPage = ref(1)
const pageSize = ref(20)

// UI State
  const showRestoreModal = ref(false)
const downloading = ref('')
const deleteConfirm = ref<BackupItem | null>(null)
  const message = reactive({ 
    text: '', 
    type: 'success' as 'success' | 'error' 
  })

  // In-page create backup state
  const createType = ref<'backup' | 'json' | 'yaml' | 'sma'>('backup')
  const createName = ref('')
  const createDesc = ref('')
  const createCompression = ref<'none' | 'gzip' | 'zip'>('gzip')
  const createOutputDir = ref('./data/backups')
  // A directory under the server's export directory; empty writes into the export directory itself
  const exportOutputDir = ref('')
  const createSubmitting = ref(false)
  const createError2 = ref('')
  const providerName = ref('')
  const providerVersion = ref('')

// Restore state
const restoreBackup = ref<BackupItem | null>(null)
const restorePreview = ref<RestorePreview | null>(null)
const restoreLoading = ref(false)
const restoreError = ref('')
const restoreStaging = ref(false)
const restoreStaged = ref(false)
const restoreKeptAs = ref('')
const restoreCancelling = ref(false)
// What the server reports; null until it answers. Only a 501 turns staging off.
const restoreStatus = ref<RestoreStatusData | null>(null)
const restoreReadFailed = ref(false)
let restoreCheckId = 0 // identifies the newest backup check or stage call; older answers are dropped
let restoreStatusId = 0 // the same for status reads

// Initialize
onMounted(() => {
  // Load data asynchronously without blocking page render
  loadInitialData()
})

/**
 * Load initial data in parallel (non-blocking)
 */
function loadInitialData() {
  // Fire and forget - don't block UI rendering
  Promise.all([
    fetchBackups().catch(err => console.warn('Failed to fetch backups:', err)),
    fetchStatistics().catch(err => console.warn('Failed to fetch statistics:', err)),
    fetchAvailableDevices().catch(err => console.warn('Failed to fetch devices:', err)),
    fetchContentExports().catch(err => console.warn('Failed to fetch content exports:', err)),
    loadRestoreStatus(),
  ]).catch(err => {
    console.warn('Some data failed to load:', err)
  })
}

/**
 * Fetch backups list with current filters
 */
async function fetchBackups() {
  loading.value = true
  clearError()

  try {
    const result = await listBackups({
      page: currentPage.value,
      pageSize: pageSize.value,
      format: filters.format || undefined,
      success: filters.success
    })

    backups.value = result.items
    meta.value = result.meta
  } catch (err: any) {
    setError(err, { action: 'Loading backups', resource: 'Backup' })
  } finally {
    loading.value = false
  }
}

// Fetch content exports (JSON, YAML, SMA)
async function fetchContentExports() {
  try {
    const [jsonList, yamlList, smaList] = await Promise.all([
      // Reuse export history API via UI helper
      // Using direct API to filter by plugin
      api.get('/export/history', { params: { page: 1, page_size: 50, plugin: 'json' } }),
      api.get('/export/history', { params: { page: 1, page_size: 50, plugin: 'yaml' } }),
      api.get('/export/history', { params: { page: 1, page_size: 50, plugin: 'sma' } }),
    ])
    const extract = (res: any) => (res.data?.data?.history || []).map((x: any) => ({
      id: x.id,
      export_id: x.export_id,
      plugin_name: x.plugin_name,
      format: x.format,
      record_count: x.record_count,
      file_size: x.file_size,
      created_at: x.created_at,
      success: x.success,
    }))
    contentExports.value = [
      ...extract(jsonList),
      ...extract(yamlList),
      ...extract(smaList),
    ].sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime())
  } catch (err) {
    console.error('Failed to fetch content exports:', err)
    contentExports.value = []
  }
}

/**
 * Fetch backup statistics
 */
async function fetchStatistics() {
  try {
    statistics.value = await getBackupStatistics()
  } catch (err) {
    console.error('Failed to load backup statistics:', err)
  }
}

/**
 * Fetch available devices for backup selection
 */
async function fetchAvailableDevices() {
  try {
    const res = await api.get('/devices', { params: { page_size: 1000 } })
    if (res.data && res.data.success && res.data.data && res.data.data.devices) {
      availableDevices.value = res.data.data.devices
    } else {
      availableDevices.value = []
    }
  } catch (err) {
    console.error('Failed to load devices:', err)
    availableDevices.value = []
  }
}

/**
 * Refresh all data
 */
async function refreshData() {
  await Promise.all([
    fetchBackups(),
    fetchStatistics(),
    fetchAvailableDevices(),
    loadRestoreStatus()
  ])
  showMessage('Data refreshed successfully', 'success')
}

async function createBackupPanel() {
  createSubmitting.value = true
  createError2.value = ''
  try {
    if (createType.value === 'backup') {
        const payload: any = {
          name: createName.value,
          description: createDesc.value,
          format: 'sqlite',
          config: { 
            output_path: createOutputDir.value,
            compression: createCompression.value !== 'none',
            compression_algo: createCompression.value === 'zip' ? 'zip' : 'gzip',
          },
        }
        await createBackup(payload)
        showMessage(`Backup "${createName.value || 'snapshot'}" created successfully`, 'success')
        await Promise.all([fetchBackups(), fetchStatistics()])
    } else if (createType.value === 'json') {
      await createJSONExport({
        ...outputPathField(exportOutputDir.value),
        ...jsonOptions,
        compression: jsonCompression.value !== 'none',
        compression_algo: jsonCompression.value === 'zip' ? 'zip' : 'gzip',
      })
      showMessage('JSON export created successfully', 'success')
      await fetchContentExports()
    } else if (createType.value === 'yaml') {
      await createYAMLExport({
        ...outputPathField(exportOutputDir.value),
        ...yamlOptions,
        compression: yamlCompression.value !== 'none',
        compression_algo: yamlCompression.value === 'zip' ? 'zip' : 'gzip',
      })
      showMessage('YAML export created successfully', 'success')
      await fetchContentExports()
    } else if (createType.value === 'sma') {
        await createSMAExport(
          buildSMAExportConfig(exportOutputDir.value, smaOptions),
          {},
          {}
        )
        showMessage('SMA export created successfully', 'success')
        await fetchContentExports()
    }
  } catch (err: any) {
    // A refused backup says why in the answer; the client's own message names a status code only.
    const reason = createType.value === 'backup' ? err.response?.data?.error?.message : ''
    createError2.value = reason || err.message || 'Failed to create backup'
  } finally {
    createSubmitting.value = false
  }
}

/**
 * Download a backup file
 */
async function downloadBackup(backupId: string, backupName: string) {
  downloading.value = backupId
  
  try {
    const { blob, filename } = await downloadBackupWithName(backupId)
    
    // Create download link
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename || `${backupName}-${backupId}`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
    
    showMessage('Backup downloaded successfully', 'success')
  } catch (err: any) {
    showMessage(err.message || 'Failed to download backup', 'error')
  } finally {
    downloading.value = ''
  }
}

/**
 * Start restore process
 */
function startRestore(backup: BackupItem) {
  restoreCheckId++ // a check still pending for another backup must not land here
  restoreBackup.value = backup
  restorePreview.value = null
  restoreError.value = ''
  restoreLoading.value = false
  restoreStaging.value = false
  restoreStaged.value = false
  showRestoreModal.value = true
  // What would be replaced is what a person decides on, so the window says it as it opens.
  if (restoreStatus.value?.live) handlePreviewRestore()
}
// A click can come before the status does: the check then starts when the status arrives.
watch(() => restoreStatus.value?.live, (live) => {
  // Not once a check is there: a new one would drop the answer of a put back that runs.
  if (live && showRestoreModal.value && !restorePreview.value) handlePreviewRestore()
})

/**
 * Read the staged restore and the last result. A failed read leaves the last known status: the
 * stage call is the authority and refuses by itself. The newest read owns both the status and
 * whether the status panel says it could not be read.
 */
async function loadRestoreStatus() {
  const mine = ++restoreStatusId
  try {
    const status = await getRestoreStatus()
    if (mine !== restoreStatusId) return // an older read must not undo a newer one
    restoreStatus.value = status
    restoreReadFailed.value = false
  } catch (err) {
    console.warn('Failed to read the restore status:', err)
    if (mine === restoreStatusId) restoreReadFailed.value = true
  }
  // While a put back runs, read again; after it, the data on this page is another.
  if (mine !== restoreStatusId || pageLeft) return
  clearTimeout(runningTimer)
  if (restoreStatus.value?.running) runningTimer = setTimeout(loadRestoreStatus, 5000)
}

let runningTimer: ReturnType<typeof setTimeout> | undefined
let pageLeft = false
onUnmounted(() => {
  pageLeft = true
  clearTimeout(runningTimer)
})

watch(
  () => restoreStatus.value?.running,
  (running, was) => {
    if (was && !running) {
      Promise.all([fetchBackups(), fetchStatistics(), fetchAvailableDevices(), fetchContentExports()])
    }
  },
)

async function refreshAfterUpload() {
  // The content exports too: the history keeps the newest 50, so an upload can push one out.
  // And the status: a put back that another window started refuses an upload.
  await Promise.all([fetchBackups(), fetchStatistics(), fetchContentExports(), loadRestoreStatus()])
}

/**
 * Stage the checked backup. The server runs its full checks and answers 202, or refuses with the
 * reason and stages nothing. After a 202 the status is read again, even if the dialog was closed
 * meanwhile: the server's state changed, not only the dialog's.
 */
async function handleStageRestore() {
  if (!restoreBackup.value) return
  if (restorePreview.value?.content) return handlePutBack(restoreBackup.value.backup_id)

  const mine = ++restoreCheckId
  restoreStaging.value = true
  restoreError.value = ''

  try {
    await stageRestore(restoreBackup.value.backup_id)
    if (mine === restoreCheckId) restoreStaged.value = true
    await loadRestoreStatus()
  } catch (err: any) {
    if (err.status === 501) {
      restoreStatus.value = { supported: false, pending: null, lastResult: null }
    }
    const reason = err.message || 'Failed to stage the restore'
    if (err.answered === false) {
      // No answer came back, so the server may have staged it: read what it holds.
      await loadRestoreStatus()
      if (mine === restoreCheckId) {
        restoreError.value = `It is not known whether the restore was staged; the restore status is read again. ${reason}`
      }
    } else if (mine === restoreCheckId) {
      restoreError.value = `Nothing was staged. ${reason}`
    }
  } finally {
    if (mine === restoreCheckId) restoreStaging.value = false
  }
}

async function handlePutBack(backupId: string) {
  const mine = ++restoreCheckId
  restoreStaging.value = true
  restoreError.value = ''

  try {
    const keptAs = await putBack(backupId)
    if (mine === restoreCheckId) {
      restoreKeptAs.value = keptAs
      restoreStaged.value = true
    }
  } catch (err: any) {
    if (mine === restoreCheckId) restoreError.value = err.message
  } finally {
    if (mine === restoreCheckId) restoreStaging.value = false
    // The data was replaced and a copy was added, also when the window was closed meanwhile.
    await Promise.all([
      loadRestoreStatus(),
      fetchBackups(),
      fetchStatistics(),
      fetchAvailableDevices(),
      fetchContentExports(),
    ])
  }
}

async function cancelPendingRestore() {
  restoreCancelling.value = true
  try {
    await cancelRestore()
    await loadRestoreStatus()
  } catch (err: any) {
    showMessage(err.message || 'Failed to cancel the restore', 'error')
  } finally {
    restoreCancelling.value = false
  }
}

/**
 * Check a stored backup. Only the newest check may update the dialog: closing it or opening
 * another backup makes an older answer stale, and it must not be shown under another name.
 */
async function handlePreviewRestore() {
  if (!restoreBackup.value) return

  const mine = ++restoreCheckId
  restoreLoading.value = true
  restoreError.value = ''
  restorePreview.value = null // a failed recheck must not leave the earlier answer standing

  try {
    const result = await previewRestore(restoreBackup.value.backup_id)
    if (mine === restoreCheckId) restorePreview.value = result
  } catch (err: any) {
    if (mine === restoreCheckId) restoreError.value = err.message || 'Failed to check the backup'
  } finally {
    if (mine === restoreCheckId) restoreLoading.value = false
  }
}

/**
 * Confirm backup deletion
 */
function confirmDelete(backup: BackupItem) {
  deleteConfirm.value = backup
}

/**
 * Perform backup deletion
 */
async function performDelete() {
  if (!deleteConfirm.value) return
  
  try {
    await deleteBackup(deleteConfirm.value.backup_id)
    showMessage(`Backup "${deleteConfirm.value.name}" deleted successfully`, 'success')
    deleteConfirm.value = null
    
    // Refresh the list
    await fetchBackups()
    await fetchStatistics()
  } catch (err: any) {
    showMessage(err.message || 'Failed to delete backup', 'error')
  }
}

/**
 * Close restore modal
 */
function closeRestoreModal() {
  restoreCheckId++
  showRestoreModal.value = false
  restoreBackup.value = null
  restorePreview.value = null
  restoreError.value = ''
  restoreLoading.value = false
  restoreStaging.value = false
  restoreStaged.value = false
}

/**
 * Show message
 */
function showMessage(text: string, type: 'success' | 'error') {
  message.text = text
  message.type = type
  
  // Auto-hide success messages
  if (type === 'success') {
    setTimeout(() => {
      if (message.text === text) {
        message.text = ''
      }
    }, 5000)
  }
}

  // Fetch provider info to label backup formats appropriately
  onMounted(async () => {
    try {
      const res = await api.get('/version')
      const data = res.data?.data
      if (data) {
        providerName.value = data.database_provider_name || ''
        providerVersion.value = data.database_provider_version || ''
      }
    } catch {}

  })

// Download a content export (JSON/YAML/SMA)
async function downloadContent(id: string) {
  try {
    const { blob, filename } = await downloadExportWithName(id)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename || `export-${id}`
    a.click()
    URL.revokeObjectURL(url)
    showMessage('Export downloaded successfully', 'success')
  } catch (err: any) {
    showMessage(err.message || 'Failed to download export', 'error')
  }
}
</script>

<style scoped>
.page-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 24px;
}

.page-header h1 {
  margin: 0;
  color: #1f2937;
}

.primary-button {
  background-color: #3b82f6;
  color: white;
  border: none;
  padding: 10px 20px;
  border-radius: 6px;
  font-weight: 500;
  cursor: pointer;
  display: flex;
  align-items: center;
  gap: 8px;
  transition: background-color 0.2s;
}

.primary-button:hover {
  background-color: #2563eb;
}

/* In-page create backup panel styles */
.create-section { 
  margin-bottom: 24px; 
  padding: 16px; 
  background: #f9fafb; 
  border: 1px solid #e5e7eb; 
  border-radius: 6px 
}
.grid-2 { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px }
.form-actions { margin-top: 12px; display:flex; align-items:center; gap: 8px }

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

.form-section {
  margin-bottom: 24px;
}

.form-section h4 {
  margin: 0 0 12px 0;
  color: #1f2937;
  font-size: 1rem;
}

.checkbox-label {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  cursor: pointer;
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

.confirm-modal {
  padding: 24px;
  max-width: 400px;
}

.confirm-modal h3 {
  margin: 0 0 16px 0;
  color: #1f2937;
}

.confirm-modal p {
  margin: 0 0 8px 0;
  color: #4b5563;
}

.confirm-modal .warning {
  color: #dc2626;
  font-weight: 500;
  margin-bottom: 24px;
}

.modal-actions {
  display: flex;
  gap: 12px;
  justify-content: flex-end;
}

.secondary-button {
  background: #f3f4f6;
  color: #374151;
  border: 1px solid #d1d5db;
  padding: 8px 16px;
  border-radius: 4px;
  cursor: pointer;
  transition: background-color 0.2s;
}

.secondary-button:hover {
  background: #e5e7eb;
}

.danger-button {
  background: #dc2626;
  color: white;
  border: none;
  padding: 8px 16px;
  border-radius: 4px;
  cursor: pointer;
  transition: background-color 0.2s;
}

.danger-button:hover {
  background: #b91c1c;
}

.form-error {
  margin-bottom: 20px;
  padding: 12px;
  background: #fee2e2;
  border: 1px solid #fecaca;
  border-radius: 6px;
  color: #dc2626;
  font-size: 0.875rem;
}

.message {
  position: fixed;
  top: 20px;
  right: 20px;
  padding: 12px 16px;
  border-radius: 6px;
  display: flex;
  align-items: center;
  gap: 12px;
  z-index: 1001;
  box-shadow: 0 4px 6px rgba(0, 0, 0, 0.1);
}

.message.success {
  background: #dcfce7;
  color: #166534;
  border: 1px solid #bbf7d0;
}

.message.error {
  background: #fee2e2;
  color: #dc2626;
  border: 1px solid #fecaca;
}

.message-close {
  background: none;
  border: none;
  color: inherit;
  cursor: pointer;
  font-size: 1.1rem;
  padding: 0;
  line-height: 1;
}

/* Responsive design */
@media (max-width: 768px) {
  .page-header {
    flex-direction: column;
    align-items: flex-start;
    gap: 16px;
  }

  .stats {
    flex-direction: column;
  }

  .filter-row {
    flex-direction: column;
    align-items: stretch;
    gap: 12px;
  }

  .filter-actions {
    margin-left: 0;
  }

  .action-buttons {
    flex-direction: column;
    gap: 2px;
  }

  .action-btn {
    width: 100%;
    text-align: center;
  }

  .modal-content {
    margin: 8px;
  }

  .preview-stats {
    grid-template-columns: 1fr;
  }
}
</style>
