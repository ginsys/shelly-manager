<template>
  <div class="modal-overlay" data-testid="from-import-dialog" @click.self="close">
    <div class="modal" role="dialog" aria-modal="true" aria-labelledby="from-import-title">
      <h2 id="from-import-title">{{ title ?? 'Create template from this import' }}</h2>

      <p v-if="loading" class="hint" role="status" data-testid="from-import-loading">
        Reading the imported configuration...
      </p>
      <p v-else-if="loadError" class="save-error" role="alert" data-testid="from-import-load-error">
        {{ loadError }}
      </p>

      <div v-else-if="created" class="saved" data-testid="from-import-saved">
        <p role="status">Template saved.</p>
        <router-link :to="{ name: 'template-detail', params: { id: created.id } }" data-testid="from-import-open">
          Open "{{ created.name }}"
        </router-link>
      </div>

      <template v-else>
        <p v-if="sections.length === 0" class="hint" data-testid="from-import-empty">
          Nothing in this import can go into a template for this model.
        </p>
        <fieldset v-else class="sections">
          <legend>Sections to keep</legend>
          <label v-for="s in sections" :key="s" class="check">
            <input v-model="ticked" type="checkbox" :value="s" :data-testid="`section-${s}`" />
            {{ s }}
            <span v-if="counts?.[s]" class="differs" :data-testid="`section-differing-${s}`">
              ({{ counts[s] }} {{ common?.leftOut ? 'left out' : 'differ' }})
            </span>
          </label>
        </fieldset>
        <p v-if="sections.some((s) => counts?.[s])" class="hint" data-testid="from-import-partial">
          <template v-if="common?.leftOut">A section with a count is saved without the settings the devices do not all share.</template>
          <template v-else>A section marked "differ" is saved without the values the devices disagree on.</template>
        </p>

        <p class="hint" data-testid="from-import-left-out">
          Left out: {{ PER_DEVICE_NOTE }}<template v-if="body.notOffered.length > 0">;
            values this form does not offer ({{ body.notOffered.join(', ') }})</template><template v-if="body.cannotWrite.length > 0">;
            settings Apply cannot write, or can write only in part ({{ body.cannotWrite.join(', ') }})</template><template v-if="body.omittedSecrets.length > 0">;
            secrets ({{ body.omittedSecrets.join(', ') }}). Set a secret on the template page after saving.</template>
        </p>

        <div class="form-grid">
          <div class="form-group">
            <label for="from-import-name">Name</label>
            <input id="from-import-name" v-model="name" type="text" class="form-input" data-testid="from-import-name" />
          </div>
          <div class="form-group">
            <label for="from-import-scope">Which devices can take it?</label>
            <select id="from-import-scope" v-model="scope" class="form-input" data-testid="from-import-scope">
              <option value="global">All models</option>
              <option v-if="model" value="device_type">One model ({{ modelName }})</option>
            </select>
            <div class="hint" data-testid="from-import-scope-hint">
              You choose the devices yourself after the save. This choice cannot be changed later.
            </div>
          </div>
          <div class="form-group full">
            <label for="from-import-description">Description</label>
            <textarea id="from-import-description" v-model="description" class="form-input" rows="2" />
          </div>
        </div>
      </template>

      <ul v-if="fieldErrors.length > 0" class="save-errors" data-testid="from-import-field-errors">
        <li v-for="err in fieldErrors" :key="err.path"><code>{{ err.path }}</code>: {{ err.message }}</li>
      </ul>
      <p v-if="saveError" class="save-error" role="alert" data-testid="from-import-save-error">{{ saveError }}</p>

      <div class="modal-actions">
        <button class="btn" data-testid="from-import-cancel" :disabled="saving" @click="close">
          {{ created ? 'Close' : 'Cancel' }}
        </button>
        <button v-if="!created" class="btn primary" data-testid="from-import-save" :disabled="!canSave" @click="save">
          Save
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useLateFailure, useLateResult } from '@/composables/useNotice'
import { getTypedDeviceConfig } from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import {
  createTemplate,
  listDeviceTypes,
  TemplateSaveError,
  type ConfigTemplate,
  type FieldError,
} from '@/api/templates'
import { PER_DEVICE_NOTE, buildTemplateBody, defaultTicked, importSections } from '@/utils/templateFromImport'

// A dialog for one device's import reads the device. With `common` (the settings that several devices share,
// already free of secrets and per-device values) it reads none: the settings, the model that all the devices
// have (empty for a mix) and the number of values left out per section are given. `leftOut` counts the
// listed settings per section and is shown instead; `formDeviceId` names a compared device whose form
// belongs to all of them.
const props = defineProps<{
  deviceId?: number | string
  common?: {
    typed: Record<string, any>
    deviceType: string
    differing?: Record<string, number>
    leftOut?: Record<string, number>
    formDeviceId?: number
  }
  title?: string
}>()
const emit = defineEmits<{ close: [] }>()

const counts = computed(() => props.common?.leftOut ?? props.common?.differing)

// The form of the compared devices: the named device's, else their one model's, else that of a template
// for all devices.
function commonSchema(common: NonNullable<typeof props.common>) {
  if (common.formDeviceId) return getConfigSchema(undefined, common.formDeviceId)
  if (common.deviceType) return getConfigSchema(common.deviceType, undefined, undefined)
  return getConfigSchema(undefined, undefined, 'global')
}

