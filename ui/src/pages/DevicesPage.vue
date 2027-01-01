<template>
  <div class="page" data-testid="devices-page">
    <div class="toolbar">
      <h1 class="title" data-testid="page-title">Devices</h1>
      <div class="spacer" />
      <button
        class="btn"
        :disabled="store.loading"
        title="Refresh the list (R)"
        aria-keyshortcuts="r"
        @click="handleRefresh"
        data-testid="refresh-btn"
      >
        {{ store.loading ? 'Refreshing...' : 'Refresh' }}
      </button>
      <ColumnToggle
        :columns="columnOptions"
        :visibleColumns="store.visibleColumns"
        @toggle="handleColumnToggle"
        @selectAll="handleSelectAllColumns"
        @selectNone="handleSelectNoneColumns"
      />
      <button
        class="btn"
        :disabled="store.selectedCount === 0"
        :title="bulkHint || undefined"
        :aria-describedby="bulkHint ? 'bulk-hint' : undefined"
        @click="openBulkDialog"
        data-testid="bulk-ops-btn"
      >
        {{ bulkButtonLabel }}
      </button>
      <!-- A greyed button gives no hover or focus, so the reason is visible text beside it. -->
      <span v-if="bulkHint" id="bulk-hint" class="small" data-testid="bulk-hint">{{ bulkHint }}</span>
      <button
        class="primary-button"
        :disabled="deviceSearch?.running"
        data-testid="search-devices-btn"
        @click="deviceSearch?.open()"
      >
        Search for devices
      </button>
      <button
        class="primary-button"
        :disabled="deviceSearch?.running"
        title="Read every device and compare it with the saved settings that were sent to it. Nothing is changed on a device."
        data-testid="check-devices-btn"
        @click="deviceSearch?.check()"
      >
        Check all devices
      </button>
      <button class="primary-button" @click="showCreateDialog = true" data-testid="add-device-btn">
        + Add Device
      </button>
      <input
        class="search"
        :value="store.search"
        type="text"
        placeholder="Search (name, host name, description, IP, MAC, type)"
        data-testid="device-search"
        @input="store.setSearch(($event.target as HTMLInputElement).value)"
      />
      <select
        :value="store.pageSize"
        class="select"
        data-testid="page-size-select"
        @change="store.setPageSize(Number(($event.target as HTMLSelectElement).value))"
      >
        <option :value="10">10</option>
        <option :value="25">25</option>
        <option :value="50">50</option>
        <option :value="100">100</option>
      </select>
    </div>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="devices-action-error"
      @dismiss="clearActionError"
    />

    <PasswordsToEnter ref="passwords" />

    <DeviceSearch ref="deviceSearch" @finished="store.fetchDevices()" />

    <!-- The same button element in both states, so a press keeps the focus on it. -->
    <div v-if="!store.error && counted.length > 0" class="unsent" data-testid="unsent-banner">
      <template v-for="c in counted" :key="c.filter">
        <span>{{ c.line }}</span>
        <button
          type="button"
          class="btn"
          :data-testid="c.testid"
          :aria-label="store.shownOnly === c.filter ? undefined : `${c.button}: ${c.words}`"
          @click="store.showOnly(store.shownOnly === c.filter ? null : c.filter)"
        >
          {{ c.button }}
        </button>
      </template>
      <span role="status" class="small" data-testid="unsent-state">{{ store.shownOnly ? 'Only these are shown.' : '' }}</span>
      <router-link v-if="store.notSentItems.length || store.driftedItems.length" to="/devices/differences" class="rowlink">Show which settings differ</router-link>
    </div>

    <p v-if="routerTrouble" class="router-trouble" data-testid="router-trouble">{{ routerTrouble }}</p>
    <p v-else-if="reservations.state === 'read'" class="small legend" data-testid="router-legend">
      <span class="mark" aria-hidden="true">✓</span> The router reserves this address, or holds this host name.
    </p>

    <div class="card" data-testid="device-list">
      <!-- A refresh keeps the rows on screen until the new answer lands; only a page with nothing yet says Loading. -->
      <div v-if="store.loading && store.items.length === 0" class="state" data-testid="loading-state">Loading...</div>

      <ErrorState
        v-else-if="store.error"
        title="Failed to Load Devices"
        :message="store.error"
        :retryable="true"
        @retry="handleRetry"
      />

      <EmptyState
        v-else-if="store.sortedItems.length === 0"
        title="No Devices Found"
        message="Search your network, or add a device by hand."
        icon="🔌"
      >
        <template #action>
          <button class="primary-button" :disabled="deviceSearch?.running" @click="deviceSearch?.open()">
            Search for devices
          </button>
          <button class="primary-button" @click="showCreateDialog = true">
            + Add Device
          </button>
        </template>
      </EmptyState>

      <table v-else class="table" :class="{ busy: store.loading }" :aria-busy="store.loading" data-testid="devices-table">
        <thead>
          <tr>
            <th v-if="store.visibleColumns.select" class="select-col">
              <input
                type="checkbox"
                :checked="allVisibleSelected"
                :indeterminate="someVisibleSelected && !allVisibleSelected"
                aria-label="Select all devices on this page"
                data-testid="select-all-devices"
                @change="handleToggleVisible"
              />
            </th>
            <!-- The click is on the cell only: a press on the button, by key or pointer, reaches it. -->
            <template v-for="c in sortableColumns" :key="c.key">
              <th
                v-if="store.visibleColumns[c.key]"
                :data-column="c.key"
                :aria-sort="ariaSort(c.key)"
                @click="store.toggleSort(c.key)"
              >
                <button type="button" class="sort-button">{{ c.label }}</button>
                <span v-if="store.sort?.field === c.key" class="sort" aria-hidden="true">{{ store.sort.dir === 'asc' ? '▲' : '▼' }}</span>
              </th>
            </template>
            <th v-if="store.visibleColumns.firmware">Firmware</th>
            <th v-if="store.visibleColumns.actions">Actions</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="{ d, router } in rows" :key="d.id" data-testid="device-row">
            <td v-if="store.visibleColumns.select" class="select-col">
              <input
                type="checkbox"
                :checked="store.isSelected(d.id)"
                :aria-label="`Select ${d.name || d.ip}`"
                data-testid="select-device"
                @change="store.toggleSelect(d)"
              />
            </td>
            <td v-if="store.visibleColumns.name">
              <router-link :to="`/devices/${d.id}`" class="rowlink" data-testid="device-link">{{ d.name || '-' }}</router-link>
            </td>
            <td v-if="store.visibleColumns.hostname" data-testid="device-hostname">
              <span class="value">{{ d.hostname || '-' }}</span>
              <span v-if="router.hostname.mark" class="mark" role="img" :aria-label="HOLDS" :title="HOLDS">✓</span>
              <div v-if="router.hostname.line" class="reserved">{{ router.hostname.line }}</div>
            </td>
            <td v-if="store.visibleColumns.ip" class="nowrap" data-testid="device-ip">
              <span class="value">{{ d.ip || 'Not known' }}</span>
              <span v-if="router.ip.mark" class="mark" role="img" :aria-label="RESERVES" :title="RESERVES">✓</span>
              <div v-if="router.ip.line" class="reserved">{{ router.ip.line }}</div>
            </td>
            <td v-if="store.visibleColumns.mac" class="mono nowrap">{{ d.mac }}</td>
            <td v-if="store.visibleColumns.type" class="nowrap">{{ d.type }}</td>
            <td v-if="store.visibleColumns.status">
              <span :class="['chip', shownDeviceStatus(d).cssClass]" :title="shownDeviceStatus(d).title" data-testid="device-status">{{ shownDeviceStatus(d).label }}</span>
            </td>
            <td v-if="store.visibleColumns.settings" data-testid="device-settings">
              <!-- The words of a drifted device, and of every row of a filtered view, lead to the Settings tab. -->
              <router-link
                v-if="store.shownOnly || settingsKind(d) === 'drifted'"
                :to="`/devices/${d.id}/settings`"
                class="rowlink"
                :title="settingsWords(d).title"
              >{{ settingsWords(d).text }}</router-link>
              <span v-else :title="settingsWords(d).title">{{ settingsWords(d).text }}</span>
            </td>
            <td v-if="store.visibleColumns.last_seen">{{ formatDate(d.last_seen) }}</td>
            <td v-if="store.visibleColumns.firmware" class="mono small">{{ d.firmware || '-' }}</td>
            <td v-if="store.visibleColumns.actions">
              <div class="actions">
                <button class="action-btn" :disabled="d.ip === ''" @click="handleControl(d.id, 'on')" :title="d.ip === '' ? NO_ADDRESS : 'Turn On'">ON</button>
                <button class="action-btn" :disabled="d.ip === ''" @click="handleControl(d.id, 'off')" :title="d.ip === '' ? NO_ADDRESS : 'Turn Off'">OFF</button>
                <button class="action-btn" @click="handleRename(d)" title="Rename">✏️</button>
                <button class="action-btn danger" @click="handleDelete(d.id)" title="Delete">🗑️</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="pagination" data-testid="pagination">
      <button class="btn" :disabled="store.page <= 1" @click="store.prevPage()" data-testid="prev-page">Prev</button>
      <span>Page {{ store.page }} / {{ store.totalPages }}</span>
      <button class="btn" :disabled="!store.hasNext" @click="store.nextPage()" data-testid="next-page">Next</button>
    </div>

    <!-- Add and Rename Dialogs -->
    <div v-if="showCreateDialog || renamedDevice" class="modal-overlay" @click.self="closeDialogs">
      <div class="dialog-card">
        <h2>{{ renamedDevice ? 'Rename Device' : 'Add New Device' }}</h2>
        <!-- Keyed by device: the form takes its name once, and another row can be picked by keyboard. -->
        <DeviceRenameForm
          v-if="renamedDevice"
          :key="renamedDevice.id"
          ref="deviceFormRef"
          :name="renamedDevice.name || ''"
          @submit="handleRenameSubmit"
          @cancel="closeDialogs"
        />
        <DeviceForm v-else ref="deviceFormRef" @submit="handleAddSubmit" @cancel="closeDialogs" />
      </div>
    </div>

    <BulkOperationsDialog
      :isOpen="showBulkDialog"
      :selectedDevices="store.selectedDevices"
      :checking="store.checkingSelection"
      :removedCount="store.removedFromSelection"
      @close="showBulkDialog = false"
      @complete="store.fetchDevices(); passwords?.read()"
      @remove="store.deselect([$event])"
      @check="deviceSearch?.check($event)"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { createDevice, updateDevice, deleteDevice, controlDevice, isAbortError } from '../api/devices'
