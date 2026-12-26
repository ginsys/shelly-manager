<template>
  <div class="page">
    <div class="toolbar" data-testid="device-head">
      <router-link class="btn" to="/">← Devices</router-link>
      <h1 class="title">{{ d.name || 'Device' }}</h1>
      <span v-if="d.type" class="model">{{ d.type }}</span>
      <template v-if="d.id">
        <span :class="['chip', shown.cssClass]" :title="shown.title" data-testid="device-status">{{ shown.label }}</span>
        <span class="chip" :class="{ stale: drift?.hasDrift }" data-testid="head-difference">{{ difference }}</span>
      </template>
      <div class="spacer" />
      <span v-if="live" class="live" data-testid="head-live">{{ live }}</span>
      <button class="control-btn on" @click="handleControl('on')" title="Turn On">On</button>
      <button class="control-btn off" @click="handleControl('off')" title="Turn Off">Off</button>
      <button class="control-btn" @click="handleControl('reboot')" title="Restart">Restart</button>
    </div>

    <!-- The tabs are links: the tab is part of the address, and the link to the shown one says so. -->
    <nav class="tabs" aria-label="Device">
      <router-link :to="`/devices/${route.params.id}`">Overview</router-link>
      <router-link :to="`/devices/${route.params.id}/settings`">
        Settings <span v-if="differences" class="count">{{ differences }}</span>
      </router-link>
      <router-link :to="`/devices/${route.params.id}/history`">History</router-link>
    </nav>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="device-action-error"
      @dismiss="clearActionError"
    />

    <!-- Overview and Settings stay once shown, so that what is typed in them outlives a change of tab. History
         is made anew each time, so it is fresh. -->
    <div v-show="tab === 'overview'" class="tab" data-testid="tab-overview">
    <div class="tab-actions">
      <button class="btn" :disabled="!d.id" @click="openRenameDialog" title="Rename Device">✏️ Rename</button>
      <button class="btn" @click="refreshAll">Refresh</button>
    </div>

    <div class="card" v-if="loading">
      <div class="state">Loading...</div>
    </div>
    <div class="card" v-else-if="error">
      <div class="state error">{{ error }}</div>
    </div>

    <template v-else>
      <!-- Device Info -->
      <div class="card details">
        <div class="row"><div class="k">Name</div><div class="v">{{ d.name || '-' }}</div></div>
        <div class="row"><div class="k">Type</div><div class="v">{{ d.type || '-' }}</div></div>
        <div class="row"><div class="k">IP</div><div class="v">{{ d.ip || '-' }}</div></div>
        <div class="row"><div class="k">MAC</div><div class="v mono">{{ d.mac }}</div></div>
        <div class="row"><div class="k">Last Seen</div><div class="v">{{ formatDate(lastSeen) }}</div></div>
        <div class="row"><div class="k">Firmware</div><div class="v mono small">{{ d.firmware || '-' }}</div></div>
        <div class="row"><div class="k">Created</div><div class="v">{{ formatDate(d.created_at) }}</div></div>
        <div class="row"><div class="k">Updated</div><div class="v">{{ formatDate(d.updated_at) }}</div></div>
      </div>

      <!-- Device Status -->
      <div class="card" v-if="statusRead.state === 'pending'" data-testid="status-pending">
        <h2 class="section-title">Device Status</h2>
        <div class="status-text">Reading from the device...</div>
      </div>
      <div class="card" v-else-if="statusRead.state === 'failed'" data-testid="status-failed">
        <h2 class="section-title">Device Status</h2>
        <div class="state error">{{ statusRead.message }}</div>
      </div>
      <div class="card" v-else-if="status">
        <h2 class="section-title">Device Status</h2>
        <div class="status-grid">
          <div class="status-item">
            <div class="status-label">Online</div>
            <div :class="['status-value', status.online ? 'online' : 'offline']">
              {{ status.online ? 'Yes' : 'No' }}
            </div>
          </div>
          <div class="status-item" v-if="status.uptime !== undefined">
            <div class="status-label">Uptime</div>
            <div class="status-value">{{ formatUptime(status.uptime) }}</div>
          </div>
          <div class="status-item" v-if="status.temperature !== undefined">
            <div class="status-label">Temperature</div>
            <div class="status-value">{{ status.temperature }}°C</div>
          </div>
          <div class="status-item" v-if="status.wifi">
            <div class="status-label">WiFi</div>
            <div class="status-value">{{ status.wifi.ssid }} ({{ status.wifi.rssi }} dBm)</div>
          </div>
          <div class="status-item" v-if="status.cloud">
            <div class="status-label">Cloud</div>
            <div class="status-value">{{ status.cloud.connected ? 'Connected' : 'Disconnected' }}</div>
          </div>
          <div class="status-item" v-if="status.mqtt">
            <div class="status-label">MQTT</div>
            <div class="status-value">{{ status.mqtt.connected ? 'Connected' : 'Disconnected' }}</div>
          </div>
        </div>
      </div>

      <!-- Energy Metrics. A device without a meter fails this read as a matter of course, so only
           "the device did not answer" is shown here (the status card says the same, once). -->
      <div class="card" v-if="energyRead.state === 'failed' && energyRead.message" data-testid="energy-failed">
        <h2 class="section-title">Energy Metrics</h2>
        <div class="state error">{{ energyRead.message }}</div>
      </div>
      <div class="card" v-else-if="energy && hasEnergyData">
        <h2 class="section-title">Energy Metrics</h2>
        <div class="energy-grid">
          <div class="energy-item" v-if="energy.power !== undefined">
            <div class="energy-label">Power</div>
            <div class="energy-value">{{ energy.power.toFixed(1) }} W</div>
          </div>
          <div class="energy-item" v-if="energy.voltage !== undefined">
            <div class="energy-label">Voltage</div>
            <div class="energy-value">{{ energy.voltage.toFixed(1) }} V</div>
          </div>
          <div class="energy-item" v-if="energy.current !== undefined">
            <div class="energy-label">Current</div>
            <div class="energy-value">{{ energy.current.toFixed(2) }} A</div>
          </div>
          <div class="energy-item" v-if="energy.total !== undefined">
            <div class="energy-label">Total Consumed</div>
            <div class="energy-value">{{ energy.total.toFixed(2) }} kWh</div>
          </div>
          <div class="energy-item" v-if="energy.total_returned !== undefined">
            <div class="energy-label">Total Returned</div>
            <div class="energy-value">{{ energy.total_returned.toFixed(2) }} kWh</div>
          </div>
        </div>
      </div>

      <!-- Configuration Summary -->
      <div class="card">
        <h2 class="section-title">Configuration</h2>
        <div class="config-summary">
          <div class="config-status">
            <div class="status-label">Drift Status</div>
            <div v-if="driftLoading" class="status-text">Checking...</div>
            <div v-else-if="driftFailure" class="status-text" data-testid="drift-failed">
              Could not check drift: {{ driftFailure }}
            </div>
            <div v-else-if="drift?.noDesiredConfig" class="status-text" data-testid="drift-no-desired">
              No desired configuration yet: add a template or overrides
            </div>
            <div v-else-if="drift">
              <span :class="['drift-badge', drift.hasDrift ? 'has-drift' : 'no-drift']">
                {{ drift.hasDrift ? '⚠️ Configuration Drift Detected' : '✓ No Drift' }}
              </span>
              <div v-if="drift.hasDrift && drift.driftFields" class="drift-fields">
                Changed fields: {{ drift.driftFields.join(', ') }}
              </div>
            </div>
            <div v-else class="status-text">-</div>
          </div>
          <div class="config-actions">
            <button
              type="button"
              class="btn-secondary"
              :disabled="!d.id || deviceBusy(d.id)"
              data-testid="read-settings"
              @click="readSettings"
            >Read settings from device</button>
          </div>
          <div role="status" class="read-result">
            <div
              v-if="settingsRead"
              :class="['status-text', { 'read-failed': settingsRead.failed }]"
              data-testid="read-settings-result"
            >{{ settingsRead.text }}</div>
          </div>
        </div>
      </div>

      <!-- Device Capabilities -->
      <div class="card" v-if="capabilities.length > 0" data-testid="capabilities-card">
        <h2 class="section-title">Capabilities</h2>
        <div class="capabilities-grid">
          <div v-for="cap in capabilities" :key="cap.name" class="capability-item">
            <span class="capability-icon">{{ cap.icon }}</span>
            <span class="capability-name">{{ cap.name }}</span>
          </div>
        </div>
      </div>
    </template>

    <!-- Outside the loading conditional on purpose: Refresh sets loading, and a card inside it would
         be unmounted and lose what the user has typed. Keyed by device: a draft typed for one
         device must never be saved to another when the page shows a different device. -->
    <DeviceLoginCard v-if="d.id && !error" :key="d.id" :device-id="d.id" :settings="d.settings" @saved="fetchDevice" />
    </div>

    <DeviceSettingsTab
      v-if="settingsOpened"
      v-show="tab === 'settings'"
      ref="settingsTab"
      :key="String(route.params.id)"
      :shown="tab === 'settings'"
      @changed="settingsChanged"
      @editing="editing = $event"
    />
    <DeviceHistoryTab
      v-if="tab === 'history'"
      :key="String(route.params.id)"
      :device-id="String(route.params.id)"
      :editing="editing"
      :ended-late="rolledBackLate"
      @changed="rolledBack"
    />

    <!-- Rename Device Dialog -->
    <div v-if="showRenameDialog" class="modal-overlay" @click.self="showRenameDialog = false">
      <div class="modal-dialog">
        <div class="modal-header">
          <h3>Rename Device</h3>
          <button class="modal-close" @click="showRenameDialog = false">✕</button>
        </div>
        <div class="modal-body">
          <ErrorDisplay
            :error="saveError"
            :show-retry="false"
            data-testid="device-save-error"
            @dismiss="clearSaveError"
          />
          <DeviceRenameForm
            ref="renameFormRef"
            :name="editedDevice?.name || ''"
            @submit="handleRenameSubmit"
            @cancel="showRenameDialog = false"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice, updateDevice, isAbortError } from '../api/devices'
