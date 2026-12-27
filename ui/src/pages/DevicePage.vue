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
      <div v-if="loading" class="card">
        <div class="state">Loading...</div>
        <!-- A first read that hangs can be asked again. -->
        <button type="button" class="btn" @click="fetchData">Refresh</button>
      </div>
      <div v-else-if="error" class="card"><div class="state error">{{ error }}</div></div>

      <div v-else class="grid">
        <div class="card" data-testid="this-device">
          <h2>This device</h2>
          <dl>
            <dt>Name</dt>
            <dd>
              <!-- Keyed by device: a name typed for one device is never saved to another. -->
              <DeviceNameField
                v-if="d.id"
                :key="d.id"
                :device="d"
                :shown="tab === 'overview'"
                :saved="nameSaved"
                :reload="fetchDevice"
                :page-error="setActionError"
              />
              <span v-else>-</span>
              <div v-if="otherName" class="hint">The name stored on the device is {{ otherName }}.</div>
            </dd>
            <dt>Model</dt>
            <dd>{{ d.type || '-' }} {{ generationName(d.settings) }}</dd>
            <dt>Address</dt>
            <dd>{{ d.ip || '-' }}</dd>
            <dt>Hardware address</dt>
            <dd class="mono">{{ d.mac || '-' }}</dd>
          </dl>
        </div>

        <DeviceNowCard
          :status="status"
          :status-read="statusRead"
          :energy="energy"
          :energy-read="energyRead"
          :asked-at="status ? liveSeenAt : null"
          @refresh="fetchData"
        />

        <div class="card" data-testid="settings-card">
          <div class="head">
            <h2>Settings</h2>
            <span class="chip" :class="{ stale: drift?.hasDrift }">{{ difference }}</span>
          </div>
          <!-- While a check runs, nothing of the one before stands here: the chip says what is going on. -->
          <template v-if="!driftLoading">
            <div v-if="driftFailure" class="error" data-testid="drift-failed">Could not check drift: {{ driftFailure }}</div>
            <div v-else-if="drift?.noDesiredConfig" class="hint" data-testid="drift-no-desired">
              No desired configuration yet: add a template or overrides
            </div>
            <template v-else-if="drift?.differences?.length">
              <p v-for="change in spelled" :key="change.path" data-testid="difference">
                <strong>{{ settingName(change.path, schema, wanted, change.expected) }}</strong>:
                <template v-if="writtenAs(change) === 'secret'">changed, not shown.</template>
                <template v-else-if="writtenAs(change) === 'section'">differs, not shown here.</template>
                <template v-else>
                  wanted now <ConfigValue :value="change.expected" :path="change.path" :schema="schemaAt(change.path, schema)" />,
                  the device has <ConfigValue :value="change.actual" :path="change.path" :schema="schemaAt(change.path, schema)" />.
                </template>
              </p>
              <p v-if="drift.differences.length > spelled.length" class="hint">
                {{ spelled.length ? `${drift.differences.length - spelled.length} more. ` : '' }}The Settings tab lists every setting.
              </p>
            </template>
          </template>
          <p v-if="lastRead" class="hint">Last read from the device {{ formatDate(lastRead) }}.</p>
          <p><router-link :to="`/devices/${route.params.id}/settings`">Open Settings →</router-link></p>
          <button
            type="button"
            class="btn"
            :disabled="!d.id || deviceBusy(d.id)"
            data-testid="read-settings"
            @click="readSettings"
          >Read settings from device</button>
          <!-- Empty until a read starts; it stays in the page so that its first text is announced. -->
          <div role="status">
            <p v-if="settingsRead" :class="settingsRead.failed ? 'error' : 'hint'" data-testid="read-settings-result">
              {{ settingsRead.text }}
            </p>
          </div>
        </div>

        <div class="card" data-testid="reaches-card">
          <h2>How Shelly Manager reaches it</h2>
          <dl>
            <dt>Address</dt>
            <dd>{{ d.ip || '-' }}</dd>
            <dt>Login</dt>
            <dd>
              {{ login }}
              <button type="button" class="link" :aria-expanded="loginOpen" @click="loginOpen = !loginOpen">change</button>
            </dd>
          </dl>
          <p class="hint">Only used to reach the device. The login on the device itself is a setting on the Settings tab.</p>
          <!-- Kept while closed, so what was typed stays. Keyed by device: a draft typed for one device is never
               saved to another. -->
          <DeviceLoginCard
            v-if="d.id"
            v-show="loginOpen"
            :key="d.id"
            :device-id="d.id"
            :settings="d.settings"
            @saved="loginSaved"
          />
        </div>

        <div class="card about" data-testid="about-card">
          <h2>About <span class="hint">read only</span></h2>
          <dl>
            <dt>Firmware</dt>
            <dd class="mono">{{ d.firmware || '-' }}</dd>
            <dt>Added</dt>
            <dd>{{ formatDate(d.created_at) }}</dd>
            <dt>Last seen</dt>
            <dd>{{ formatDate(lastSeen) }}</dd>
            <template v-if="capabilities.length">
              <dt>Can do</dt>
              <dd data-testid="capabilities-card">
                <template v-for="(name, i) in capabilities" :key="name"><template v-if="i">, </template><span class="capability-name">{{ name }}</span></template>
              </dd>
            </template>
          </dl>
        </div>
      </div>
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
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice, isAbortError } from '../api/devices'
import { detectConfigDrift, getStoredDeviceConfig, getTypedReading } from '../api/deviceConfig'
import { getConfigSchema, getDeviceCapabilities } from '../api/typedConfig'
import ConfigValue from '../components/config/ConfigValue.vue'
import DeviceLoginCard from '../components/devices/DeviceLoginCard.vue'
import DeviceNameField from '../components/devices/DeviceNameField.vue'
import DeviceNowCard from '../components/devices/DeviceNowCard.vue'
import { deviceBusy, forgetSettingsRead, readSettingsOf, settingsReadOf } from '../components/devices/settingsReads'
import ErrorDisplay from '../components/shared/ErrorDisplay.vue'
import DeviceHistoryTab from './DeviceHistoryTab.vue'
import DeviceSettingsTab from './DeviceSettingsTab.vue'
import { useDeviceConfigNewStore } from '../stores/deviceConfigNew'
import { usePageError } from '../composables/useNotice'
import { shownDeviceStatus } from '../utils/deviceStatus'
import { generationName, readLogin, unreadable, writtenAs } from '../utils/deviceSettings'
import { getDesiredConfigNew } from '../api/configNew'
import { describeReadFailure } from '../utils/readFailure'
import { schemaAt, settingName } from '../utils/reading'
import type { Device } from '../api/types'
import type { DeviceStatus, DeviceEnergy } from '../api/devices'
import type { ConfigDrift } from '../api/deviceConfig'
import type { ConfigSchema } from '../api/typedConfig'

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
// A failed control command shows under the toolbar. A failure after the page was left goes to the app notice.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError()
const abortController = new AbortController()
let refreshInterval: ReturnType<typeof setInterval> | null = null

