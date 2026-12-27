<template>
  <div class="tab" data-testid="tab-settings">
    <div class="toolbar">
      <div class="spacer" />
      <span v-if="store.status?.pending_changes && !sending && (changed || deviceBeingRead)" class="why" data-testid="apply-off-why">
        {{ changed ? 'Save or discard your changes first.' : 'Send to device is off until the read of the device is done.' }}
      </span>
      <span v-else-if="store.status?.pending_changes && !changed" class="writes" data-testid="send-writes">
        Writes everything set here to the device.
      </span>
      <button class="btn" @click="refreshPressed" :disabled="store.loading">Refresh</button>
      <button
        v-if="store.status?.pending_changes"
        class="btn primary"
        data-testid="send-to-device"
        @click="handleSend"
        :disabled="store.loading || deviceBeingRead || changed || saving || sending"
        :title="changed ? 'Save or discard your changes first.' : deviceBeingRead ? 'Off until the read of the device is done.' : undefined"
      >
        Send to device
      </button>
    </div>
    <p v-if="store.status?.pending_changes && !changed && networkWarning" class="warn" data-testid="send-network-warning">
      {{ networkWarning }}
    </p>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="config-action-error"
      @dismiss="clearActionError"
    />

    <!-- Outside the loading states below, so a refresh keeps what is open in it. -->
    <DeviceSettingsTable
      :key="String(deviceId)"
      :device-id="deviceId"
      :comparison="store.comparison"
      :not-read="notRead"
      :extra="readingExtra"
      :apply-offered="!!store.status?.pending_changes"
      :note="shownAfterApply?.note"
      :read-busy="!!lastRead?.busy || !!shownAfterApply?.busy || store.comparing > 0"
      :read-error="lastRead?.failed ? lastRead.reason : undefined"
      :edit="lineEdit"
      @read="handleRead"
      @schema="schema = $event"
      @set="setLine"
      @reset="resetLine"
      @incomplete="setIncomplete"
    />

    <div v-if="store.loading" class="card state">Loading...</div>
    <!-- The store sets its error only when a load fails; an action failure shows in the error panel above. -->
    <div v-else-if="store.error" class="card state error">{{ store.error }}</div>

    <template v-else>
      <div v-if="store.status" class="card status-card">
        <div class="status-row">
          <span class="status-label">Status:</span>
          <span v-if="store.status.config_applied && !store.status.pending_changes" class="badge success">Applied</span>
          <span v-else-if="store.status.pending_changes" class="badge warning">Pending</span>
          <span v-else class="badge">Not configured</span>
        </div>
        <div v-if="store.status.last_applied" class="status-row">
          <span class="status-label">Last Applied:</span>
          <span>{{ formatDate(store.status.last_applied) }}</span>
        </div>
        <div class="status-row">
          <span class="status-label">Templates:</span>
          <span>{{ store.status.template_count }} template(s)</span>
        </div>
        <div class="status-row">
          <span class="status-label">Overrides:</span>
          <span>{{ store.status.has_overrides ? 'Yes' : 'No' }}</span>
        </div>
      </div>

      <div class="card">
        <div class="header-row">
          <h2>Templates ({{ store.templates.length }})</h2>
          <div class="spacer" />
          <button class="btn" @click="showAddTemplate = true">+ Add Template</button>
        </div>
        <div v-if="store.templates.length === 0" class="empty-state">
          No templates assigned. Add a template to configure this device.
        </div>
        <div v-else class="templates-list">
          <div v-for="(template, idx) in store.templates" :key="template.id" class="template-item">
            <span class="template-order">{{ idx + 1 }}.</span>
            <div class="template-info">
              <div class="template-name">{{ template.name }}</div>
              <div class="template-meta">
                <span class="pill">{{ template.scope }}</span>
                <span v-if="template.device_type" class="pill">{{ template.device_type }}</span>
              </div>
            </div>
            <button class="btn-icon" @click="handleRemoveTemplate(template.id)" title="Remove">x</button>
          </div>
        </div>
      </div>

      <div class="card">
        <div class="header-row">
          <h2>Device Overrides</h2>
          <div class="spacer" />
          <button v-if="store.overrides && Object.keys(store.overrides).length > 0" class="btn" :disabled="saving" @click="handleClearOverrides">Clear All</button>
          <button class="btn" @click="showForm = !showForm">
            {{ showForm ? 'Hide form' : 'Show form' }}
          </button>
        </div>
        <div v-if="(!store.overrides || Object.keys(store.overrides).length === 0) && !showForm" class="empty-state">
          No overrides set. Click Show form to add device-specific overrides.
        </div>
        <div v-else-if="showForm" class="editor" :inert="saving">
          <ConfigEditor
            ref="overridesEditor"
            v-model="overridesData"
            v-model:draft="overridesDraft"
            :held="overridesHeld"
            :form-only="linePassword"
            @update:valid="formValid = $event"
            :server-errors="refusedKeys"
            :device-id="deviceId"
            :inherited="store.inherited"
            :sources="store.inheritedSources"
          />
        </div>
        <ConfigView v-else :config="store.overrides" />
      </div>

    </template>

    <!-- The last reading of the device. Own state, so a refresh of the page above neither hides it nor
         closes what is open in it. Keyed by device: a late answer for the device shown before reaches a
         card that is gone. -->
    <DeviceReadingCard
      :key="String(deviceId)"
      ref="readingCard"
      :device-id="deviceId"
      :read-busy="!!lastRead?.busy || store.comparing > 0"
      :read-error="lastRead?.failed ? lastRead.reason : undefined"
      :apply-note="shownAfterApply?.note"
      :apply-busy="shownAfterApply?.busy"
      @read="handleRead"
      @shown="handleShown"
      @extra="handleExtra"
    />

    <SettingsChangeBar
      ref="bar"
      :changed="changed"
      :changes="changes"
      :saved="savedText"
      :saving="saving"
      :stale="overridesStale"
      :valid="valid"
      :errors="barErrors"
      :unparsed="overridesDraft !== null"
      :also-sent="alsoSent"
      :network-warning="networkWarning"
      :send-off="deviceBeingRead ? 'Off until the read of the device is done.' : undefined"
      :sending="sending"
      :progress="progress"
      :end="sendEnd"
      @save="handleSaveOverrides()"
      @send="handleSaveAndSend"
      @discard="discardChanges"
      @dismiss="sendEnd = null"
    />

    <div v-if="showAddTemplate" class="modal-overlay" @click.self="closeAddTemplate">
      <div class="modal">
        <h2>Add Template</h2>
        <ErrorDisplay
          :error="addError"
          :show-retry="false"
          data-testid="add-template-error"
          @dismiss="clearAddError"
        />
        <div class="form-group">
          <label>Template ID *</label>
          <input
            v-model.number="newTemplateId"
            type="number"
            class="form-input"
            placeholder="Enter template ID"
            @input="onTemplateIdInput"
          />
          <div v-if="addIdError" class="field-error" data-testid="add-template-id-error">{{ addIdError }}</div>
        </div>
        <div class="form-group">
          <label>Position (optional)</label>
          <input v-model.number="newTemplatePosition" type="number" class="form-input" placeholder="Leave empty to append" />
        </div>
        <div class="modal-actions">
          <button class="btn" @click="closeAddTemplate">Cancel</button>
          <button class="btn primary" :disabled="addingTemplate" @click="handleAddTemplate">Add</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import ConfigView from '@/components/config/ConfigView.vue'