import { detectConfigDrift } from '../api/deviceConfig'
import { getDeviceCapabilities } from '../api/typedConfig'
import DeviceRenameForm from '../components/devices/DeviceRenameForm.vue'
import DeviceLoginCard from '../components/devices/DeviceLoginCard.vue'
import { deviceBusy, forgetSettingsRead, readSettingsOf, settingsReadOf } from '../components/devices/settingsReads'
import ErrorDisplay from '../components/shared/ErrorDisplay.vue'
import DeviceHistoryTab from './DeviceHistoryTab.vue'
import DeviceSettingsTab from './DeviceSettingsTab.vue'
import { useDeviceConfigNewStore } from '../stores/deviceConfigNew'
import { usePageError } from '../composables/useNotice'
import { shownDeviceStatus } from '../utils/deviceStatus'
import { describeReadFailure } from '../utils/readFailure'
import type { Device } from '../api/types'
import type { DeviceStatus, DeviceEnergy } from '../api/devices'
import type { ConfigDrift } from '../api/deviceConfig'

const route = useRoute()
const loading = ref(false)
const error = ref<string | null>(null)
const d = ref<Device>({
  id: 0, ip: '', mac: '', type: '', name: '', firmware: '', status: '', last_seen: ''
})
const status = ref<DeviceStatus | null>(null)
const energy = ref<DeviceEnergy | null>(null)
// A live read asks the device and may take as long as the server waits for it. Its card shows
// "pending" until the first answer and the failure text if it failed; a later refresh keeps the
// last answer on screen while it runs.
type ReadState = { state: 'pending' | 'done' | 'failed'; message?: string }
const statusRead = ref<ReadState>({ state: 'pending' })
const energyRead = ref<ReadState>({ state: 'pending' })
// A successful live status read makes the server record the device as seen now. The stored device
// is read once, so the page keeps that instant here and shows it over an older stored value.
const liveSeenAt = ref<string | null>(null)
const lastSeen = computed(() => liveSeenAt.value ?? d.value.last_seen)
const shown = computed(() => shownDeviceStatus({ ...d.value, last_seen: lastSeen.value }))
const drift = ref<ConfigDrift | null>(null)
const driftLoading = ref(false)
const driftFailure = ref<string | null>(null)
const showRenameDialog = ref(false)
const renameFormRef = ref<InstanceType<typeof DeviceRenameForm> | null>(null)
// A failed control command shows under the toolbar. A failed save shows inside the rename dialog,
// which is open and covers the page when it happens.
// A failure after the page was left goes to the app notice, and so does one for the page panel while
// the dialog covers it: the refusal of a save whose dialog was replaced by a new one.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError(
  () => showRenameDialog.value
)
const { error: saveError, setError: setSaveError, clearError: clearSaveError } = usePageError()
const abortController = new AbortController()
let refreshInterval: ReturnType<typeof setInterval> | null = null

