<template>
  <main style="padding:16px">
    <router-link to="/provisioning" class="link-button">← New devices</router-link>
    <h1>Earlier set-ups</h1>

    <div style="margin-bottom:16px;display:flex;gap:12px">
      <select v-model="statusFilter" @change="load" class="form-input" style="width:auto">
        <option value="">All Statuses</option>
        <option value="pending">Pending</option>
        <option value="running">Running</option>
        <option value="completed">Completed</option>
        <option value="failed">Failed</option>
      </select>
      <button class="secondary-button" @click="load">Refresh</button>
    </div>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="task-action-error"
      @dismiss="clearActionError"
    />

    <DataTable :rows="store.tasks" :loading="store.tasksLoading" :error="store.tasksError" :cols="6" :rowKey="row => row.id">
      <template #header>
        <th>Device</th>
        <th>Type</th>
        <th>Status</th>
        <th>Created</th>
        <th>Updated</th>
        <th>Actions</th>
      </template>
      <template #row="{ row }">
        <td>{{ row.deviceName }}</td>
        <td>{{ taskTypeWords(row.taskType) }}</td>
        <td><TaskStatusBadge :task="row" /></td>
        <td>{{ new Date(row.createdAt).toLocaleString() }}</td>
        <td>{{ new Date(row.updatedAt).toLocaleString() }}</td>
        <td>
          <router-link :to="`/provisioning/tasks/${row.id}`" class="link-button">View</router-link>
          <button v-if="row.status === 'running' || row.status === 'pending'" class="link-button text-red-600" @click="handleCancel(row.id)" style="margin-left:8px">Cancel</button>
        </td>
      </template>
    </DataTable>
  </main>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useProvisioningStore } from '@/stores/provisioning'
import DataTable from '@/components/DataTable.vue'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import { usePageError } from '@/composables/useNotice'
import TaskStatusBadge from '@/components/provisioning/TaskStatusBadge.vue'
import { taskTypeWords } from '@/api/provisioning'

const store = useProvisioningStore()
// The failure of a cancel, above the table. The store keeps no action failure (ginsys/shelly-manager#701).
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError()
// The filter is the page's own, so each visit starts with all set-ups, as many as the button on New devices says.
const statusFilter = ref('')
const load = () => store.fetchTasks({ status: statusFilter.value || undefined })

onMounted(load)

async function handleCancel(id: string) {
  if (!confirm('Cancel this task?')) return
  clearActionError()
  try {
    await store.cancelProvisioningTask(id)
  } catch (e) {
    setActionError(e, { action: 'Cancel task', resource: 'Provisioning task', resourceId: id })
  }
}
</script>

<style scoped>
.link-button { color: #2563eb; cursor: pointer; background: none; border: none; text-decoration: underline; }
.text-red-600 { color: #dc2626; }
.form-input { padding: 8px; border: 1px solid #d1d5db; border-radius: 4px; }
.secondary-button { padding: 8px 16px; background: #e5e7eb; border: none; border-radius: 6px; cursor: pointer; }
</style>