import type { Device } from '../api/types'
import { useDevicesStore } from '../stores/devices'
import DeviceForm from '../components/devices/DeviceForm.vue'
import DeviceRenameForm from '../components/devices/DeviceRenameForm.vue'
import DeviceSearch from '../components/devices/DeviceSearch.vue'
import PasswordsToEnter from '../components/devices/PasswordsToEnter.vue'
import ErrorState from '../components/shared/ErrorState.vue'
import ErrorDisplay from '../components/shared/ErrorDisplay.vue'
import EmptyState from '../components/shared/EmptyState.vue'
import ColumnToggle from '../components/shared/ColumnToggle.vue'
import BulkOperationsDialog from '../components/bulk/BulkOperationsDialog.vue'
import { usePageError } from '../composables/useNotice'
import { reservationCells, reservationLines, useReservations } from '../composables/useReservations'
import { NO_ADDRESS, shownDeviceStatus } from '../utils/deviceStatus'
import { settingsKind, settingsWords } from '../utils/settingsSent'

const store = useDevicesStore()
const deviceSearch = ref<InstanceType<typeof DeviceSearch> | null>(null)
const passwords = ref<InstanceType<typeof PasswordsToEnter> | null>(null)
// A failed delete or control command. The list load keeps its own ErrorState above.
const showBulkDialog = ref(false)
const showCreateDialog = ref(false)
const renamedDevice = ref<Device | null>(null)
// A failure shows in the app notice when the page was left, or when a dialog covers the panel.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError(
  () => showCreateDialog.value || !!renamedDevice.value || showBulkDialog.value || !!deviceSearch.value?.dialog
)
// The form of the open dialog, add or rename: both take a failed save.
const deviceFormRef = ref<{ setError: (msg: string) => void } | null>(null)