// How the names GET /devices/{id}/capabilities returns are shown. A name the page does not know
// is shown as it came, so a capability the server adds is never hidden.
const capabilityLabels: Record<string, string> = {
  wifi: 'WiFi',
  mqtt: 'MQTT',
  cloud: 'Cloud',
  auth: 'Login',
  relay: 'Relay Control',
  dimming: 'Dimmer',
  roller: 'Roller/Shutter',
  power_metering: 'Power Metering',
  rgbw: 'RGB/RGBW',
  temperature: 'Temperature Sensor',
  humidity: 'Humidity Sensor',
  input: 'Inputs',
  ble: 'Bluetooth',
  ethernet: 'Ethernet',
}

const capabilityNames = ref<string[]>([])
const capabilities = computed(() => capabilityNames.value.map((key) => capabilityLabels[key] ?? key))

// Set by a save until the record is read again: what it says of the login is from before.
const loginStale = ref(false)
function loginSaved() {
  loginStale.value = true
  void fetchDevice()
}
const login = computed(() => {
  if (!d.value.id || loginStale.value || unreadable(d.value.settings)) return 'Not known'
  const { username, password } = readLogin(d.value.settings)
  if (!username) return 'No login stored'
  return password ? `${username} · password stored` : `${username} · no password`
})
const loginOpen = ref(false)

function formatDate(iso?: string) {
  if (!iso) return '-'
  try { return new Date(iso).toLocaleString() } catch { return iso }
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
    loginStale.value = false
  } catch (e: any) {
    if (isAbortError(e)) return
    console.error('Failed to load device:', e)
  }
}

// What a save stored shows at once: the read that follows may fail.
function nameSaved(saved: Device) {
  d.value = { ...d.value, name: saved.name, updated_at: saved.updated_at }
}

// The desired configuration, whose list items the paths of the differences point at. Without it a
// list item is not written: it could be given another one's number.
const wanted = ref<unknown>(null)
const inList = (path: string) => /\.\d+(\.|$)/.test(path)
const spelled = computed(() =>
  (drift.value?.differences ?? []).filter((change) => wanted.value || !inList(change.path)).slice(0, 3))

// Only the newest drift check may change the card, whether it succeeds, fails or is still running.
let driftReadSeq = 0
// A read of the device's settings ended well since the last check began.
const driftOld = ref(false)

