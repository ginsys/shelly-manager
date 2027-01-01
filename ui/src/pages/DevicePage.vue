<template>
  <div class="page">
    <div class="toolbar" data-testid="device-head">
      <router-link class="btn" to="/">← Devices</router-link>
      <h1 class="title">{{ d.name || 'Device' }}</h1>
      <span v-if="d.type" class="model">{{ d.type }}</span>
      <template v-if="d.id">
        <span :class="['chip', shown.cssClass]" :title="shown.title" data-testid="device-status">{{ shown.label }}</span>
        <span class="chip" :class="{ stale: differences }" data-testid="head-difference">{{ difference }}</span>
      </template>
      <div class="spacer" />
      <span v-if="live" class="live" data-testid="head-live">{{ live }}</span>
      <button class="control-btn on" :disabled="noAddress" @click="handleControl('on')" :title="why ?? 'Turn On'">On</button>
      <button class="control-btn off" :disabled="noAddress" @click="handleControl('off')" :title="why ?? 'Turn Off'">Off</button>
      <button class="control-btn" :disabled="noAddress" @click="handleControl('reboot')" :title="why ?? 'Restart'">Restart</button>
    </div>
    <p v-if="noAddress" class="no-address" data-testid="no-address">{{ why }}</p>

    <DeviceWait
      v-if="d.id && String(d.id) === route.params.id"
      :key="d.id"
      :device-id="d.id"
      :offer="unanswered"
      :sendable="!!configStore.status?.pending_changes && hasSavedSettings(d)"
      @ended="waitEnded"
    />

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
        <button type="button" class="btn" @click="fetchData()">Refresh</button>
      </div>
      <div v-else-if="error" class="card"><div class="state error">{{ error }}</div></div>

      <div v-else class="grid">
        <div class="card" data-testid="this-device">
          <h2>This device</h2>
          <dl>
            <!-- Keyed by device: a text typed for one device is never saved to another. -->
            <DeviceNameField
              v-if="d.id"
              :key="d.id"
              :device="d"
              :shown="tab === 'overview'"
              :saved="nameSaved"
              :reload="fetchDevice"
              :page-error="setActionError"
            >
              <div v-if="otherName" class="hint">The name stored on the device is {{ otherName }}.</div>
            </DeviceNameField>
            <template v-else>
              <dt>Name</dt>
              <dd>-</dd>
            </template>
            <dt>Model</dt>
            <dd>{{ d.type || '-' }} {{ generationName(d.settings) }}</dd>
            <dt>Address</dt>
            <dd>{{ noAddress ? 'Not known' : d.ip || '-' }}</dd>
            <dt>Hardware address</dt>
            <dd class="mono">{{ d.mac || '-' }}</dd>
            <template v-if="hasRouter(reservations)">
              <dt>Reservation</dt>
              <dd data-testid="reservation">
                <template v-if="!d.id">-</template>
                <template v-else>
                  <div v-for="line in reservationLines(reservations, d.id)" :key="line">{{ line }}</div>
                  <button
                    v-if="reservations.state === 'read'"
                    type="button"
                    class="btn"
                    data-testid="reserve"
                    @click="reserving = d.id"
                  >Reserve an address</button>
                </template>
              </dd>
            </template>
          </dl>
        </div>

        <DeviceNowCard
          :status="noAddress ? null : status"
          :status-read="noAddress ? NOT_ASKED : statusRead"
          :energy="noAddress ? null : energy"
          :energy-read="noAddress ? NOT_ASKED : energyRead"
          :asked-at="status && !noAddress ? liveSeenAt : null"
          :generation="generationName(d.settings)"
          @refresh="fetchData()"
        />

        <div class="card" data-testid="settings-card">
          <div class="head">
            <h2>Settings</h2>
            <span class="chip" :class="{ stale: differences }">{{ difference }}</span>
          </div>
          <!-- While the device is read, nothing of the reading before stands here: the chip says what is going on. -->
          <template v-if="!checking">
            <div v-if="notKnown" class="hint" data-testid="difference-not-known">{{ notKnown }}</div>
            <div v-else-if="verdict(comparison ?? null) === 'Nothing set here yet'" class="hint" data-testid="nothing-set">
              Nothing is set for this device yet: add a template or set a value on the Settings tab.
            </div>
            <template v-else-if="spelled.length">
              <p v-for="row in spelled" :key="row.path" data-testid="difference">
                <strong>{{ row.name }}</strong>:
                <template v-if="row.line?.why === 'not_on_device'">not on the device.</template>
                <template v-else-if="row.line?.secret">changed, not shown.</template>
                <template v-else>set here {{ valueText(row.line?.set) }}, the device has {{ valueText(row.line?.device) }}.</template>
              </p>
              <p v-if="differing.length > spelled.length" class="hint">
                {{ differing.length - spelled.length }} more. The Settings tab lists every setting.
              </p>
            </template>
          </template>
          <p v-if="lastRead" class="hint">Last read from the device {{ formatDate(lastRead) }}.</p>
          <p><router-link :to="`/devices/${route.params.id}/settings`">Open Settings →</router-link></p>
          <button
            type="button"
            class="btn"
            :disabled="!d.id || noAddress || deviceBusy(d.id)"
            :title="why"
            data-testid="read-settings"
            @click="readSettings"
          >Read settings from device</button>
          <!-- Empty until a read starts; it stays in the page so that its first text is announced. -->
          <div role="status">
            <p v-if="settingsRead && !noAddress" :class="settingsRead.failed ? 'error' : 'hint'" data-testid="read-settings-result">
              {{ settingsRead.text }}
            </p>
          </div>
        </div>

        <div class="card" data-testid="reaches-card">
          <h2>How Shelly Manager reaches it</h2>
          <dl>
            <dt>Address</dt>
            <dd>{{ noAddress ? 'Not known' : d.ip || '-' }}</dd>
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
            <dd data-testid="firmware"><FirmwareRow v-if="d.id" :key="d.id" :device="d" :visible="tab === 'overview'" /><template v-else>-</template></dd>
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
      :not-read="notRead"
      :no-address="noAddress"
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
    <!-- For the device it was opened on: another device's page does not show it. -->
    <ReserveDialog
      v-if="reserving && reserving === d.id && String(d.id) === route.params.id"
      :key="d.id"
      :device-id="d.id"
      :mac="d.mac"
      @close="reserving = 0"
      @changed="loadReservations"
    />
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { getDevice, getDeviceStatus, getDeviceEnergy, controlDevice, isAbortError } from '../api/devices'
import { getStoredDeviceConfig, getTypedReading } from '../api/deviceConfig'
import { getConfigSchema, getDeviceCapabilities } from '../api/typedConfig'
import DeviceLoginCard from '../components/devices/DeviceLoginCard.vue'
import DeviceNameField from '../components/devices/DeviceNameField.vue'
import DeviceNowCard from '../components/devices/DeviceNowCard.vue'
import DeviceWait from '../components/devices/DeviceWait.vue'
import type { DeviceWait as Wait } from '../api/deviceWait'
import FirmwareRow from '../components/devices/FirmwareRow.vue'
import ReserveDialog from '../components/devices/ReserveDialog.vue'
import { deviceBusy, forgetSettingsRead, lateWritesOf, readSettingsOf, settingsReadOf } from '../components/devices/settingsReads'
import ErrorDisplay from '../components/shared/ErrorDisplay.vue'
import DeviceHistoryTab from './DeviceHistoryTab.vue'
import DeviceSettingsTab from './DeviceSettingsTab.vue'
import { useDeviceConfigNewStore } from '../stores/deviceConfigNew'
import { usePageError } from '../composables/useNotice'
import { hasRouter, reservationLines, useReservations } from '../composables/useReservations'
import { NO_ADDRESS, shownDeviceStatus } from '../utils/deviceStatus'
import { hasSavedSettings } from '../utils/settingsSent'
import { generationName, readLogin, unreadable } from '../utils/deviceSettings'
import { CHECKING, readDate, verdict } from '../utils/differences'
import { describeReadFailure } from '../utils/readFailure'
import { differingRows, valueText } from '../utils/settingsTable'
import type { Device } from '../api/types'
import type { DeviceStatus, DeviceEnergy } from '../api/devices'
import type { ConfigSchema } from '../api/typedConfig'