// Column configuration
const columnOptions = [
  { key: 'select', label: 'Select' },
  { key: 'name', label: 'Name' },
  { key: 'hostname', label: 'Host name' },
  { key: 'ip', label: 'IP Address' },
  { key: 'mac', label: 'MAC Address' },
  { key: 'type', label: 'Type' },
  { key: 'status', label: 'Status' },
  { key: 'settings', label: 'Saved settings' },
  { key: 'last_seen', label: 'Last Seen' },
  { key: 'firmware', label: 'Firmware' },
  { key: 'actions', label: 'Actions' }
]

// What the router reserves is read once after each load of the list. The cells mark it.
const { reservations, loadReservations } = useReservations()
watch(() => store.items, () => void loadReservations())
const rows = computed(() => store.pageItems.map((d) => ({ d, router: reservationCells(reservations.value, d) })))
// A router that could not be read is said once, above the list, and not in every row.
const routerTrouble = computed(() =>
  ['no_answer', 'failed', 'unknown'].includes(reservations.value.state) ? reservationLines(reservations.value, 0)[0] : '')
const RESERVES = 'The router reserves this address'
const HOLDS = 'The router holds this host name'

const sortableColumns = [
  { key: 'name', label: 'Name' },
  { key: 'hostname', label: 'Host name' },
  { key: 'ip', label: 'IP' },
  { key: 'mac', label: 'MAC' },
  { key: 'type', label: 'Type' },
  { key: 'status', label: 'Status' },
  { key: 'settings', label: 'Saved settings' },
  { key: 'last_seen', label: 'Last Seen' }
] as const