import ConfigEditor from '@/components/config/ConfigEditor.vue'
import DeviceReadingCard from '@/components/config/DeviceReadingCard.vue'
import DeviceSettingsTable from '@/components/config/DeviceSettingsTable.vue'
import {
  afterApplyOf, applyStarted, deviceBusy, lateWritesOf, readingShown, readSettingsOf, settingsReadOf, wroteLate,
} from '@/components/devices/settingsReads'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import { useError } from '@/composables/useError'
import { usePageError, useLateResult } from '@/composables/useNotice'
import SettingsChangeBar from '@/components/config/SettingsChangeBar.vue'
import {
  deleteAt, formErrorKey, getAt, hasAt, isSettings, nullRemovedSecrets, pathKey, sameValue, setAt, validateOverrides,
  type ConfigPath,
} from '@/utils/config-form'
import { settingName, settingsChanges } from '@/utils/settingsChanges'
import { allChannelsLimit, goesAlong, joinsNetwork } from '@/utils/settingsTable'
import { notSentWhileRead, sendAnswered, sendFailed, type SendEnd } from '@/utils/sendOutcome'
import { TemplateSaveError, type FieldError } from '@/api/templates'
import { applyDeviceConfigNew, getDeviceOverridesNew, setDeviceOverridesNew } from '@/api/configNew'
import type { ConfigSchema } from '@/api/typedConfig'