const route = useRoute()
const loading = ref(false)
const error = ref<string | null>(null)
const d = ref<Device>({
  id: 0, ip: '', mac: '', type: '', name: '', firmware: '', status: '', last_seen: ''
})
const { reservations, loadReservations } = useReservations()
// The device whose reservation is open, 0 where none is.
const reserving = ref(0)
const status = ref<DeviceStatus | null>(null)
const energy = ref<DeviceEnergy | null>(null)
// A live read asks the device and may take as long as the server waits for it. Its card shows
// "pending" until the first answer and the failure text if it failed; a later refresh keeps the
// last answer on screen while it runs.
type ReadState = { state: 'pending' | 'done' | 'failed'; message?: string }
// The record has no address, so there is no device to ask.
const noAddress = computed(() => !!d.value.id && d.value.ip === '')
const why = computed(() => (noAddress.value ? NO_ADDRESS : undefined))
const NOT_ASKED: ReadState = { state: 'done' }
const statusRead = ref<ReadState>({ state: 'pending' })
const energyRead = ref<ReadState>({ state: 'pending' })
// A successful live status read makes the server record the device as seen now. The stored device
// is read once, so the page keeps that instant here and shows it over an older stored value.
const liveSeenAt = ref<string | null>(null)
const lastSeen = computed(() => liveSeenAt.value ?? d.value.last_seen)
const shown = computed(() => shownDeviceStatus({ ...d.value, last_seen: lastSeen.value }))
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
// `?login` opens the card: the list of passwords to enter again links to it.
const loginOpen = ref('login' in route.query)
watch(() => route.params.id, () => { loginOpen.value = 'login' in route.query })
// Back to such an address on this device opens it again; closed by hand, it stays closed while the address does.
watch(() => 'login' in route.query, (asked) => { if (asked) loginOpen.value = true })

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
  d.value = { ...d.value, name: saved.name, description: saved.description, updated_at: saved.updated_at }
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
const settingsOpened = ref(false)
watch(tab, (now) => {
  if (now === 'settings') settingsOpened.value = true
}, { immediate: true })