const hasEnergyData = computed(() => {
  if (!energy.value) return false
  return energy.value.power !== undefined ||
         energy.value.voltage !== undefined ||
         energy.value.current !== undefined ||
         energy.value.total !== undefined ||
         energy.value.total_returned !== undefined
})

// How the names GET /devices/{id}/capabilities returns are shown. A name the page does not know
// is shown as it came, so a capability the server adds is never hidden.
const capabilityLabels: Record<string, { name: string; icon: string }> = {
  wifi: { name: 'WiFi', icon: '📶' },
  mqtt: { name: 'MQTT', icon: '📡' },
  cloud: { name: 'Cloud', icon: '☁️' },
  auth: { name: 'Login', icon: '🔐' },
  relay: { name: 'Relay Control', icon: '🔌' },
  dimming: { name: 'Dimmer', icon: '💡' },
  roller: { name: 'Roller/Shutter', icon: '🪟' },
  power_metering: { name: 'Power Metering', icon: '⚡' },
  rgbw: { name: 'RGB/RGBW', icon: '🌈' },
  temperature: { name: 'Temperature Sensor', icon: '🌡️' },
  humidity: { name: 'Humidity Sensor', icon: '💧' },
  input: { name: 'Inputs', icon: '🔘' },
  ble: { name: 'Bluetooth', icon: '🔷' },
  ethernet: { name: 'Ethernet', icon: '🔌' },
}