async function fetchDrift() {
  const seq = ++driftReadSeq
  driftOld.value = false
  driftLoading.value = true
  try {
    const id = route.params.id as string
    const fetched = await detectConfigDrift(id, abortController.signal)
    const desired = fetched.differences?.some((change) => inList(change.path))
      ? await getDesiredConfigNew(id).then((read) => read.config, () => null)
      : null
    if (seq !== driftReadSeq) return
    wanted.value = desired
    drift.value = fetched
    driftFailure.value = null
    // The names of the settings, for the sentences.
    if (fetched.differences?.length && !schema.value) void fetchSchema()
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

const schema = ref<ConfigSchema | null>(null)
async function fetchSchema() {
  try {
    schema.value = await getConfigSchema(undefined, route.params.id as string)
  } catch (e) {
    // A setting then shows under its typed name.
    console.warn('Failed to load the names of the settings:', e)
  }
}

// What the last read of the device stored: when it was, and the name the device holds. Both come from the
// manager's records, so this asks no device.
const lastRead = ref('')
const nameOnDevice = ref('')
const otherName = computed(() => (nameOnDevice.value === d.value.name ? '' : nameOnDevice.value))
let storedReadingSeq = 0

async function fetchStoredReading() {
  const seq = ++storedReadingSeq
  try {
    const id = route.params.id as string
    const stored = await getStoredDeviceConfig(id)
    // Any other state is an edit that was not read from the device.
    const read = stored?.sync_status === 'synced' ? stored : null
    const typed = read ? await getTypedReading(id) : null
    if (seq !== storedReadingSeq) return
    lastRead.value = read?.last_synced ?? ''
    nameOnDevice.value = (typed?.configuration as any)?.system?.device?.name ?? ''
  } catch (e) {
    if (seq !== storedReadingSeq) return
    console.warn('Failed to load the last reading:', e)
    lastRead.value = ''
    nameOnDevice.value = ''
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

// The differences on the Overview are from before such a read: they are checked again, but only once the
// Overview is shown, so that opening Settings asks the device no more than it did.
watch(() => driftOld.value && tab.value === 'overview', (due) => {
  if (due) void fetchDrift()
})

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
  void fetchStoredReading()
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
// The read may have saved a login, also when it failed, and the Login line shows it. So the device
// is read again when its read ends, whichever visit started it. The address names the device here, because
// a page that was just opened may not have its record yet.
// It waits for the page's own first read: a newer read would drop that one's answer, and the page would
// stop loading with no record. A Refresh pressed in the meantime reads the newer record itself.
let storedRead: Promise<void> = Promise.resolve()
watch(() => !!settingsReadOf(route.params.id as string)?.busy, (busy) => {
  if (busy) return
  const waited = storedRead
  waited.then(() => {
    if (waited !== storedRead || abortController.signal.aborted) return
    if (!settingsReadOf(route.params.id as string)?.failed) driftOld.value = true
    void fetchDevice()
    void fetchStoredReading()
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
    // The last answer is dropped: a switch shown "On" next to a failed read would be the old lie.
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
    // The line is hidden when the server cannot list them, so a failed refresh drops the old list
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
  const record = fetchDevice().finally(() => { loading.value = false })
  storedRead = record
  void fetchStoredReading()
  try {
    await Promise.all([record, fetchStatus(), fetchEnergy(), fetchDrift(), fetchCapabilities()])
    // A read of the device can save or clear the stored login on its way. A newer Refresh reads the record
    // itself: a read started here would drop its answer.
    if (record === storedRead && !abortController.signal.aborted) await fetchDevice()
  } catch (e: any) {
    error.value = e?.message || 'Failed to load device'
  }
}

async function handleControl(action: string) {
  clearActionError()
  const id = route.params.id as string
  try {
    await controlDevice(id, { action: action as any })
    // Refresh status after control command
    setTimeout(() => {
      fetchStatus()
      // Old power must not stand beside the time of the new status. A device that just restarts may not
      // answer yet: the next refresh reads its power.
      if (action !== 'reboot' && noReadingFor !== id) fetchEnergy()
      fetchDevice()
    }, 1000)
  } catch (e: any) {
    setActionError(e, { action: 'Control device', resource: 'Device', resourceId: id })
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
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(420px, 100%), 1fr)); gap: 12px; }
.about { grid-column: 1 / -1; }
@media (min-width: 700px) { .about dl { grid-template-columns: repeat(2, minmax(110px, max-content) 1fr); } }
.card a { color: #2563eb; text-decoration: none; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; font: inherit; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.link { border: none; background: none; padding: 0 0 0 8px; color: #2563eb; cursor: pointer; font: inherit; }
.control-btn { padding: 6px 12px; border: none; background: #e5e7eb; border-radius: 6px; cursor: pointer; font-weight: 500; }
.control-btn.on { background: #dcfce7; color: #065f46; }
.control-btn.off { background: #fee2e2; color: #991b1b; }
.control-btn:hover { opacity: 0.8; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; min-width: 0; }
.card h2 { margin: 0 0 12px; font-size: 16px; }
.head { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.head h2 { margin: 0; }
dl { display: grid; grid-template-columns: minmax(110px, max-content) 1fr; gap: 10px 16px; margin: 0; align-items: baseline; }
dt { color: #64748b; font-size: 13px; }
dd { margin: 0; min-width: 0; overflow-wrap: anywhere; }
.hint { color: #64748b; font-size: 13px; font-weight: 400; }
.state { padding: 16px; text-align: center; color: #64748b; }
.error { color: #b91c1c; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 13px; }
.chip { padding: 2px 8px; border-radius: 999px; font-size: 12px; background: #e2e8f0; color: #334155; }
.chip.online { background: #dcfce7; color: #065f46; }
.chip.offline { background: #fee2e2; color: #991b1b; }
.chip.stale { background: #fef3c7; color: #92400e; }
</style>