// The comparison of the last reading, the one the table of the Settings tab shows. Its number is not given while
// that reading is about to be replaced.
const comparison = computed(() => configStore.comparison)
const checking = computed(() =>
  deviceBusy(openedId) || configStore.comparing > 0 || comparison.value === undefined)
// Why the reading that is shown is not one of now.
const notRead = computed(() => {
  const read = settingsReadOf(openedId)
  if (!read?.failed) return ''
  return read.unanswered ? 'the device did not answer' : 'could not be read now'
})
const notKnown = computed(() => comparison.value?.reason || configStore.comparisonError ||
  (comparison.value === null ? 'No comparison from the server.' : ''))
const differences = computed(() =>
  (checking.value || notRead.value || comparison.value?.reason || !comparison.value?.read_at ? 0 : comparison.value.differs))
const difference = computed(() => {
  if (checking.value) return CHECKING
  const words = verdict(comparison.value ?? null)
  const date = readDate(comparison.value)
  return notRead.value && date ? `${words} · read ${date}, ${notRead.value}` : words
})
// The first differences in words, under the names the table gives them.
const differing = computed(() => differingRows(schema.value, comparison.value ?? null))
const spelled = computed(() => differing.value.slice(0, 3))
watch(() => differing.value.length > 0, (some) => {
  if (some && !schema.value) void fetchSchema()
})
const live = computed(() => {
  if (noAddress.value) return ''
  // The relay On and Off switch is number 0; the list comes in no fixed order.
  const output = status.value?.switches?.find((s) => s.id === 0)?.output
  const parts = output === undefined ? [] : [`Switch is ${output ? 'on' : 'off'}`]
  if (energy.value?.power !== undefined) parts.push(`${energy.value.power.toFixed(1)} W`)
  return parts.join(' · ')
})

