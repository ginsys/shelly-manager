<template>
  <div class="page">
    <div class="toolbar">
      <router-link class="btn" to="/templates">← Back</router-link>
      <h1 class="title">{{ template?.name || 'Template' }}</h1>
      <div class="spacer" />
      <button v-if="!editMode" class="btn primary" :disabled="busy || error !== null" @click="enterEdit">Edit</button>
      <button v-else class="btn" @click="cancelEdit">Cancel</button>
      <button v-if="editMode" class="btn primary" data-testid="save-template" :disabled="!configValid || busy" @click="handleSave">
        Save
      </button>
    </div>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="template-action-error"
      @dismiss="clearActionError"
    />

    <div v-if="loading" class="card state">Loading...</div>
    <div v-else-if="error" class="card state error">
      {{ error }}
      <button class="btn" data-testid="retry-load" :disabled="busy" @click="load">Retry</button>
    </div>

    <div v-else-if="template" class="content">
      <div class="card">
        <div class="header-row">
          <h2 class="h2">Template</h2>
          <div class="spacer" />
          <button class="btn danger" :disabled="busy" @click="handleDelete">Delete</button>
        </div>

        <div class="info-grid">
          <div class="info-item">
            <label>Name</label>
            <input v-if="editMode" v-model="edit.name" class="form-input" />
            <span v-else>{{ template.name }}</span>
          </div>
          <!-- The update API keeps the scope and the device type, so they are not editable here. -->
          <div class="info-item which" data-testid="which-devices">
            <span>Which devices can take it: {{ whichDevices }}</span>
          </div>
          <div class="info-item full">
            <label>Description</label>
            <textarea v-if="editMode" v-model="edit.description" class="form-input" rows="2" />
            <span v-else>{{ template.description || '-' }}</span>
          </div>
          <div class="info-item">
            <label>Updated</label>
            <span>{{ formatDate(template.updated_at) }}</span>
          </div>
          <div class="info-item">
            <label>Secrets</label>
            <span v-if="lostFields.length > 0" class="pill warning" data-testid="secrets-lost">to enter again</span>
            <span v-else-if="hasSecrets(template)" class="pill warning">has secrets</span>
            <span v-else class="pill">none</span>
            <span v-if="lostFailed" role="alert" data-testid="lost-unknown">
              Could not check which passwords are missing here.
            </span>
          </div>
        </div>
      </div>

      <!-- Of the saved template, so not beside a form that changes it. -->
      <div v-if="forSetup && !editMode" class="card" data-testid="every-device">
        <h2 class="h2">Every device</h2>
        <template v-if="template.every_device">
          <p v-if="template.every_device.check_failed">
            {{ everyDeviceMark(template.every_device) }}: {{ template.every_device.check_failed }}.
          </p>
          <p v-else>{{ everyDeviceMark(template.every_device) }}.</p>
          <ul v-if="template.every_device.refused.length > 0 || template.every_device.left_out?.length">
            <li v-for="refusal in template.every_device.refused" :key="refusal.path">{{ everyDeviceLine(refusal) }}</li>
            <li v-for="left in template.every_device.left_out" :key="left.name" data-testid="left-out">{{ everyDeviceLeftOutLine(left) }}</li>
          </ul>
        </template>
        <p v-if="baseState" data-testid="base-state">{{ baseState }}</p>
        <!-- In the markup: in a script string, its last words read as a component's template text. -->
        <p v-else-if="template.base_refused" data-testid="base-state">Cannot be the base template:</p>
        <ul v-if="template.base_refused" data-testid="base-refused">
          <li v-for="reason in template.base_refused" :key="reason">{{ reason }}</li>
        </ul>
        <p v-if="moved" data-testid="base-moved">{{ moved }}</p>
        <p class="hint" data-testid="base-note">
          Searches, checks and reads of a device try the login of the base template. A session that sets up new devices
          chooses this template first: it gives them its Wi-Fi, and the rest of its settings once they joined.
        </p>
        <button v-if="template.base_template" class="btn" data-testid="stop-base" :disabled="busy" @click="stopBase">
          Stop using as base template
        </button>
        <button v-else class="btn" data-testid="use-base" :disabled="busy || !!template.base_refused" @click="useAsBase">
          Use as base template
        </button>
      </div>

      <div class="card">
        <div class="header-row">
          <h2 class="h2">Config</h2>
          <div class="spacer" />
          <button v-if="!editMode" class="btn" @click="showRawJson = !showRawJson">
            {{ showRawJson ? 'Structured View' : 'Raw JSON' }}
          </button>
          <button class="btn" :disabled="busy" @click="copyConfig">Copy</button>
        </div>

        <template v-if="editMode">
          <div v-if="schemaTarget === null" class="hint">
            This template is for one model but names no model, so no form exists for it.
          </div>
          <ConfigEditor
            v-else
            v-model="configBody"
            v-model:valid="configValid"
            :device-type="schemaTarget?.deviceType"
            :scope="schemaTarget?.scope"
            :inherited="savedSecrets"
            :lost="lostFields"
            layer
          />
          <ul v-if="saveErrors.length > 0" class="save-errors" data-testid="template-save-errors">
            <li v-for="err in saveErrors" :key="err.path"><code>{{ err.path }}</code>: {{ err.message }}</li>
          </ul>
        </template>
        <textarea v-else-if="showRawJson" :value="shownJson" class="code" rows="18" readonly spellcheck="false" />
        <ConfigView v-else :config="template?.config || {}" :expand-all="true" />
        <div v-if="lastAffectedDevices !== null" class="hint">
          Update impacts ~{{ lastAffectedDevices }} devices.
        </div>
      </div>

    </div>

    <!-- Outside the states above: a refresh after a save must not remount it while it assigns. -->
    <TemplateDevices
      v-if="template"
      v-show="!loading && !error"
      :template-id="template.id"
      :device-type="template.device_type"
      :revision="reads"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  deleteTemplate,
  getTemplate,
  listDeviceTypes,
  markBaseTemplate,
  unmarkBaseTemplate,
  updateTemplate,
  TemplateSaveError,
  type ConfigTemplate,
  type DeviceTypeInfo,
  type FieldError,
  type TemplateScope,
} from '@/api/templates'
import ConfigEditor from '@/components/config/ConfigEditor.vue'
import ConfigView from '@/components/config/ConfigView.vue'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import TemplateDevices from '@/components/templates/TemplateDevices.vue'
import { usePageError, useLateFailure } from '@/composables/useNotice'
import { useLostFields } from '@/composables/useLostFields'
import { clone, LOST_MARK, sameValue, savedSecretBaseline, templateSchemaTarget, type ConfigBody } from '@/utils/config-form'
import { everyDeviceLeftOutLine, everyDeviceLine, everyDeviceMark } from '@/utils/everyDevice'

