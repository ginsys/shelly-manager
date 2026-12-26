<template>
  <div class="tab" data-testid="tab-settings">
    <div class="toolbar">
      <div class="spacer" />
      <span v-if="store.status?.pending_changes && deviceBeingRead" class="why" data-testid="apply-off-why">
        Apply Config is off until the read of the device is done.
      </span>
      <button class="btn" @click="handleRefresh" :disabled="store.loading">Refresh</button>
      <button 
        v-if="store.status?.pending_changes" 
        class="btn primary" 
        @click="handleApply"
        :disabled="store.loading || deviceBeingRead"
        :title="deviceBeingRead ? 'Off until the read of the device is done.' : undefined"
      >
        Apply Config
      </button>
    </div>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="config-action-error"
      @dismiss="clearActionError"
    />

    <div
      v-if="applyNotice"
      class="card apply-result"
      :class="applyNotice.kind"
      :data-kind="applyNotice.kind"
      data-testid="apply-result"
    >
      <span>{{ applyNotice.deviceId !== String(deviceId) ? `Device ${applyNotice.deviceId}: ` : '' }}{{ applyNotice.text }}</span>
      <button class="btn" data-testid="apply-result-dismiss" @click="applyNotice = null">Dismiss</button>
    </div>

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
        <div class="status-actions">
          <button class="btn" @click="handleVerify" :disabled="store.loading">Verify Device</button>
        </div>
      </div>

      <div v-if="store.lastVerify" class="card verify-card">
        <h3>Verification Result</h3>
        <div v-if="store.lastVerify.match" class="verify-success">
          Device configuration matches desired state
        </div>
        <div v-else class="verify-failed">
          Configuration drift detected
          <div v-if="store.lastVerify.differences" class="differences">
            <div v-for="(diff, idx) in store.lastVerify.differences" :key="idx" class="diff-item">
              <strong>{{ diff.path }}:</strong> expected <code>{{ JSON.stringify(diff.expected) }}</code>, 
              actual <code>{{ JSON.stringify(diff.actual) }}</code>
            </div>
          </div>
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
          <button v-if="store.overrides && Object.keys(store.overrides).length > 0" class="btn" @click="handleClearOverrides">Clear All</button>
          <button class="btn" @click="toggleEditOverrides">
            {{ editOverrides ? 'Cancel' : 'Edit' }}
          </button>
          <button
            v-if="editOverrides"
            class="btn primary"
            data-testid="save-overrides"
            :disabled="!overridesValid || overridesStale"
            :title="overridesStale ? 'The saved overrides changed: Cancel to load them' : overridesValid ? '' : 'Fix the invalid fields first'"
            @click="handleSaveOverrides"
          >
            Save
          </button>
        </div>
        <div v-if="(!store.overrides || Object.keys(store.overrides).length === 0) && !editOverrides" class="empty-state">
          No overrides set. Click Edit to add device-specific overrides.
        </div>
        <div v-else-if="editOverrides" class="editor">
          <p v-if="overridesStale" class="live-error" role="alert" data-testid="overrides-stale">
            The saved overrides changed while you were editing (a rollback does this). Your edit is kept, but Save is off:
            Cancel loads the saved overrides, and you can enter the edit again.
          </p>
          <ConfigEditor
            ref="overridesEditor"
            v-model="overridesData"
            v-model:valid="overridesValid"
            v-model:draft="overridesDraft"
            :held="overridesHeld"
            :server-errors="refusedKeys"
            :device-id="deviceId"
            :inherited="store.inherited"
            :sources="store.inheritedSources"
          />
          <ul v-if="saveErrors.length > 0" class="save-errors" data-testid="override-save-errors">
            <li v-for="err in saveErrors" :key="err.path"><code>{{ err.path }}</code>: {{ err.message }}</li>
          </ul>
        </div>
        <ConfigView v-else :config="store.overrides" />
      </div>

      <div class="card">
        <div class="header-row">
          <h2>Desired Configuration</h2>
          <div class="spacer" />
          <button class="btn" @click="showSources = !showSources">
            {{ showSources ? 'Hide Sources' : 'Show Sources' }}
          </button>
          <button class="btn" @click="showRawJson = !showRawJson">
            {{ showRawJson ? 'Structured View' : 'Raw JSON' }}
          </button>
        </div>
        <div v-if="!store.desiredConfig" class="empty-state">
          No configuration computed. Add templates or overrides above.
        </div>
        <pre v-else-if="showRawJson" class="code-view">{{ JSON.stringify(store.desiredConfig, null, 2) }}</pre>
        <ConfigView 
          v-else 
          :config="store.desiredConfig" 
          :sources="showSources ? store.sources : undefined"
          :show-source-badges="showSources"
          :expand-all="true"
        />
      </div>
    </template>

    <!-- The last reading of the device. Own state, so a refresh of the page above neither hides it nor
         closes what is open in it. Keyed by device: a late answer for the device shown before reaches a
         card that is gone. -->
    <DeviceReadingCard
      :key="String(deviceId)"
      ref="readingCard"
      :device-id="deviceId"
      :read-busy="!!lastRead?.busy"
      :read-error="lastRead?.failed ? lastRead.reason : undefined"
      :apply-note="shownAfterApply?.note"
      :apply-busy="shownAfterApply?.busy"
      @read="handleRead"
      @shown="handleShown"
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
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import ConfigView from '@/components/config/ConfigView.vue'
import ConfigEditor from '@/components/config/ConfigEditor.vue'
import DeviceReadingCard from '@/components/config/DeviceReadingCard.vue'
import { afterApply, applyStarted, deviceBusy, readingShown, readSettingsOf, settingsReads } from '@/components/devices/settingsReads'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import { useError } from '@/composables/useError'
import { usePageError, useLateResult } from '@/composables/useNotice'
import { formErrorKey, isSettings, nullRemovedSecrets } from '@/utils/config-form'
import { TemplateSaveError, type FieldError } from '@/api/templates'