// A save, a template change, an apply or a rollback: what is desired or what the device has may differ now.
function settingsChanged() {
  void configStore.fetchComparison(openedId)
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
// A read of this visit got no answer: the page then offers to wait for the device to wake.
const unanswered = computed(() => !!settingsReadOf(openedId)?.unanswered)
watch(unanswered, (now) => {
  if (now) void configStore.fetchStatus(openedId).catch((e) => console.warn('Failed to load the status:', e))
}, { immediate: true })
// The wait ended with a job: what it read or sent is stored, so the page loads it again.
function waitEnded(wait: Wait) {
  if (wait.reason !== 'done' && wait.reason !== 'failed') return
  if (wait.reason === 'done' && !settingsReadOf(openedId)?.busy) forgetSettingsRead(openedId)
  rolledBack()
  void configStore.fetchStatus(openedId).catch((e) => console.warn('Failed to load the status:', e))
  void fetchStatus()
  void fetchEnergy()
}

// The read may have saved a login, also when it failed, and the Login line shows it. So the device
// is read again when its read ends, whichever visit started it. The address names the device here, because
// a page that was just opened may not have its record yet.
// It waits for the page's own first read: a newer read would drop that one's answer, and the page would
// stop loading with no record. A Refresh pressed in the meantime reads the newer record itself.
let storedRead: Promise<void> = Promise.resolve()
watch(() => !!settingsReadOf(route.params.id as string)?.busy, (busy) => {
  if (busy) return
  // At once: until the comparison of the new reading is here, the page gives no number.
  void configStore.fetchComparison(openedId)
  const waited = storedRead
  waited.then(() => {
    if (waited !== storedRead || abortController.signal.aborted) return
    void fetchDevice()
    void fetchStoredReading()
  })
})

// A save that ended after this page was left and opened again changed what is set here.
watch(() => lateWritesOf(openedId), () => {
  void configStore.fetchComparison(openedId)
  // The Settings tab reloads by itself once it was opened. Until then History reads what this loads.
  if (!settingsOpened.value) void configStore.refresh(openedId).catch((e) => console.error('Refresh failed:', e))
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
  // Opening the page reads the device, on whichever tab, and "Refresh" reads it again. No tab waits for that
  // read, and a read still running counts as this one. The server refuses it for a record without an address.
  const readSettings = () => {
    if (!deviceBusy(openedId)) void readSettingsOf(openedId)
  }
  // A record shown without an address can have it back: the fresh record decides.
  if (!noAddress.value) readSettings()
  else {
    void record.then(() => {
      if (!noAddress.value && !abortController.signal.aborted) readSettings()
    })
  }
  void fetchStoredReading()
  void configStore.fetchComparison(openedId)
  // After the record: the router is asked once for each time the page is read.
  void record.then(() => {
    if (!abortController.signal.aborted) void loadReservations()
  })
  // The record says first whether there is a device to ask for its status.
  const asked = record.then(() => {
    if (!noAddress.value && !abortController.signal.aborted) return Promise.all([fetchStatus(), fetchEnergy()])
  })
  try {
    await Promise.all([asked, fetchCapabilities()])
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
    if (noAddress.value) return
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
.control-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.no-address { margin: 0; color: #92400e; font-weight: 600; font-size: 14px; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; min-width: 0; }
.card h2 { margin: 0 0 12px; font-size: 16px; }
.head { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.head h2 { margin: 0; }
dl { display: grid; grid-template-columns: minmax(110px, max-content) 1fr; gap: 10px 16px; margin: 0; align-items: baseline; }
/* Also the rows that a component adds to a list. */
dl :deep(dt) { color: #64748b; font-size: 13px; }
dl :deep(dd) { margin: 0; min-width: 0; overflow-wrap: anywhere; }
.hint { color: #64748b; font-size: 13px; font-weight: 400; }
.state { padding: 16px; text-align: center; color: #64748b; }
.error { color: #b91c1c; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 13px; }
.chip { padding: 2px 8px; border-radius: 999px; font-size: 12px; background: #e2e8f0; color: #334155; }
.chip.online { background: #dcfce7; color: #065f46; }
.chip.offline { background: #fee2e2; color: #991b1b; }
.chip.stale { background: #fef3c7; color: #92400e; }
</style>