const capabilityNames = ref<string[]>([])

const capabilities = computed(() =>
  capabilityNames.value.map(key => capabilityLabels[key] ?? { name: key, icon: '•' })
)

function formatDate(iso?: string) {
  if (!iso) return '-'
  try { return new Date(iso).toLocaleString() } catch { return iso }
}

function formatUptime(seconds: number): string {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)

  if (days > 0) return `${days}d ${hours}h`
  if (hours > 0) return `${hours}h ${mins}m`
  return `${mins}m`
}

// Only the newest read may replace the device: an older response that arrives late would
// put back settings from before a save, and the login card would show the old login.
let deviceReadSeq = 0

async function fetchDevice() {
  const seq = ++deviceReadSeq
  try {
    const id = route.params.id as string
    const fetched = await getDevice(id, abortController.signal)
    if (seq !== deviceReadSeq) return
    d.value = fetched
  } catch (e: any) {
    if (isAbortError(e)) return
    console.error('Failed to load device:', e)
  }
}

// Only the newest drift check may change the card, whether it succeeds, fails or is still running.
let driftReadSeq = 0

async function fetchDrift() {
  const seq = ++driftReadSeq
  driftLoading.value = true
  try {
    const id = route.params.id as string
    const fetched = await detectConfigDrift(id, abortController.signal)
    if (seq !== driftReadSeq) return
    drift.value = fetched
    driftFailure.value = null
  } catch (e: any) {
    if (isAbortError(e) || seq !== driftReadSeq) return
    console.warn('Failed to check drift:', e)
    const message = await describeReadFailure(e, 'the drift check')
    if (seq !== driftReadSeq) return
    drift.value = null
    driftFailure.value = message
  } finally {
    if (seq === driftReadSeq) driftLoading.value = false
  }
}

const settingsRead = computed(() => settingsReadOf(d.value.id))
// The result of a read that ended on an earlier visit is not shown again.
const openedId = route.params.id as string
if (!settingsReadOf(openedId)?.busy) forgetSettingsRead(openedId)

const tab = computed(() => (route.params.tab as string) || 'overview')
// The store of the two tabs is shared by every page of the app: a new page starts it empty, so that no tab
// shows what another device's page left there.
const configStore = useDeviceConfigNewStore()
configStore.reset()
// Whether the overrides editor is open on the Settings tab: History offers no rollback then.
const editing = ref(false)
// Opening the Settings tab reads the device, once for this page. The tab does not wait for it.
const settingsOpened = ref(false)
watch(tab, (now) => {
  if (now !== 'settings' || settingsOpened.value) return
  settingsOpened.value = true
  if (!deviceBusy(openedId)) void readSettingsOf(openedId)
}, { immediate: true })