function ariaSort(key: string) {
  if (store.sort?.field !== key) return undefined
  return store.sort.dir === 'asc' ? 'ascending' : 'descending'
}

// The line above the table: what waits for a send, what differs and what the last check could not
// read, each with its filter.
const counted = computed(() =>
  (
    [
      { filter: 'not-sent', testid: 'unsent-toggle', words: 'not sent yet', count: store.notSentItems.length },
      { filter: 'drifted', testid: 'drifted-toggle', words: 'drifted', count: store.driftedItems.length },
      { filter: 'check-failed', testid: 'failed-toggle', words: 'could not be checked', count: store.checkFailedItems.length }
    ] as const
  )
    .filter((c) => c.count > 0)
    .map((c) => ({
      ...c,
      line: `${c.count} ${c.words}`,
      button: store.shownOnly === c.filter ? 'Show all devices' : c.count === 1 ? 'Show only this one' : 'Show only these'
    }))
)

// The button and the R key share this: a load that is already running is not started twice.
function handleRefresh() {
  if (store.loading) return
  store.fetchDevices()
  // The line about the last search or check goes with the list it stands above.
  void deviceSearch.value?.read()
  void passwords.value?.read()
}

function isTypingTarget(target: EventTarget | null) {
  const el = target as HTMLElement | null
  if (!el || !el.tagName) return false
  return ['INPUT', 'SELECT', 'TEXTAREA'].includes(el.tagName) || el.isContentEditable
}

