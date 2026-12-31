<template>
  <main style="padding:16px" data-testid="backup-management-page">
    <div class="page-header">
      <h1 data-testid="page-title">Backups</h1>
    </div>

    <BackupCreateForm
      v-model:createName="createName"
      v-model:createDesc="createDesc"
      v-model:createCompression="createCompression"
      v-model:createOutputDir="createOutputDir"
      :submitting="createSubmitting"
      :error="createError2"
      :providerName="providerName"
      :providerVersion="providerVersion"
      @submit="createBackupPanel"
    >
      <BackupUpload :status="restoreStatus" @uploaded="refreshAfterUpload" />
    </BackupCreateForm>

    <!-- Staged restore and the result of the last start -->
    <RestoreStatus
      :status="restoreStatus"
      :read-failed="restoreReadFailed"
      :backups="backups"
      :cancelling="restoreCancelling"
      @cancel="cancelPendingRestore"
    />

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

    <!-- Pagination -->
    <PaginationBar
      v-if="meta?.pagination"
      :page="meta.pagination.page"
      :totalPages="meta.pagination.total_pages"
      :hasNext="meta.pagination.has_next"
      :hasPrev="meta.pagination.has_previous"
      @update:page="(p: number) => { currentPage = p; fetchBackups() }"
    />

    <DevicesFile :data-generation="dataGeneration" />

    <!-- Older JSON and YAML exports, only where there are any -->
    <ContentExportsList
      v-if="contentExports.length || contentExportsFailed"
      :content-exports="contentExports"
      :error="contentExportsFailed ? 'The older exports could not be read.' : ''"
      :truncated="contentExportsTruncated"
      @download="downloadContent"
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
  createBackup,
  deleteBackup,
  downloadBackupWithName,
  downloadExportWithName,
  previewRestore,
  stageRestore,
  putBack,
  getRestoreStatus,
  cancelRestore,
  type BackupItem,
    type RestorePreview,
    type RestoreStatus as RestoreStatusData
  } from '@/api/export'
import api from '@/api/client'
import type { Metadata } from '@/api/types'
import PaginationBar from '@/components/PaginationBar.vue'
import BackupList from '@/components/backup/BackupList.vue'
import ContentExportsList from '@/components/backup/ContentExportsList.vue'
import RestoreModal from '@/components/backup/RestoreModal.vue'
import RestoreStatus from '@/components/backup/RestoreStatus.vue'
import BackupUpload from '@/components/backup/BackupUpload.vue'
import DeleteConfirmModal from '@/components/backup/DeleteConfirmModal.vue'
import BackupCreateForm from '@/components/backup/BackupCreateForm.vue'
import DevicesFile from '@/components/backup/DevicesFile.vue'

// State
const backups = ref<BackupItem[]>([])
const meta = ref<Metadata>()
const contentExports = ref<any[]>([])
const contentExportsFailed = ref(false)
const contentExportsTruncated = ref(false)
const loading = ref(false)
const { error: errorObj, setError, clearError } = useError()
const error = computed(() => errorObj.value?.message || '')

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
  const createName = ref('')
  const createDesc = ref('')
  const createCompression = ref<'none' | 'gzip' | 'zip'>('gzip')
  const createOutputDir = ref('./data/backups')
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
let contentExportsId = 0 // and for reads of the older exports
let backupsId = 0 // and for reads of the backups
const dataGeneration = ref(0) // another one after a put back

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
    fetchContentExports().catch(err => console.warn('Failed to fetch content exports:', err)),
    loadRestoreStatus(),
  ]).catch(err => {
    console.warn('Some data failed to load:', err)
  })
}

/**
 * Fetch one page of the backups list
 */
async function fetchBackups() {
  const mine = ++backupsId
  loading.value = true
  clearError()

  try {
    const result = await listBackups({
      page: currentPage.value,
      pageSize: pageSize.value,
    })
    if (mine !== backupsId) return // an older read must not undo a newer one

    // Deleting the last backup of a page removes that page: step back to the one before.
    if (!result.items.length && currentPage.value > 1) {
      currentPage.value--
      return fetchBackups()
    }
    backups.value = result.items
    meta.value = result.meta
  } catch (err: any) {
    if (mine === backupsId) setError(err, { action: 'Loading backups', resource: 'Backup' })
  } finally {
    if (mine === backupsId) loading.value = false
  }
}

// Fetch content exports (JSON, YAML)
async function fetchContentExports() {
  const mine = ++contentExportsId
  try {
    const [jsonList, yamlList] = await Promise.all([
      // Reuse export history API via UI helper
      // Using direct API to filter by plugin
      api.get('/export/history', { params: { page: 1, page_size: 50, plugin: 'json' } }),
      api.get('/export/history', { params: { page: 1, page_size: 50, plugin: 'yaml' } }),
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
      error_message: x.error_message,
    }))
    if (mine !== contentExportsId) return // an older read must not undo a newer one
    contentExports.value = [
      ...extract(jsonList),
      ...extract(yamlList),
    ].sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime())
    contentExportsTruncated.value = [jsonList, yamlList].some(res => res.data?.meta?.pagination?.has_next)
    contentExportsFailed.value = false
  } catch (err) {
    console.error('Failed to fetch content exports:', err)
    if (mine !== contentExportsId) return
    contentExports.value = []
    contentExportsTruncated.value = false
    contentExportsFailed.value = true
  }
}

/**
 * The backups and the older exports: storing a backup can remove the oldest stored export.
 */
function reloadLists() {
  return Promise.all([fetchBackups(), fetchContentExports()])
}

async function createBackupPanel() {
  createSubmitting.value = true
  createError2.value = ''
  try {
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
  } catch (err: any) {
    // A refused backup says why in the answer; the client's own message names a status code only.
    createError2.value = err.response?.data?.error?.message || err.message || 'Failed to create backup'
  } finally {
    // Also after a failure: the server may have made the backup and not answered.
    await reloadLists()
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
      dataGeneration.value++
      reloadLists()
    }
  },
)

async function refreshAfterUpload() {
  // The content exports too: the history keeps the newest 50, so an upload can push one out.
  // And the status: a put back that another window started refuses an upload.
  await Promise.all([reloadLists(), loadRestoreStatus()])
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
    // A checked devices file was compared with what is replaced now.
    dataGeneration.value++
    // The data was replaced and a copy was added, also when the window was closed meanwhile.
    await Promise.all([loadRestoreStatus(), reloadLists()])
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

const deleting = new Set<string>() // backups whose delete the server has not answered yet

/**
 * Perform backup deletion
 */
async function performDelete() {
  // The question can be closed, or asked for another backup, while the server works.
  const target = deleteConfirm.value
  // A second press would ask the server to delete what the first one removes.
  if (!target || deleting.has(target.backup_id)) return
  deleting.add(target.backup_id)

  try {
    await deleteBackup(target.backup_id)
    showMessage(`Backup "${target.name}" deleted successfully`, 'success')
    if (deleteConfirm.value?.backup_id === target.backup_id) deleteConfirm.value = null

  } catch (err: any) {
    showMessage(err.message || 'Failed to delete backup', 'error')
  } finally {
    deleting.delete(target.backup_id)
    await reloadLists()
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

// Download a content export (JSON/YAML)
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

/* A list of one page has no pagination below it. */
.devices-file {
  margin-top: 24px;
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

}
</style>