const differences = computed(() => (drift.value?.hasDrift ? drift.value.driftFields?.length : 0) || 0)
const difference = computed(() => {
  if (driftLoading.value) return 'Checking for differences...'
  if (driftFailure.value || !drift.value) return 'Difference not known'
  if (drift.value.noDesiredConfig) return 'Nothing set here yet'
  if (!drift.value.hasDrift) return 'No difference found'
  if (!differences.value) return 'Settings differ'
  return differences.value === 1 ? '1 setting differs' : `${differences.value} settings differ`
})
const live = computed(() => {
  // The relay On and Off switch is number 0; the list comes in no fixed order.
  const output = status.value?.switches?.find((s) => s.id === 0)?.output
  const parts = output === undefined ? [] : [`Switch is ${output ? 'on' : 'off'}`]
  if (energy.value?.power !== undefined) parts.push(`${energy.value.power.toFixed(1)} W`)
  return parts.join(' · ')
})

// A save, a template change, an apply or a rollback: what is desired or what the device has may differ now.
function settingsChanged() {
  void fetchDrift()
  void fetchDevice()
}

const settingsTab = ref<InstanceType<typeof DeviceSettingsTab> | null>(null)
function rolledBack() {
  settingsChanged()
  void settingsTab.value?.reloadReading()
}
// A rollback that ends after the History tab was left: the page reads again for the tabs that stay.
function rolledBackLate(): boolean {
  if (abortController.signal.aborted) return false
  rolledBack()
  void configStore.refresh(openedId).catch((e) => console.error('Refresh failed:', e))
  return true
}
// The read may have saved a login, also when it failed, and the Device Login card shows it. So the device
// is read again when its read ends, whichever visit started it. The address names the device here, because
// a page that was just opened may not have its record yet.
// It waits for the page's own first read: a newer read would drop that one's answer, and the page would
// stop loading with no record. A Refresh pressed in the meantime reads the newer record itself.
let storedRead: Promise<void> = Promise.resolve()
watch(() => !!settingsReadOf(route.params.id as string)?.busy, (busy) => {
  if (busy) return
  const waited = storedRead
  waited.then(() => {
    if (waited === storedRead && !abortController.signal.aborted) fetchDevice()
  })
})

function readSettings() {
  if (!deviceBusy(d.value.id)) void readSettingsOf(d.value.id)
}

// As with the device read, only the newest status or energy read may change its card: a slow
// answer must not put back a value a newer read has replaced.
let statusReadSeq = 0
let energyReadSeq = 0
// The newest read that has ended, so the periodic refresh can tell a read is still running. It
// must not start another then: the new read would supersede the running one, and a device that
// never answers would never be shown as failed.
let statusSettledSeq = 0
let energySettledSeq = 0

async function fetchStatus() {
  const seq = ++statusReadSeq
  if (statusRead.value.state !== 'done') statusRead.value = { state: 'pending' }
  try {
    const id = route.params.id as string
    const fetched = await getDeviceStatus(id, abortController.signal)
    if (seq !== statusReadSeq) return
    status.value = fetched
    liveSeenAt.value = new Date().toISOString()
    statusRead.value = { state: 'done' }
  } catch (e: any) {
    if (isAbortError(e) || seq !== statusReadSeq) return
    console.warn('Failed to load status:', e)
    const message = await describeReadFailure(e, 'the device status')
    if (seq !== statusReadSeq) return
    // The last answer is dropped: "Online: Yes" next to a failed read would be the old lie.
    status.value = null
    statusRead.value = { state: 'failed', message }
  } finally {
    statusSettledSeq = Math.max(statusSettledSeq, seq)
  }
}

// Same rule as the device read: only the newest capabilities read may change the card, so a late
// answer for another device neither replaces the list nor clears it.
let capabilitiesReadSeq = 0

async function fetchCapabilities() {
  const seq = ++capabilitiesReadSeq
  try {
    const id = route.params.id as string
    const fetched = await getDeviceCapabilities(id, abortController.signal)
    if (seq !== capabilitiesReadSeq) return
    capabilityNames.value = fetched.capabilities
  } catch (e: any) {
    if (isAbortError(e) || seq !== capabilitiesReadSeq) return
    // The card is hidden when the server cannot list them, so a failed refresh drops the old list
    capabilityNames.value = []
    console.warn('Failed to load capabilities:', e)
  }
}

// The device the manager answered for that it gives no power reading (404 NOT_FOUND). The periodic
// refresh does not ask it again; "Refresh" does. A 404 from elsewhere is an ordinary failure.
let noReadingFor: string | null = null