const route = useRoute()
const router = useRouter()

const template = ref<ConfigTemplate | null>(null)
// Counts the reads of the template that worked. The device list reads again after each.
const reads = ref(0)
const loading = ref(false)
const error = ref<string | null>(null)

const editMode = ref(false)
const edit = ref<{ name: string; description?: string; scope: TemplateScope; device_type?: string }>({
  name: '',
  description: '',
  scope: 'global',
  device_type: '',
})

const configJson = ref<string>('{}')
// The text the page prints: no mark stands where a value is lost. Copy takes configJson, the config as it is.
const shownJson = computed(() => JSON.stringify(
  JSON.parse(configJson.value), (_, value) => (value === LOST_MARK ? 'Not saved here.' : value), 2))
const showRawJson = ref(false)
const configBody = ref<ConfigBody>({})
const configValid = ref(true)
const saveErrors = ref<FieldError[]>([])
const schemaTarget = computed(() => templateSchemaTarget(template.value?.scope, template.value?.device_type))
const lastAffectedDevices = ref<number | null>(null)
// The names of the models, read for a template of one model. Without them its code shows.
const deviceTypes = ref<DeviceTypeInfo[]>([])
const whichDevices = computed(() => {
  const t = template.value
  if (t?.scope !== 'device_type') return 'All models'
  return deviceTypes.value.find((m) => m.device_type === t.device_type)?.name || t.device_type || 'One model'
})
// The body the template had when Edit opened. It is the same until the form changes it.
const configUntouched = computed(() =>
  template.value !== null && sameValue(configBody.value, template.value.config || {}))