const reportLate = useLateFailure()
const reportLateResult = useLateResult()
// A save that ends after the user left the page has no form to show it in, and what the form or the answer
// holds then (a name, field reasons) may be stale, so the app notice says only whether it went through.
const LATE = { action: 'Create template', resource: 'Template' }
const SAVED = 'Template saved. Find it on the Templates page.'

const loading = ref(true)
const loadError = ref('')
const typed = ref<Record<string, any>>({})
const schema = ref<ConfigSchema | null>(null)
const sections = ref<string[]>([])
const ticked = ref<string[]>([])
// The model a device-type template can name: the one the server built the device's schema for, when
// the server lists it as a supported type. Empty gives only an all-devices template.
const model = ref('')
const modelName = ref('')

const name = ref('')
const description = ref('')
const scope = ref<'global' | 'device_type'>('global')
const saving = ref(false)
// The template once it is saved: the dialog then shows the result and a link to it, and goes nowhere by itself.
const created = ref<ConfigTemplate | null>(null)
const saveError = ref('')
const fieldErrors = ref<FieldError[]>([])

// An answer that arrives after the dialog closed belongs to nobody.
let alive = true
onUnmounted(() => {
  alive = false
})

const body = computed(() =>
  schema.value
    ? buildTemplateBody(typed.value, schema.value, ticked.value)
    : { config: {}, omittedSecrets: [], leftOut: [], notOffered: [], cannotWrite: [] },
)

const canSave = computed(
  () =>
    !loading.value &&
    !loadError.value &&
    !saving.value &&
    name.value.trim() !== '' &&
    Object.keys(body.value.config).length > 0,
)

async function load() {
  try {
    // The typed read and the schema must both answer. The device types are optional: without them
    // only an all-devices template is offered.
    const common = props.common
    const [typedConfig, deviceSchema, types] = await Promise.all([
      common ? common.typed : getTypedDeviceConfig(props.deviceId!),
      common ? commonSchema(common) : getConfigSchema(undefined, props.deviceId),
      listDeviceTypes().catch(() => []),
    ])
    if (!alive) return
    typed.value = typedConfig
    schema.value = deviceSchema
    sections.value = importSections(typedConfig, deviceSchema)
    ticked.value = sections.value.filter(defaultTicked)
    const named = deviceSchema['x-device-type'] || ''
    const listed = types.find((t) => t.device_type === named)
    model.value = listed ? named : ''
    modelName.value = listed?.name ?? ''
    scope.value = model.value ? 'device_type' : 'global'
  } catch (e: any) {
    if (!alive) return
    loadError.value = 'Could not read the imported configuration: ' + (e?.message || 'Unknown error')
  } finally {
    if (alive) loading.value = false
  }
}

// Not while a save is pending: its outcome, an error above all, would reach nobody.
function close() {
  if (!saving.value) emit('close')
}

async function save() {
  if (!canSave.value) return
  saving.value = true
  saveError.value = ''
  fieldErrors.value = []
  // One answer, one place to read it: the saved template, or the reason it was not.
  const answer = await createTemplate({
    name: name.value.trim(),
    description: description.value.trim() || undefined,
    scope: scope.value,
    device_type: scope.value === 'device_type' ? model.value : undefined,
    config: body.value.config,
  }).catch((e: any) => (e instanceof Error ? e : new Error(e?.message || 'Failed to create the template')))
  const failed = answer instanceof Error

  if (!alive) {
    // The user left the page while the save ran: the dialog is gone, so the app notice is the only place left.
    if (failed) reportLate(new Error('Template save failed. Open the Templates page to check.'), LATE)
    else reportLateResult('info', SAVED, LATE)
    return
  }
  saving.value = false
  if (!failed) created.value = answer
  else {
    if (answer instanceof TemplateSaveError) fieldErrors.value = answer.fields
    saveError.value = answer.message || 'Failed to create the template'
  }
}

onMounted(load)
</script>

<style scoped>
.modal-overlay { position: fixed; inset: 0; background: rgba(15, 23, 42, 0.35); display: flex; align-items: center; justify-content: center; padding: 16px; z-index: 50; }
.modal { width: min(640px, 100%); max-height: calc(100vh - 32px); overflow-y: auto; background: #fff; border-radius: 12px; border: 1px solid #e5e7eb; padding: 14px; }
.sections { border: 1px solid #e5e7eb; border-radius: 8px; padding: 8px 12px; margin: 8px 0; display: flex; flex-wrap: wrap; gap: 4px 16px; }
.check { display: inline-flex; align-items: center; gap: 6px; }
.differs { color: #92400e; font-size: 12px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; margin-top: 8px; }
.form-group { display: flex; flex-direction: column; gap: 6px; }
.form-group.full { grid-column: 1 / -1; }
.hint { color: #475569; font-size: 13px; margin: 6px 0; }
.save-error { color: #991b1b; margin: 8px 0 0; }
.save-errors { margin: 4px 0 0; padding: 8px 12px 8px 28px; background: #fee2e2; color: #991b1b; border-radius: 6px; font-size: 13px; }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; padding-top: 12px; border-top: 1px solid #e5e7eb; margin-top: 12px; }
</style>