const route = useRoute()
const store = useDeviceConfigNewStore()
// False while the device page shows another tab: this one stays, out of sight.
// notRead: why the reading that is shown is not one of now, as the head of the page says it.
const props = withDefaults(defineProps<{ shown?: boolean; notRead?: string }>(), { shown: true, notRead: '' })

// Follows the route: the router reuses this component when the address changes from one device
// to another, and every save, apply and template change below must target the device on screen.
const deviceId = computed<number | string>(() => route.params.id as string)
// The form and JSON view of the card "Device Overrides". The lines of the table write the same body.
const showForm = ref(false)
const overridesEditor = ref<InstanceType<typeof ConfigEditor> | null>(null)
const overridesData = ref<Record<string, any>>({})
// The schema of the device, which the table loads.
const schema = ref<ConfigSchema | null>(null)
// The schema the form read, kept when the form is hidden. It stands in where the table's read failed.
const formSchema = ref<ConfigSchema | null>(null)
watch(() => overridesEditor.value?.schema, (now) => { if (now?.properties) formSchema.value = now })
const knownSchema = computed(() => (schema.value?.properties ? schema.value : formSchema.value))
const saving = ref(false)
// Lines whose box holds no complete number.
const incomplete = ref<Record<string, string>>({})
// The number of the newest write: only that one may turn the boxes on again.
let writes = 0
// A password typed in a line must not show in the JSON view, which is clear text.
const typed = reactive(new Set<string>())
const linePassword = computed(() => typed.size > 0)
// True from a save that worked until the next change.
const saved = ref(false)
// Fields the server refused on the last Save, as the template page lists them.
const saveErrors = ref<FieldError[]>([])
// The same refusals keyed for the form, by relay id, against the body that was sent: the server names
// a list item by its position in that body. They live here because the editor is removed and
// re-created while the page loads, and an edit made since must not move them to another item.
const refusedKeys = ref<Record<string, string>>({})
// The overrides as they were saved, which the editor's required-field guard reads. The editor is
// removed and re-created while the page loads (adding a template does it), so it lives here, beside the
// body it describes. Only a load of the overrides sets it; no edit does.
const overridesHeld = ref<Record<string, any>>({})
// Text in the editor's JSON view that does not parse yet (ginsys/shelly-manager#858). It lives here for the same
// reason. The editor empties it when the text parses or a form edit rewrites it; a load of the overrides (Cancel,
// Clear All, another device) drops it too.
const overridesDraft = ref<string | null>(null)
const showAddTemplate = ref(false)
const newTemplateId = ref<number | null>(null)
const newTemplatePosition = ref<number | null>(null)
const readingCard = ref<InstanceType<typeof DeviceReadingCard> | null>(null)

// changed: what is desired, or what the device has, may differ now. editing: there are changes not saved.
const emit = defineEmits<{ changed: []; editing: [open: boolean] }>()
// A rollback on the History tab can change the stored row this tab shows.
defineExpose({
  reloadReading: () => {
    void store.fetchComparison(deviceId.value)
    return readingCard.value?.load()
  },
})

// A failed action shows as an error panel under the toolbar. A failed template add shows inside the
// add-template dialog instead, which is open and covers the page when it happens.
// A failure goes to the app notice after the page was left, while another tab is shown, or while the Add
// Template dialog covers the panel: a device change in this page instance drops the loading state of an action that is
// still open, so its failure can arrive with the dialog open. `addError` stays page-local: once the
// page is left, `handleAddTemplate` sends its failure here instead.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError(
  () => showAddTemplate.value || !props.shown
)
const { error: addError, setError: setAddError, clearError: clearAddError } = useError()
const addIdError = ref('')
// What the last send came to. It is a result, not an error: an end nobody can know is neither a failure
// nor a success. It stays until Dismiss, the next change or the next send, on this device only.
const sendEnd = ref<SendEnd | null>(null)
// One flag from the press to the end of a send, so two quick presses are one.
const sending = ref(false)
const progress = ref('')
const bar = ref<InstanceType<typeof SettingsChangeBar> | null>(null)
const reportLateResult = useLateResult(() => !props.shown)