// The saved passwords show as a mask. While the body is untouched the update leaves the config
// out; a changed body that leaves a password out keeps it, because the server keeps a password the
// body omits. A template is a layer: no field is required for being incomplete.
const savedSecrets = computed(() => (template.value ? savedSecretBaseline(template.value) : null))
const { fields: lostFields, failed: lostFailed, read: readLost } =
  useLostFields('template', () => route.params.id as string)

// What a failed action says, in one panel.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError()
const reportLate = useLateFailure()

// Which template had the base template mark before this one, after a press that moved it.
const moved = ref('')

// A new action starts: the outcome of the one before it is obsolete.
function startAction() {
  clearActionError()
  moved.value = ''
}

function reportFailure(e: unknown, action: string) {
  setActionError(e, { action, resource: 'Template' })
}

function formatDate(iso: string) {
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

function hasSecrets(t: ConfigTemplate) {
  return Boolean(t.has_wifi_password || t.has_mqtt_password || t.has_auth_password)
}

async function load() {
  loading.value = true
  error.value = null

  try {
    const id = route.params.id as string
    // Here, so that the read after a save is the same one.
    void readLost()
    template.value = await getTemplate(id)
    reads.value++
    if (template.value.scope === 'device_type') {
      // Not awaited: the page does not wait for a name.
      void listDeviceTypes().then((list) => { deviceTypes.value = list }).catch(() => {})
    }
    configJson.value = JSON.stringify(template.value.config || {}, null, 2)

    edit.value = {
      name: template.value.name,
      description: template.value.description || '',
      scope: (template.value.scope as TemplateScope) || 'global',
      device_type: template.value.device_type || '',
    }
  } catch (e: any) {
    error.value = e?.message || 'Failed to load template'
    // A save that worked and whose refresh failed leaves the page showing this error. A user who left
    // the page never sees it: then the app notice says it.
    reportLate(e, { action: 'Load template', resource: 'Template' })
  } finally {
    loading.value = false
  }
}

// The number of the edit that is open now. It changes when an edit starts or is cancelled. A save
// keeps the number it started with and writes edit state (the error list, leaving edit mode) only
// if the number is still the same, because the answer of a cancelled edit belongs to nobody.
let editSession = 0

// True from the Save click until the save and the refresh after it have settled.
const saving = ref(false)

// Busy while a save runs or the page loads. Then nothing starts or copies the template: Save, Edit,
// Delete and Copy are off, and Cancel is the only action left. A new edit or a copy would take the
// config the page holds, and the refresh then replaces it. The device list below stays in use: it
// reads no template body from this page.
const busy = computed(() => saving.value || loading.value)

function enterEdit() {
  // After a failed load or refresh the page shows an error and not the template, and holds a copy
  // that may be older than the server's, so no edit starts from it.
  if (!template.value || busy.value || error.value !== null) return
  editSession++
  configBody.value = clone(template.value.config || {})
  saveErrors.value = []
  editMode.value = true
  lastAffectedDevices.value = null
}

function cancelEdit() {
  editSession++
  if (!template.value) {
    editMode.value = false
    return
  }

  editMode.value = false
  edit.value = {
    name: template.value.name,
    description: template.value.description || '',
    scope: (template.value.scope as TemplateScope) || 'global',
    device_type: template.value.device_type || '',
  }
  configJson.value = JSON.stringify(template.value.config || {}, null, 2)
  lastAffectedDevices.value = null
}

async function handleSave() {
  if (!template.value || !configValid.value || busy.value) return
  const parsedConfig = clone(configBody.value)
  const session = editSession
  startAction()
  saveErrors.value = []
  saving.value = true

  try {
    // An untouched config is left out of the update: the server keeps the stored one, and the
    // body shown here has no saved passwords in it.
    const result = await updateTemplate(template.value.id, {
      name: edit.value.name,
      description: edit.value.description,
      ...(configUntouched.value ? {} : { config: parsedConfig }),
    })

    if (session !== editSession) {
      // The edit was cancelled while the save ran. No edit can have started since (Edit is off
      // while saving), so the page shows what the server holds now.
      await load()
      return
    }
    lastAffectedDevices.value = result.affected_devices ?? null
    editMode.value = false
    await load()
  } catch (e: any) {
    if (e instanceof TemplateSaveError) {
      if (session === editSession) {
        saveErrors.value = e.fields
        // The field list is part of the edit form. Where the form is gone, the notice says it.
        reportLate(e, { action: 'Save template', resource: 'Template' })
      } else {
        // The edit was cancelled, so no form shows the fields: the page panel does.
        reportFailure(e, 'Save template')
      }
      return
    }
    reportFailure(e, 'Save template')
  } finally {
    saving.value = false
  }
}

// The card of what setting up devices takes from the template. A template for one model has none.
const forSetup = computed(() => {
  const t = template.value
  return Boolean(t && t.scope !== 'device_type' && (t.every_device || t.base_refused || t.base_template))
})

const baseState = computed(() => {
  if (!template.value?.base_template) return ''
  return template.value.base_refused ? 'This is the base template, but it can no longer be one:' : 'This is the base template.'
})

// One press sets or takes off the mark. The page then reads the template again, after a refusal too:
// the server judged what is stored, which the card may not show. Nothing is read for a person who has
// left the page.
async function changeBase(change: (t: ConfigTemplate) => Promise<void>, action: string) {
  if (!template.value || busy.value) return
  const shown = route.path
  startAction()
  saving.value = true
  try {
    await change(template.value).catch(e => reportFailure(e, action))
    if (route.path === shown) await load()
  } finally {
    saving.value = false
  }
}

function useAsBase() {
  return changeBase(async (t) => {
    const { previous } = await markBaseTemplate(t.id)
    if (previous) moved.value = `Base template: ${t.name}. It was ${previous}.`
  }, 'Use as base template')
}

function stopBase() {
  return changeBase(t => unmarkBaseTemplate(t.id), 'Stop using as base template')
}

async function handleDelete() {
  if (!template.value || busy.value) return
  const marked = template.value.base_template ? ' It is the base template.' : ''
  if (!confirm(`Delete this template?${marked}`)) return
  startAction()

  try {
    await deleteTemplate(template.value.id)
    await router.push('/templates')
  } catch (e) {
    reportFailure(e, 'Delete template')
  }
}

async function copyConfig() {
  if (busy.value) return
  startAction()
  try {
    // In edit mode the body being edited is the config on screen, not the saved one.
    const text = editMode.value ? JSON.stringify(configBody.value, null, 2) : configJson.value
    await navigator.clipboard.writeText(text)
  } catch {
    reportFailure(new Error('The browser did not allow copying to the clipboard'), 'Copy config')
  }
}

onMounted(() => {
  load()
})
</script>

<style scoped>
.page { display: flex; flex-direction: column; gap: 12px; padding: 16px; }
.toolbar { display: flex; align-items: center; gap: 8px; }
.title { font-size: 20px; margin: 0; }
.spacer { flex: 1; }

.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; text-decoration: none; color: inherit; }
.btn.primary { background: #2563eb; border-color: #2563eb; color: #fff; }
.btn.danger { border-color: #fecaca; color: #b91c1c; }

.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; padding: 12px; }
.state { color: #64748b; }
.state.error { color: #b91c1c; background: #fee2e2; border-color: #fecaca; }

.h2 { margin: 0; font-size: 16px; }
.header-row { display: flex; align-items: center; gap: 8px; margin-bottom: 10px; }

.info-grid { display: grid; grid-template-columns: 1fr 1fr 1fr; gap: 12px; }
.info-item { display: flex; flex-direction: column; gap: 6px; }
.info-item.full { grid-column: 1 / -1; }
.info-item.which { grid-column: span 2; align-self: end; }

label { font-size: 12px; color: #64748b; }
.form-input { padding: 8px 10px; border: 1px solid #d1d5db; border-radius: 8px; font-size: 14px; }

.pill { display: inline-flex; padding: 2px 8px; border-radius: 999px; background: #f1f5f9; color: #334155; font-size: 12px; width: fit-content; }
.pill.warning { background: #fef3c7; color: #92400e; }

.code { width: 100%; padding: 10px; border: 1px solid #d1d5db; border-radius: 8px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 13px; }

.hint { font-size: 12px; color: #64748b; margin-top: 8px; }
.save-errors { margin: 8px 0 0; padding: 8px 12px 8px 28px; background: #fee2e2; color: #991b1b; border-radius: 6px; font-size: 13px; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