const route = useRoute()
const store = useDeviceConfigNewStore()
// False while the device page shows another tab: this one stays, out of sight.
const props = withDefaults(defineProps<{ shown?: boolean }>(), { shown: true })

// Follows the route: the router reuses this component when the address changes from one device
// to another, and every save, apply and template change below must target the device on screen.
const deviceId = computed<number | string>(() => route.params.id as string)
const editOverrides = ref(false)
const overridesEditor = ref<InstanceType<typeof ConfigEditor> | null>(null)
const overridesValid = ref(true)
const overridesData = ref<Record<string, any>>({})
// Fields the server refused on the last Save, as the template page lists them.
const saveErrors = ref<FieldError[]>([])
// The same refusals keyed for the form, by relay id, against the body that was sent: the server names
// a list item by its position in that body. They live here because the editor is removed and
// re-created while the page loads, and an edit made since must not move them to another item.
const refusedKeys = ref<Record<string, string>>({})
// The overrides as they were saved, which the editor's required-field guard reads. The editor is
// removed and re-created while the page loads (Verify Device does it), so it lives here, beside the
// body it describes. Only a load of the overrides sets it; no edit does.
const overridesHeld = ref<Record<string, any>>({})
// Text in the editor's JSON view that does not parse yet (ginsys/shelly-manager#858). It lives here for the same
// reason. The editor empties it when the text parses or a form edit rewrites it; a load of the overrides (Cancel,
// Clear All, another device) drops it too.
const overridesDraft = ref<string | null>(null)
const showSources = ref(false)
const showRawJson = ref(false)
const showAddTemplate = ref(false)
const newTemplateId = ref<number | null>(null)
const newTemplatePosition = ref<number | null>(null)
const readingCard = ref<InstanceType<typeof DeviceReadingCard> | null>(null)

// changed: what is desired, or what the device has, may differ now. editing: the overrides editor is open.
const emit = defineEmits<{ changed: []; editing: [open: boolean] }>()
watch(editOverrides, (open) => emit('editing', open))
// A rollback on the History tab can change the stored row this tab shows.
defineExpose({ reloadReading: () => readingCard.value?.load() })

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
// What the last apply came to. It is a result, not an error: an unconfirmed apply is neither a
// failure nor a success, so it has its own card and does not go through ErrorDisplay.
type ApplyNotice = { kind: 'success' | 'unconfirmed' | 'failed'; deviceId: string; text: string }
const applyNotice = ref<ApplyNotice | null>(null)
const reportLateResult = useLateResult(() => !props.shown)

function loadOverrides(body: Record<string, any> | null | undefined) {
  overridesData.value = JSON.parse(JSON.stringify(body || {}))
  overridesHeld.value = JSON.parse(JSON.stringify(body || {}))
  overridesDraft.value = null
}

// A refresh never rewrites an open edit (ginsys/shelly-manager#855). With the editor closed the buffer is
// the saved overrides, and every change of the store lands here. Cancel, Save, Clear All and a device change
// load for themselves, so none of them depends on this watch.
watch(() => store.overrides, (newOverrides) => {
  if (!editOverrides.value) loadOverrides(newOverrides)
}, { immediate: true, deep: true })

// The saved overrides differ from the ones this edit started from, so a Save would overwrite them. It sees a
// change this page has read, not one made elsewhere or one whose refresh failed. Key order is ignored by sorting
// the keys. `canonicalize` in utils/jcs.ts is not used: it throws on a lone surrogate, a depth over 64 and an
// undefined member, and a throw inside a computed would break the page.
const canonical = (v: unknown) =>
  JSON.stringify(v, (_k, x) => (isSettings(x) ? Object.fromEntries(Object.keys(x).sort().map((k) => [k, x[k]])) : x))