function loadOverrides(body: Record<string, any> | null | undefined) {
  overridesData.value = JSON.parse(JSON.stringify(body || {}))
  overridesHeld.value = JSON.parse(JSON.stringify(body || {}))
  overridesDraft.value = null
  incomplete.value = {}
}

// What the buffer changes against the saved overrides it started from.
const changes = computed(() => {
  const limit = (body: Record<string, any>) => allChannelsLimit(schema.value, store.comparison ?? null, body, store.inherited)
  return settingsChanges(overridesHeld.value, overridesData.value, store.inherited, schema.value,
    { before: limit(overridesHeld.value), after: limit(overridesData.value) })
})
// An unfinished number is a change not saved, although the body holds the saved value.
const changed = computed(() => overridesDraft.value !== null || changes.value.length > 0 ||
  Object.keys(incomplete.value).length > 0)
watch(changed, (now) => {
  emit('editing', now)
  if (now) {
    saved.value = false
  } else {
    saveErrors.value = []
    refusedKeys.value = {}
    // An outdated change typed back by hand: the boxes go on to what is saved now.
    if (canonical(store.overrides ?? {}) !== canonical(overridesHeld.value)) loadOverrides(store.overrides)
  }
})

// A refresh never rewrites an open change (ginsys/shelly-manager#855). Without one the buffer is the saved
// overrides, and every change of the store lands here. Discard, Save, Clear All and a device change load
// for themselves, so none of them depends on this watch.
watch(() => store.overrides, (newOverrides) => {
  if (!changed.value) loadOverrides(newOverrides)
}, { immediate: true, deep: true })

// The saved overrides differ from the ones these changes started from, so a save would overwrite them. Key
// order is ignored by sorting the keys. `canonicalize` in utils/jcs.ts is not used: it throws on a lone
// surrogate, a depth over 64 and an undefined member, and a throw inside a computed would break the page.
const canonical = (v: unknown) =>
  JSON.stringify(v, (_k, x) => (isSettings(x) ? Object.fromEntries(Object.keys(x).sort().map((k) => [k, x[k]])) : x))
const overridesStale = computed(() => changed.value && canonical(store.overrides ?? {}) !== canonical(overridesHeld.value))
// Every further edit ends the last result, not only the first one, an undo included: an end can arrive while
// changes are open. A reload of the saved values, with nothing open before or after, is no edit.
const edited = computed(() => canonical([overridesData.value, overridesDraft.value, incomplete.value]))
watch([edited, changed], ([, open], [, wasOpen]) => { if (open || wasOpen) sendEnd.value = null })

const errors = computed(() => ({
  ...(knownSchema.value?.properties
    ? validateOverrides(knownSchema.value.properties, overridesData.value, store.inherited, overridesHeld.value)
    : {}),
  ...incomplete.value,
}))
const formValid = ref(true)
const barErrors = computed(() => [
  ...saveErrors.value,
  ...Object.entries(errors.value).map(([path, message]) => ({ path, message })),
].map((err: FieldError & { name?: string }) => ({ ...err, name: err.name ?? settingName(err.path, knownSchema.value) })))
// Text in the JSON view that does not parse is no body to save.
const valid = computed(() => overridesDraft.value === null && Object.keys(errors.value).length === 0 &&
  (!!knownSchema.value?.properties || formValid.value))

const lineEdit = computed(() => ({
  overrides: overridesData.value,
  held: overridesHeld.value,
  inherited: store.inherited,
  sources: store.inheritedSources,
  errors: { ...refusedKeys.value, ...errors.value },
  unfinished: Object.keys(incomplete.value),
  disabled: saving.value,
}))

// The body without a line's value.
const without = (path: ConfigPath) => deleteAt(overridesData.value, path, overridesHeld.value)