// R refreshes, unless the key is for something else: a modifier, a held key, a field being
// typed in, or a dialog of this page.
function handleRefreshKey(event: KeyboardEvent) {
  if (event.key.toLowerCase() !== 'r') return
  if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return
  if (event.repeat || event.defaultPrevented) return
  if (isTypingTarget(event.target)) return
  if (showCreateDialog.value || renamedDevice.value || showBulkDialog.value) return
  handleRefresh()
}

onMounted(() => {
  store.loadPreferences()
  store.fetchDevices()
  window.addEventListener('keydown', handleRefreshKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleRefreshKey)
})

// The dialog is the one place the selection is sent, so it is checked against the server here: a
// device deleted elsewhere is dropped before an operation can be started on it.
function openBulkDialog() {
  showBulkDialog.value = true
  void store.checkSelection()
}

// Selection covers the devices ticked so far, also those on other pages. The header checkbox
// acts on the rows shown, never on the whole fleet.
const bulkButtonLabel = computed(() =>
  store.selectedCount > 0 ? `Bulk Operations (${store.selectedCount})` : 'Bulk Operations'
)
// Why the bulk button is greyed (ginsys/shelly-manager#750). The Select column can be hidden from
// the column picker, and the browser remembers that, so the reason names it.
const bulkHint = computed(() => {
  if (store.selectedCount > 0) return ''
  if (!store.visibleColumns.select) {
    return 'The Select column is hidden, so no device can be picked. Show it from Columns.'
  }
  return 'Tick one or more devices to enable bulk operations.'
})
const allVisibleSelected = computed(
  () => store.pageItems.length > 0 && store.pageItems.every((d) => store.isSelected(d.id))
)
const someVisibleSelected = computed(() => store.pageItems.some((d) => store.isSelected(d.id)))

function handleToggleVisible(event: Event) {
  if ((event.target as HTMLInputElement).checked) {
    store.selectAll(store.pageItems)
  } else {
    store.deselect(store.pageItems.map((d) => d.id))
  }
}

function formatDate(iso?: string) {
  if (!iso) return '-'
  try { return new Date(iso).toLocaleString() } catch { return iso }
}

function handleRetry() {
  store.clearError()
  store.fetchDevices()
}

function handleColumnToggle(columnKey: string) {
  store.toggleColumn(columnKey as any)
}

function handleSelectAllColumns() {
  Object.keys(store.visibleColumns).forEach(key => {
    if (!store.visibleColumns[key as keyof typeof store.visibleColumns]) {
      store.toggleColumn(key as any)
    }
  })
}

function handleSelectNoneColumns() {
  Object.keys(store.visibleColumns).forEach(key => {
    if (store.visibleColumns[key as keyof typeof store.visibleColumns]) {
      store.toggleColumn(key as any)
    }
  })
}

function closeDialogs() {
  showCreateDialog.value = false
  renamedDevice.value = null
}

function handleRename(device: Device) {
  renamedDevice.value = device
}

async function saveDevice(save: () => Promise<unknown>) {
  // The form that sends: a dialog closed and opened again meanwhile holds another one.
  const form = deviceFormRef.value
  try {
    await save()
    if (deviceFormRef.value === form) closeDialogs()
    // The list of passwords to enter again names devices too.
    void passwords.value?.read()
    await store.fetchDevices()
  } catch (e: any) {
    // The dialog shows its own failure. With that dialog gone (cancelled, replaced, or the page
    // left) the failure goes to the page panel, or to the notice where the panel cannot be seen.
    if (form && deviceFormRef.value === form) {
      form.setError(e?.message || 'Operation failed')
    } else {
      setActionError(e, { action: 'Save device', resource: 'Device' })
    }
  }
}