const overridesStale = computed(() => editOverrides.value && canonical(store.overrides ?? {}) !== canonical(overridesHeld.value))

// Cancel throws the edit away: the body and the memory go back to the saved overrides, so the next
// Edit starts clean and a key reset in the abandoned edit blocks nothing.
function toggleEditOverrides() {
  saveErrors.value = []
  refusedKeys.value = {}
  if (editOverrides.value) loadOverrides(store.overrides)
  editOverrides.value = !editOverrides.value
}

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

// The reads of this device, whoever asked for them, and what an apply left to read. Both are kept outside the
// page (components/devices/settingsReads.ts).
const lastRead = computed(() => settingsReads.value[deviceId.value])
const shownAfterApply = computed(() => afterApply.value[deviceId.value])
// No apply while the shown device is read.
const deviceBeingRead = computed(() => deviceBusy(deviceId.value))

// A read that ends is shown here.
watch(lastRead, (now) => {
  if (now && !now.busy && !now.failed) void readingCard.value?.load(now.row)
})

// The date of the reading the card shows.
let shownDate: string | null | undefined
function handleShown(date: string | null) {
  shownDate = date
  readingShown(deviceId.value, date)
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

async function handleSaveOverrides() {
  if (!overridesValid.value || overridesStale.value) return
  const id = deviceId.value
  const generation = routeGeneration
  saveErrors.value = []
  refusedKeys.value = {}
  clearActionError()
  let sent: Record<string, any> = {}
  try {
    sent = nullRemovedSecrets(overridesData.value, overridesHeld.value, overridesEditor.value?.schema)
    await store.saveOverrides(id, sent)
    if (routeGeneration !== generation) return
    editOverrides.value = false
    loadOverrides(store.overrides)
    await handleRefresh()
  } catch (e: any) {
    if (e instanceof TemplateSaveError) {
      // The server refused values the form let through. Keep the edit open and list them.
      const stillHere = routeGeneration === generation
      if (stillHere) {
        saveErrors.value = e.fields
        refusedKeys.value = Object.fromEntries(e.fields.map(f => [formErrorKey(sent, f.path), f.message]))
      }
      // With the list out of sight (another tab or device, or a refresh over it), say it outside the list.
      if (!stillHere || !props.shown || store.loading || store.error) setActionError(e, { action: 'Save overrides', resource: 'Device', resourceId: id })
      return
    }
    setActionError(e, { action: 'Save overrides', resource: 'Device', resourceId: id })
  }
}

async function handleClearOverrides() {
  if (!confirm('Clear all device overrides?')) return

  clearActionError()
  const id = deviceId.value
  const generation = routeGeneration
  try {
    await store.clearOverrides(id)
    if (routeGeneration !== generation) return
    // A confirmed discard: an open edit goes with the overrides.
    saveErrors.value = []
    refusedKeys.value = {}
    editOverrides.value = false
    loadOverrides(store.overrides)
    await handleRefresh()
  } catch (e: any) {
    setActionError(e, { action: 'Clear overrides', resource: 'Device', resourceId: id })
  }
}

async function handleApply() {
  if (!confirm('Apply this configuration to the device? This will modify the physical device.')) return

  clearActionError()
  applyNotice.value = null
  const id = deviceId.value
  const generation = routeGeneration
  applyStarted(id, shownDate)
  try {
    const result = await store.apply(id)
    let outcome: ApplyNotice
    if (result.unconfirmed) {
      // A Wi-Fi network change that the device stopped answering after. Not a failure and not a
      // success: the device stays pending until a later read confirms it.
      outcome = {
        kind: 'unconfirmed',
        deviceId: String(id),
        text:
          'Applied, unconfirmed: the device may have changed network and has not answered since. ' +
          'Find the device on its new network, then verify it.',
      }
    } else if (result.success) {
      outcome = {
        kind: 'success',
        deviceId: String(id),
        text: `Applied successfully. ${result.applied_count} field(s) updated.`,
      }
    } else {
      outcome = {
        kind: 'failed',
        deviceId: String(id),
        text: `Apply completed with errors. ${result.failed_count} field(s) failed.`,
      }
    }
    applyNotice.value = outcome
    // Apply changes a physical device: after the user left the page the card is gone, so the app
    // notice says what it came to (ginsys/shelly-manager#660).
    reportLateResult(outcome.kind === 'success' ? 'info' : 'warning', outcome.text, {
      action: 'Apply configuration',
      resource: 'Device',
      resourceId: id,
    })
    if (routeGeneration !== generation) return
    await handleRefresh()
  } catch (e: any) {
    setActionError(e, { action: 'Apply configuration', resource: 'Device', resourceId: id })
    // An apply that did not answer may have written: the difference shown above may be old.
    emit('changed')
  } finally {
    // Whatever the apply came to, it may have changed the device.
    void readSettingsOf(id)
  }
}

async function handleVerify() {
  clearActionError()
  const id = deviceId.value
  try {
    await store.verify(id)
  } catch (e: any) {
    setActionError(e, { action: 'Verify device', resource: 'Device', resourceId: id })
  }
}

// The store is shared by every instance of this page. A new instance starts from an empty store, which
// also drops any answer that an earlier instance still waits for. The count makes this instance's own
// handlers stop when the page is left, so none of them touches what the next page shows.
onMounted(() => {
  store.reset()
  loadPage()
})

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
  editOverrides.value = false
  showAddTemplate.value = false
  addingTemplate.value = false
  newTemplateId.value = null
  newTemplatePosition.value = null
  addIdError.value = ''
  clearAddError()
  clearActionError()
  applyNotice.value = null
  shownDate = undefined
  loadPage()
})
</script>