// A line rewrites the body, so text in the JSON view that does not parse gives way to it, as it does to the form.
function setLine(path: ConfigPath, value: unknown) {
  overridesDraft.value = null
  const kept = getAt(overridesHeld.value, path)
  const inherited = hasAt(store.inherited, path) && sameValue(getAt(store.inherited, path), value)
  overridesData.value = inherited && !(kept !== undefined && sameValue(kept, value))
    ? without(path)
    : setAt(overridesData.value, path, value)
  if (newPassword(path.join('.'))) typed.add(path.join('.'))
}
function setIncomplete(path: ConfigPath, now: boolean) {
  const { [pathKey(path)]: _was, ...others } = incomplete.value
  incomplete.value = now ? { ...others, [pathKey(path)]: 'Enter a complete number.' } : others
  if (!now) return
  // The body is rewritten below, so JSON text that does not parse gives way to it, as in setLine.
  overridesDraft.value = null
  // What was typed before the number broke off is not saved either: the saved value stands.
  const kept = getAt(overridesHeld.value, path)
  overridesData.value = kept === undefined ? without(path) : setAt(overridesData.value, path, kept)
}
const newPassword = (at: string) => changes.value.some((c) => c.path === at && c.text === 'new password')
// Erased, reset, discarded or saved: once it is no unsaved password, the JSON view may show the body again.
watch(changes, () => typed.forEach((at) => { if (!newPassword(at)) typed.delete(at) }))

function resetLine(path: ConfigPath) {
  overridesDraft.value = null
  setIncomplete(path, false)
  overridesData.value = without(path)
}

function discardChanges() {
  saveErrors.value = []
  refusedKeys.value = {}
  loadOverrides(store.overrides)
}

const savedText = computed(() => {
  if (!saved.value) return undefined
  return store.status?.pending_changes ? 'Saved here. Not on the device yet: press "Send to device".' : 'Saved here.'
})

// What a send writes beside the open changes, by the comparison. It tells only where the device was read,
// and read after the last send.
const comparisonKnown = computed(() => !deviceBeingRead.value && !!store.comparison?.read_at &&
  !store.comparison.reason && !shownAfterApply.value && !lastRead.value?.failed)