function handleAddSubmit(data: Partial<Device>) {
  return saveDevice(() => createDevice(data))
}

async function handleRenameSubmit(name: string) {
  const device = renamedDevice.value
  if (device) await saveDevice(() => updateDevice(device.id, { name, updated_at: device.updated_at }))
}

async function handleDelete(id: number) {
  if (!confirm('Are you sure you want to delete this device?')) return
  clearActionError()
  try {
    await deleteDevice(id)
    store.deselect([id])
    void passwords.value?.read()
    await store.fetchDevices()
  } catch (e: any) {
    if (isAbortError(e)) return
    setActionError(e, { action: 'Delete device', resource: 'Device', resourceId: id })
  }
}

async function handleControl(id: number, action: string) {
  clearActionError()
  try {
    await controlDevice(id, { action: action as any })
    // Optionally refresh device status
    setTimeout(() => store.fetchDevices(), 500)
  } catch (e: any) {
    setActionError(e, { action: 'Control device', resource: 'Device', resourceId: id })
  }
}

</script>

<style scoped>
.page { display: flex; flex-direction: column; gap: 12px; }
.toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.title { font-size: 20px; margin: 0; }
.spacer { flex: 1; }
.search { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 6px; min-width: min(360px, 100%); }
.mark { color: #15803d; }
.table .mark { margin-left: 4px; }
.reserved { color: #b45309; font-size: 12px; }
.legend { margin: 0; }
.select { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 6px; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; overflow-x: auto; }
.nowrap { white-space: nowrap; }
.state { padding: 16px; text-align: center; color: #64748b; }
.state.error { color: #b91c1c; }
.router-trouble { margin: 0 0 8px; color: #b91c1c; }
.table { width: 100%; border-collapse: collapse; }
.table.busy { opacity: 0.6; }
.table th, .table td { text-align: left; padding: 10px 12px; border-bottom: 1px solid #f1f5f9; }
.table th { background: #f8fafc; cursor: pointer; user-select: none; white-space: nowrap; }
.table th.select-col, .table td.select-col { width: 32px; cursor: default; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; }
.small { font-size: 12px; color: #475569; }
.chip { padding: 2px 8px; border-radius: 999px; font-size: 12px; background: #e2e8f0; color: #334155; }
.chip.online { background: #dcfce7; color: #065f46; }
.chip.offline { background: #fee2e2; color: #991b1b; }
.chip.stale { background: #fef3c7; color: #92400e; }
.sort { margin-left: 4px; font-size: 12px; color: #64748b; }
.sort-button { padding: 0; border: 0; background: none; font: inherit; color: inherit; cursor: pointer; }
.unsent { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.pagination { display: flex; align-items: center; gap: 8px; justify-content: center; padding: 8px; color: #334155; }
.btn { padding: 6px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.rowlink { color: #2563eb; text-decoration: none; }
.rowlink:hover { text-decoration: underline; }
.primary-button { padding: 8px 16px; background: #2563eb; color: white; border: none; border-radius: 6px; cursor: pointer; font-weight: 500; white-space: nowrap; }
.primary-button:disabled { opacity: 0.5; cursor: not-allowed; }
.actions { display: flex; gap: 4px; }
.action-btn { padding: 4px 8px; font-size: 12px; background: #e5e7eb; border: none; border-radius: 4px; cursor: pointer; }
.action-btn.danger { background: #fee2e2; color: #991b1b; }
.action-btn:hover { opacity: 0.8; }
.action-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.modal-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0,0,0,0.5); display: flex; align-items: center; justify-content: center; z-index: 1000; }
/* Not `.modal`: a scoped rule reaches the root element of a child component, and the bulk dialog's backdrop is `.modal`. */
.dialog-card { background: white; padding: 24px; border-radius: 8px; max-width: 600px; width: 90%; max-height: 90vh; overflow-y: auto; }
.dialog-card h2 { margin-top: 0; }
</style>