<style scoped>
.tab { display: flex; flex-direction: column; gap: 12px; }
.toolbar { display: flex; align-items: center; gap: 8px; }
.spacer { flex: 1; }
.why { color: #92400e; font-size: 13px; }

.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; font-size: 14px; }
.btn:hover { background: #f8fafc; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
.btn.primary:hover { background: #1d4ed8; }

.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.state { text-align: center; color: #64748b; padding: 32px; }
.state.error { color: #b91c1c; }

.apply-result { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.apply-result.success { background: #f0fdf4; border-color: #86efac; color: #166534; }
.apply-result.unconfirmed { background: #fffbeb; border-color: #fcd34d; color: #92400e; }
.apply-result.failed { background: #fef2f2; border-color: #fca5a5; color: #991b1b; }
.field-error { color: #b91c1c; font-size: 13px; margin-top: 4px; }

.status-card { background: #f9fafb; }
.status-row { display: flex; align-items: center; gap: 12px; margin-bottom: 8px; }
.status-label { font-weight: 600; min-width: 120px; }
.status-actions { margin-top: 12px; display: flex; gap: 8px; }

.badge { padding: 4px 12px; border-radius: 999px; font-size: 13px; font-weight: 600; background: #e2e8f0; color: #334155; }
.badge.success { background: #dcfce7; color: #065f46; }
.badge.warning { background: #fef3c7; color: #92400e; }

.verify-card h3 { margin: 0 0 12px 0; }
.verify-success { padding: 12px; background: #dcfce7; color: #065f46; border-radius: 6px; }
.verify-failed { padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.differences { margin-top: 12px; }
.diff-item { padding: 8px; background: #fff; border: 1px solid #fecaca; border-radius: 4px; margin-bottom: 6px; font-size: 13px; }
.diff-item code { background: #fef2f2; padding: 2px 4px; border-radius: 3px; }

.header-row { display: flex; align-items: center; margin-bottom: 16px; }
.header-row h2 { margin: 0; font-size: 16px; }

.live-error { padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }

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
.save-errors { margin: 8px 0 0; padding: 8px 12px 8px 28px; background: #fee2e2; color: #991b1b; border-radius: 6px; font-size: 13px; }
.code-textarea { width: 100%; padding: 12px; border: 1px solid #cbd5e1; border-radius: 6px; font-family: ui-monospace, monospace; font-size: 13px; resize: vertical; }
.code-view { background: #f8fafc; padding: 12px; border-radius: 6px; overflow-x: auto; font-family: ui-monospace, monospace; font-size: 13px; margin: 0; }

.sources-view { display: flex; flex-direction: column; gap: 8px; }
.source-item { display: flex; align-items: center; gap: 12px; padding: 8px; background: #f9fafb; border-radius: 4px; }
.source-path { font-weight: 600; font-size: 13px; font-family: ui-monospace, monospace; }
.source-badge { padding: 2px 8px; border-radius: 999px; font-size: 12px; background: #dbeafe; color: #1e40af; }

.modal-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0,0,0,0.5); display: flex; align-items: center; justify-content: center; z-index: 1000; }
.modal { background: white; padding: 24px; border-radius: 8px; max-width: 500px; width: 90%; }
.modal h2 { margin-top: 0; }
.form-group { margin-bottom: 16px; }
.form-group label { display: block; margin-bottom: 6px; font-weight: 600; font-size: 14px; }
.form-input { width: 100%; padding: 8px 12px; border: 1px solid #d1d5db; border-radius: 6px; font-size: 14px; }
.modal-actions { display: flex; gap: 12px; justify-content: flex-end; margin-top: 16px; }
</style>