async function fetchEnergy() {
  const seq = ++energyReadSeq
  const id = route.params.id as string
  noReadingFor = null
  try {
    const fetched = await getDeviceEnergy(id, 0, abortController.signal)
    if (seq !== energyReadSeq) return
    energy.value = fetched
    energyRead.value = { state: 'done' }
  } catch (e: any) {
    if (isAbortError(e) || seq !== energyReadSeq) return
    // Energy metrics are not available for all devices
    console.warn('Failed to load energy metrics:', e)
    if (e?.response?.status === 404 && e.response.data?.error?.code === 'NOT_FOUND') noReadingFor = id
    // Only a device that did not answer (504) is shown: no meter is an ordinary failure.
    const message = e?.response?.status === 504 ? await describeReadFailure(e, 'the energy metrics') : undefined
    if (seq !== energyReadSeq) return
    energy.value = null
    energyRead.value = { state: 'failed', message }
  } finally {
    energySettledSeq = Math.max(energySettledSeq, seq)
  }
}

async function fetchData() {
  error.value = null
  // Only the stored device read holds the page. The live reads fill in as they arrive, and a
  // refresh keeps what is on screen while they run.
  loading.value = !d.value.id
  storedRead = fetchDevice().finally(() => { loading.value = false })
  try {
    await Promise.all([storedRead, fetchStatus(), fetchEnergy(), fetchDrift(), fetchCapabilities()])
  } catch (e: any) {
    error.value = e?.message || 'Failed to load device'
  }
}

async function refreshAll() {
  await fetchData()
}

async function handleControl(action: string) {
  clearActionError()
  const id = route.params.id as string
  try {
    await controlDevice(id, { action: action as any })
    // Refresh status after control command
    setTimeout(() => {
      fetchStatus()
      fetchDevice()
    }, 1000)
  } catch (e: any) {
    const context = { action: 'Control device', resource: 'Device', resourceId: id }
    // An open rename dialog covers the page panel, so the failure shows inside the dialog then.
    if (showRenameDialog.value) setSaveError(e, context)
    else setActionError(e, context)
  }
}

// The dialog holds the record it was opened on: a later read of the device leaves the typed text
// alone, and a save over a newer record is refused by its updated_at.
const editedDevice = ref<Device | null>(null)

function openRenameDialog() {
  clearSaveError()
  editedDevice.value = d.value
  showRenameDialog.value = true
}

async function handleRenameSubmit(name: string) {
  clearSaveError()
  const id = route.params.id as string
  // The form that sends: a dialog closed and opened again meanwhile holds another one.
  const form = renameFormRef.value
  try {
    await updateDevice(id, { name, updated_at: editedDevice.value?.updated_at })
    if (renameFormRef.value === form) showRenameDialog.value = false
    await fetchDevice()
  } catch (e: any) {
    // The panel shows the failure; the empty text only gives the form's button back.
    form?.setError('')
    const context = { action: 'Save device', resource: 'Device', resourceId: id }
    // The dialog shows its own failure. When it was closed while the save was open, nothing shows
    // that panel, so the failure goes to the page panel.
    if (renameFormRef.value === form) setSaveError(e, context)
    else setActionError(e, context)
  }
}

onMounted(() => {
  fetchData()
  // Auto-refresh every 30 seconds
  // A read that is still running is left to end (at the latest at the browser's timeout).
  refreshInterval = setInterval(() => {
    if (statusSettledSeq === statusReadSeq) fetchStatus()
    if (energySettledSeq === energyReadSeq && noReadingFor !== route.params.id) fetchEnergy()
  }, 30000)
})

onUnmounted(() => {
  abortController.abort()
  if (refreshInterval) {
    clearInterval(refreshInterval)
  }
})
</script>