const along = computed(() => goesAlong(knownSchema.value, store.comparison ?? null,
  changes.value.map((change) => change.path.replace(/#/g, '')), [overridesData.value, store.inherited ?? {}]))
const NAMED = 5
const alsoSent = computed(() => {
  if (!comparisonKnown.value) return 'What else differs on the device is not known. Everything set here is sent.'
  const { names, unchecked } = along.value
  const more = names.length > NAMED ? `, and ${names.length - NAMED} more` : ''
  return [
    names.length > 0
      ? `By the reading of ${formatDate(store.comparison!.read_at!)}, also sent, because it differs on the device now: ` +
        `${names.slice(0, NAMED).join(', ')}${more}.`
      : '',
    unchecked ? 'Settings that could not be compared are written too.' : '',
  ].filter(Boolean).join(' ')
})

// The risk of losing the device: a change of how it joins the network, or such a setting going along.
const CUT_OFF = 'A wrong name, password or address cuts the device off from Shelly Manager.'
const networkWarning = computed(() => {
  if (changes.value.some(joinsNetwork) || (comparisonKnown.value && along.value.joins)) {
    return `This changes how the device joins your network. ${CUT_OFF}`
  }
  const wifiSetHere = [overridesData.value, store.inherited]
    .some((body) => Object.keys(body?.wifi ?? {}).some((key) => joinsNetwork({ path: `wifi.${key}` })))
  // The device never shows its Wi-Fi password, so a password set here can never be compared. It can be a new
  // one only while something saved here was not sent yet: without that, the device already took it.
  const passwordSet = [overridesData.value, store.inherited].some((body) => Object.keys(body?.wifi ?? {}).includes('password'))
  const unsure = comparisonKnown.value
    ? passwordSet && store.status?.pending_changes !== false
    : wifiSetHere
  return unsure ? `Wi-Fi settings set here are sent too. ${CUT_OFF}` : ''
})

function formatDate(iso: string) {
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

// Counts the device changes of this page. Each handler remembers the count when it starts. After an
// await, a handler that started before a device change stops, even when the route has come back to
// the same id: it must not reload, close or fill anything for what is on screen now.
let routeGeneration = 0

// What a device change and the first load read.
async function loadPage() {
  const id = deviceId.value
  try {
    await store.refresh(id)
  } catch (e: any) {
    console.error('Refresh failed:', e)
  }
}

// What a refresh reads again. The reading card of another device loads itself when it is created.
async function handleRefresh() {
  emit('changed')
  void readingCard.value?.load()
  await loadPage()
}

// The button reads the device too. The reloads after a write fetch only what the manager holds.
function refreshPressed() {
  if (!deviceBusy(deviceId.value)) void readSettingsOf(deviceId.value)
  void handleRefresh()
}

// The reads of this device, whoever asked for them, and what an apply left to read. Both are kept outside the
// page (components/devices/settingsReads.ts).
const lastRead = computed(() => settingsReadOf(deviceId.value))
const shownAfterApply = computed(() => afterApplyOf(deviceId.value))
// No apply while the shown device is read, or while the table is still the one from before that read.
const deviceBeingRead = computed(() => deviceBusy(deviceId.value) || store.comparing > 0)

// A read that ends is shown here.
watch(lastRead, (now) => {
  if (now && !now.busy && !now.failed) {
    // Nothing of the reading before is listed until the card has loaded the new one.
    readingExtra.value = null
    void readingCard.value?.load(now.row)
    void store.fetchComparison(deviceId.value)
  }
})

// What that reading holds that the model has no setting for; the table lists it last.
const readingExtra = ref<Record<string, unknown> | null>(null)

// The date of the reading the card shows.
let shownDate: string | null | undefined
function handleShown(date: string | null) {
  shownDate = date
  readingShown(deviceId.value, date)
}

function handleExtra(values: unknown) {
  readingExtra.value = isSettings(values) ? values : null
}

// "Read from device".
function handleRead() {
  if (!deviceBeingRead.value) void readSettingsOf(deviceId.value)
}

function closeAddTemplate() {
  showAddTemplate.value = false
  addIdError.value = ''
  clearAddError()
}

// Typing another id drops both the empty-id message and a failure of the last add.
function onTemplateIdInput() {
  addIdError.value = ''
  clearAddError()
}

// A failure or an apply result that arrives after the page moved to another device is still shown:
// the apply changed a physical device. The error panel names its device in its context line, and the
// result card names it when it is not the device on screen.
// True from the click until the add and its refresh are done. Add is off meanwhile, so two adds never
// overlap: a second add failing could otherwise hide the first one's failed refresh.
const addingTemplate = ref(false)

async function handleAddTemplate() {
  if (addingTemplate.value) return
  clearAddError()
  if (!newTemplateId.value) {
    addIdError.value = 'Template ID is required'
    return
  }
  addIdError.value = ''

  const id = deviceId.value
  const generation = routeGeneration
  addingTemplate.value = true
  try {
    await store.addTemplate(
      id, 
      newTemplateId.value, 
      newTemplatePosition.value === null ? undefined : newTemplatePosition.value
    )
    if (routeGeneration !== generation) return
    await handleRefresh()
    if (routeGeneration !== generation) return
    showAddTemplate.value = false
    newTemplateId.value = null
    newTemplatePosition.value = null
  } catch (e: any) {
    const context = { action: 'Add template', resource: 'Device', resourceId: id }
    if (routeGeneration !== generation || !showAddTemplate.value) {
      // The dialog was closed (cancelled, or left with the old device): nothing shows its panel, so
      // the failure goes to the page panel, which names the device.
      setActionError(e, context)
      return
    }
    setAddError(e, context)
  } finally {
    if (routeGeneration === generation) addingTemplate.value = false
  }
}

async function handleRemoveTemplate(templateId: number) {
  if (!confirm('Remove this template from the device?')) return

  clearActionError()
  const id = deviceId.value
  const generation = routeGeneration
  try {
    await store.removeTemplate(id, templateId)
    if (routeGeneration !== generation) return
    await handleRefresh()
  } catch (e: any) {
    setActionError(e, { action: 'Remove template', resource: 'Device', resourceId: id })
  }
}

// True once the changes are saved. thenSend: a send follows, which reads the page again after it.
async function handleSaveOverrides(thenSend = false): Promise<boolean> {
  if (saving.value || !changed.value || !valid.value || overridesStale.value) return false
  const id = deviceId.value
  const generation = routeGeneration
  const write = ++writes
  saving.value = true
  saveErrors.value = []
  refusedKeys.value = {}
  clearActionError()
  let sent: Record<string, any> = {}
  try {
    // Taken now: what is on screen may be another device's when the answer below arrives.
    const held = overridesHeld.value
    sent = nullRemovedSecrets(overridesData.value, held, knownSchema.value)
    // The body replaces the saved one, so a change saved elsewhere since it was loaded would be lost.
    const { overrides: now } = await getDeviceOverridesNew(id)
    if (canonical(now ?? {}) !== canonical(held)) {
      if (routeGeneration !== generation) throw new Error('The saved overrides changed, so nothing was saved.')
      store.overrides = now
      void store.fetchComparison(id)
      return false
    }
    // The store holds the device on screen: the answer for one that was left must not reach it.
    if (routeGeneration !== generation) {
      await setDeviceOverridesNew(id, sent)
      wroteLate(id)
      return true
    }
    await store.saveOverrides(id, sent)
    if (routeGeneration !== generation) {
      wroteLate(id)
      return true
    }
    loadOverrides(store.overrides)
    saving.value = false
    saved.value = true
    if (!thenSend) await handleRefresh()
    return true
  } catch (e: any) {
    if (e instanceof TemplateSaveError) {
      // The server refused values the form let through. Keep the edit open and list them.
      const stillHere = routeGeneration === generation
      if (stillHere) {
        // Kept under the channel's id: the server's place in the body moves with the next edit.
        // Where a place has no id of its own, the server's path stays, which still names the field.
        saveErrors.value = e.fields.map(f => {
          const key = formErrorKey(sent, f.path)
          return key.split('.').length === f.path.split('.').length ? { ...f, path: key } : { ...f, name: f.path }
        })
        refusedKeys.value = Object.fromEntries(e.fields.map(f => [formErrorKey(sent, f.path), f.message]))
      }
      // With the list out of sight (another tab or device, or a refresh over it), say it outside the list.
      if (!stillHere || !props.shown) setActionError(e, { action: 'Save overrides', resource: 'Device', resourceId: id })
      return false
    }
    setActionError(e, { action: 'Save overrides', resource: 'Device', resourceId: id })
    return false
  } finally {
    if (write === writes) saving.value = false
  }
}

async function handleClearOverrides() {
  if (!confirm('Clear all device overrides?')) return

  clearActionError()
  const id = deviceId.value
  const generation = routeGeneration
  const write = ++writes
  saving.value = true
  try {
    await store.clearOverrides(id)
    if (routeGeneration !== generation) return
    // A confirmed discard: open changes go with the overrides.
    showForm.value = false
    saved.value = false
    discardChanges()
    saving.value = false
    await handleRefresh()
  } catch (e: any) {
    setActionError(e, { action: 'Clear overrides', resource: 'Device', resourceId: id })
  } finally {
    if (write === writes) saving.value = false
  }
}

// The end of a send: shown on the device's page, on another tab also in the app notice, and after a move to
// another device or page only there.
function report(id: number | string, generation: number, end: SendEnd) {
  const left = routeGeneration !== generation
  if (!left) {
    sending.value = false
    progress.value = ''
    sendEnd.value = end
  }
  reportLateResult(end.kind === 'success' ? 'info' : 'warning', [end.text, ...end.lines, ...end.warnings].join(' '),
    { action: 'Send to device', resource: 'Device', resourceId: id }, left)
}

// Sends what is saved here to one device, whatever the page shows meanwhile.
async function send(id: number | string, generation: number, savedFirst: boolean) {
  const here = () => routeGeneration === generation
  if (here()) {
    saved.value = false
    progress.value = savedFirst ? 'Saved here. Sending to the device...' : 'Sending to the device...'
  }
  applyStarted(id, here() ? shownDate : undefined)
  let end: SendEnd
  try {
    // The store holds the device on screen: a send to another one must not put that one into its loading state.
    end = sendAnswered(await (here() ? store.apply(id) : applyDeviceConfigNew(id)), savedFirst)
  } catch (e) {
    end = sendFailed(e, savedFirst)
  }
  report(id, generation, end)
  // A send that did not answer may have written: what is shown of the device may be old.
  if (here()) await handleRefresh()
  else {
    wroteLate(id)
    emit('changed')
  }
  // Whatever the send came to, it may have changed the device.
  void readSettingsOf(id)
}

// "Send to device".
async function handleSend() {
  if (changed.value || sending.value || deviceBeingRead.value) return
  sending.value = true
  sendEnd.value = null
  clearActionError()
  bar.value?.focus()
  await send(deviceId.value, routeGeneration, false)
}

// "Save and send to device": the send starts only after a save that worked, and goes to the device whose
// button was pressed.
async function handleSaveAndSend() {
  if (sending.value || deviceBeingRead.value) return
  const id = deviceId.value
  const generation = routeGeneration
  sending.value = true
  sendEnd.value = null
  if (!(await handleSaveOverrides(true))) {
    if (routeGeneration === generation) sending.value = false
    return
  }
  if (!deviceBusy(id)) return send(id, generation, true)
  report(id, generation, notSentWhileRead)
  if (routeGeneration === generation) await handleRefresh()
}

// The store is shared by every instance of this page. A new instance starts from an empty store, which
// also drops any answer that an earlier instance still waits for. The count makes this instance's own
// handlers stop when the page is left, so none of them touches what the next page shows.
onMounted(() => {
  store.reset()
  loadPage()
})

// A page that was left saved or sent for the device this one shows.
watch(() => lateWritesOf(deviceId.value), () => void handleRefresh())

onUnmounted(() => {
  routeGeneration++
})

// A new device id means another device: drop everything that belonged to the old one, then load
// the new one. An empty id means the route is leaving this page, so there is nothing to load.
watch(deviceId, (next, previous) => {
  if (!next || next === previous) return
  routeGeneration++
  store.reset()
  loadOverrides(null)
  showForm.value = false
  schema.value = null
  formSchema.value = null
  saving.value = false
  saved.value = false
  saveErrors.value = []
  refusedKeys.value = {}
  showAddTemplate.value = false
  addingTemplate.value = false
  newTemplateId.value = null
  newTemplatePosition.value = null
  addIdError.value = ''
  clearAddError()
  clearActionError()
  sendEnd.value = null
  sending.value = false
  progress.value = ''
  shownDate = undefined
  readingExtra.value = null
  loadPage()
})
</script>

<style scoped>
.tab { display: flex; flex-direction: column; gap: 12px; }
.toolbar { display: flex; align-items: center; gap: 8px; }
.spacer { flex: 1; }
.why { color: #92400e; font-size: 13px; }
.writes { color: #64748b; font-size: 13px; }
.warn { margin: 0; color: #92400e; font-weight: 600; font-size: 14px; text-align: right; }

.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; font-size: 14px; }
.btn:hover { background: #f8fafc; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
.btn.primary:hover { background: #1d4ed8; }

.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.state { text-align: center; color: #64748b; padding: 32px; }
.state.error { color: #b91c1c; }

.field-error { color: #b91c1c; font-size: 13px; margin-top: 4px; }

.status-card { background: #f9fafb; }
.status-row { display: flex; align-items: center; gap: 12px; margin-bottom: 8px; }
.status-label { font-weight: 600; min-width: 120px; }
.badge { padding: 4px 12px; border-radius: 999px; font-size: 13px; font-weight: 600; background: #e2e8f0; color: #334155; }
.badge.success { background: #dcfce7; color: #065f46; }
.badge.warning { background: #fef3c7; color: #92400e; }

.header-row { display: flex; align-items: center; margin-bottom: 16px; }
.header-row h2 { margin: 0; font-size: 16px; }

.empty-state { padding: 24px; text-align: center; color: #64748b; background: #f9fafb; border-radius: 6px; }

.templates-list { display: flex; flex-direction: column; gap: 8px; }
.template-item { display: flex; align-items: center; gap: 12px; padding: 12px; background: #f9fafb; border: 1px solid #e5e7eb; border-radius: 6px; }
.template-order { font-weight: 600; color: #64748b; min-width: 24px; }
.template-info { flex: 1; }
.template-name { font-weight: 600; margin-bottom: 4px; }
.template-meta { display: flex; gap: 6px; }

.pill { padding: 2px 8px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #e0e7ff; color: #3730a3; }

.btn-icon { padding: 4px 8px; border: none; background: #fee2e2; color: #991b1b; border-radius: 4px; cursor: pointer; font-size: 18px; line-height: 1; }
.btn-icon:hover { background: #fecaca; }

.editor { margin-top: 12px; }
.modal-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0,0,0,0.5); display: flex; align-items: center; justify-content: center; z-index: 1000; }
.modal { background: white; padding: 24px; border-radius: 8px; max-width: 500px; width: 90%; }
.modal h2 { margin-top: 0; }
.form-group { margin-bottom: 16px; }
.form-group label { display: block; margin-bottom: 6px; font-weight: 600; font-size: 14px; }
.form-input { width: 100%; padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-size: 14px; }
.modal-actions { display: flex; gap: 12px; justify-content: flex-end; margin-top: 16px; }
</style>