<style scoped>
.page { display: flex; flex-direction: column; gap: 12px; padding: 16px; }
.toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.title { font-size: 20px; margin: 0; }
.spacer { flex: 1; }
.model, .live { color: #64748b; font-size: 14px; }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid #e5e7eb; }
.tabs a { padding: 8px 16px; color: #64748b; text-decoration: none; border-bottom: 2px solid transparent; }
.tabs a[aria-current='page'] { color: #2563eb; border-bottom-color: #2563eb; font-weight: 600; }
.count { margin-left: 2px;padding: 0 6px; border-radius: 999px; font-size: 12px; background: #fef3c7; color: #92400e; }
.tab { display: flex; flex-direction: column; gap: 12px; }
.tab-actions { display: flex; justify-content: flex-end; gap: 8px; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; }
.control-btn { padding: 6px 12px; border: none; background: #e5e7eb; border-radius: 6px; cursor: pointer; font-weight: 500; }
.control-btn.on { background: #dcfce7; color: #065f46; }
.control-btn.off { background: #fee2e2; color: #991b1b; }
.control-btn:hover { opacity: 0.8; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; overflow: hidden; padding: 16px; }
.section-title { margin: 0 0 16px 0; font-size: 16px; font-weight: 600; }
.state { padding: 16px; text-align: center; color: #64748b; }
.state.error { color: #b91c1c; }
.details { display: grid; grid-template-columns: 240px 1fr; gap: 0; padding: 0; }
.row { display: contents; }
.k { padding: 10px 12px; background: #f8fafc; border-bottom: 1px solid #f1f5f9; font-weight: 600; }
.v { padding: 10px 12px; border-bottom: 1px solid #f1f5f9; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; }
.small { font-size: 12px; color: #475569; }
.chip { padding: 2px 8px; border-radius: 999px; font-size: 12px; background: #e2e8f0; color: #334155; }
.chip.online { background: #dcfce7; color: #065f46; }
.chip.offline { background: #fee2e2; color: #991b1b; }
.chip.stale { background: #fef3c7; color: #92400e; }

.status-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 16px; }
.status-item { display: flex; flex-direction: column; gap: 4px; }
.status-label { font-size: 12px; color: #64748b; font-weight: 500; }
.status-value { font-size: 16px; font-weight: 600; color: #111827; }
.status-value.online { color: #065f46; }
.status-value.offline { color: #991b1b; }

.energy-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 16px; }
.energy-item { display: flex; flex-direction: column; gap: 4px; padding: 12px; background: #f9fafb; border-radius: 6px; }
.energy-label { font-size: 12px; color: #64748b; font-weight: 500; }
.energy-value { font-size: 18px; font-weight: 700; color: #2563eb; }

.config-summary { display: flex; flex-direction: column; gap: 16px; }
.config-status { display: flex; flex-direction: column; gap: 8px; }
.status-text { font-size: 14px; color: #64748b; }
.drift-badge { display: inline-block; padding: 4px 12px; border-radius: 999px; font-size: 13px; font-weight: 500; }
.drift-badge.no-drift { background: #dcfce7; color: #065f46; }
.drift-badge.has-drift { background: #fef3c7; color: #92400e; }
.drift-fields { margin-top: 8px; font-size: 13px; color: #64748b; padding: 8px; background: #fef3c7; border-radius: 4px; }
.config-actions { display: flex; gap: 8px; }
.btn-secondary { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; font-size: 14px; }
.btn-secondary:hover { background: #f8fafc; }
button.btn-secondary { font-family: inherit; }
.btn-secondary:disabled { opacity: 0.5; cursor: not-allowed; }
/* Empty until a read starts; it stays in the page so that its first text is announced. */
.read-result:empty { margin-top: -16px; }
.status-text.read-failed { color: #b91c1c; }

.capabilities-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(200px, 1fr)); gap: 12px; }
.capability-item { display: flex; align-items: center; gap: 8px; padding: 10px 12px; background: #f8fafc; border: 1px solid #e2e8f0; border-radius: 6px; }
.capability-icon { font-size: 20px; }
.capability-name { font-size: 14px; font-weight: 500; color: #334155; }

.modal-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0, 0, 0, 0.5); display: flex; align-items: center; justify-content: center; z-index: 1000; }
.modal-dialog { background: #fff; border-radius: 8px; width: 90%; max-width: 500px; max-height: 90vh; overflow-y: auto; box-shadow: 0 20px 25px -5px rgba(0, 0, 0, 0.1); }
.modal-header { display: flex; justify-content: space-between; align-items: center; padding: 16px; border-bottom: 1px solid #e5e7eb; }
.modal-header h3 { margin: 0; font-size: 18px; }
.modal-close { background: none; border: none; font-size: 24px; cursor: pointer; color: #64748b; padding: 0; width: 32px; height: 32px; }
.modal-close:hover { color: #111827; }
.modal-body { padding: 16px; }

@media (max-width: 768px) {
  .config-actions { flex-direction: column; }
  .btn-secondary { text-align: center; }
}
</style>
