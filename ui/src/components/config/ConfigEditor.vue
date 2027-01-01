<template>
  <div ref="root" class="config-editor">
    <div v-if="loading" class="loading">Loading schema...</div>

    <div v-else class="editor-content">
      <div class="editor-mode">
        <button 
          class="mode-btn" 
          :class="{ active: mode === 'form' }"
          @click="mode = 'form'"
        >
          Form View
        </button>
        <button 
          class="mode-btn" 
          :class="{ active: mode === 'json' }"
          @click="mode = 'json'"
        >
          JSON View
        </button>
      </div>

      <div v-if="mode === 'json'" class="json-editor">
        <textarea 
          v-model="jsonText" 
          class="code-textarea" 
          rows="15" 
          spellcheck="false"
          placeholder="{}"
          @input="handleJsonChange"
        />
        <div v-if="jsonError" class="json-error">{{ jsonError }}</div>
      </div>

      <div v-else class="form-editor">
        <div v-if="!schema" class="no-schema">
          {{ loadError ? `Schema not available (${loadError}).` : 'Schema not available.' }} Changes are not validated here. Use JSON view.
        </div>

        <template v-else>
          <div v-if="schema['x-apply-supported'] === false" class="apply-note">
            Apply does not support this device model yet. The fields are shown read-only.
          </div>
          <label v-if="hidden > 0" class="show-all" data-testid="show-all">
            <input v-model="showAll" type="checkbox" />
            Also show settings none of your devices can take ({{ hidden }})
          </label>
          <p v-if="schema['x-type-check']?.devices" class="type-check" data-testid="type-check">
            "Not on" names the devices you have that cannot take a setting: a device type, or a device with older
            firmware. Apply can still refuse a value, or a setting on one device.
          </p>
          <p v-if="unread" class="type-check" data-testid="type-check-unread">{{ unread }}</p>
          <p v-if="uncounted" class="type-check" data-testid="type-check-unknown">{{ uncounted }}</p>
          <div class="sections">
            <div
              v-for="(sectionSchema, sectionKey) in sections"
              :key="sectionKey"
              class="section"
              :data-section="sectionKey"
              :role="notOnText(sectionSchema['x-not-on']) ? 'group' : undefined"
              :aria-label="notOnText(sectionSchema['x-not-on']) ? sectionSchema.title : undefined"
              :aria-describedby="notOnText(sectionSchema['x-not-on']) ? `cfg-${sectionKey}-not-on` : undefined"
            >
              <button
                type="button"
                class="section-header"
                :aria-expanded="!!expandedSections[sectionKey]"
                @click="toggleSection(String(sectionKey))"
              >
                <span class="section-icon" aria-hidden="true">{{ getSectionIcon(String(sectionKey)) }}</span>
                <span class="section-title">{{ sectionSchema.title || formatLabel(String(sectionKey)) }}</span>
                <span v-if="countOverrides(localConfig, [String(sectionKey)]) > 0" class="section-count">
                  {{ countOverrides(localConfig, [String(sectionKey)]) }} override(s)
                </span>
                <span v-if="sectionErrorCount(String(sectionKey)) > 0" class="section-errors">
                  {{ sectionErrorCount(String(sectionKey)) }} error(s)
                </span>
                <span class="expand-icon" aria-hidden="true">{{ expandedSections[sectionKey] ? '−' : '+' }}</span>
              </button>
              <NotOnNote
                v-if="notOnText(sectionSchema['x-not-on'])"
                class="section-not-on"
                :note-id="`cfg-${sectionKey}-not-on`"
                :types="sectionSchema['x-not-on']!"
              />

              <div v-if="expandedSections[sectionKey]" class="section-content">
                <div
                  v-if="!refusal && schema['x-apply-supported'] !== false && !subtreeApplicable(sectionSchema)"
                  class="apply-note"
                  data-testid="section-not-applied"
                >
                  Not applied to the device: this section is stored here and apply never writes it.
                </div>
                <template v-if="sectionSchema.type === 'object' && sectionSchema.properties">
                  <ConfigSchemaField
                    v-for="(propSchema, propKey) in sectionSchema.properties"
                    :key="propKey"
                    :name="String(propKey)"
                    :schema="propSchema"
                    :path="[String(sectionKey), String(propKey)]"
                    :overrides="localConfig"
                    :inherited="baseline"
                    :sources="sources"
                    :layer="layer"
                    :errors="errors"
                    :refusal="refusal"
                    :lost="lost"
                    @set="setField"
                    @reset="resetField"
                    @remove="removeField"
                  />
                </template>
                <ConfigSchemaField
                  v-else
                  :name="String(sectionKey)"
                  :schema="sectionSchema"
                  :path="[String(sectionKey)]"
                  :overrides="localConfig"
                  :inherited="baseline"
                  :sources="sources"
                  :layer="layer"
                  :errors="errors"
                  :refusal="refusal"
                  :lost="lost"
                  @set="setField"
                  @reset="resetField"
                  @remove="removeField"
                />
              </div>
            </div>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
// ConfigEditor edits an override body: only the fields the user changed. Each field shows its
// inherited value (from the templates) as the baseline. Reset removes a field from the
// body; "use default" sets the schema default. Schema validation runs on every change, and the
// editor reports validity through update:valid so the page can block save.
import { ref, watch, computed, onMounted, nextTick } from 'vue'
import { useTypedConfigStore } from '@/stores/typedConfig'
import type { ConfigSchema } from '@/api/typedConfig'
import ConfigSchemaField from './ConfigSchemaField.vue'
import NotOnNote from './NotOnNote.vue'
import {
  clone,
  countOverrides,
  countSettings,
  deleteAt,
  devicesTake, getAt,
  notOnText,
  offeredSections,
  setAt,
  setOverride,
  subtreeApplicable,
  validateOverrides,
  type ConfigBody,
  type ConfigPath,
} from '@/utils/config-form'

interface Props {
  modelValue: Record<string, any>
  deviceType?: string
  // A device id asks the server for the schema of that device's model, resolved the way apply
  // resolves it. It wins over deviceType.
  deviceId?: number | string
  // A global or group template scope asks for the template schema: every stored section. It is
  // used only when neither deviceId nor deviceType is given.
  scope?: string
  inherited?: ConfigBody | null
  // True when the body is one layer of the configuration (a template): a field another layer can
  // supply is not required (see validateOverrides).
  layer?: boolean
  sources?: Record<string, string>
  // The places of the record whose saved value is gone.
  lost?: string[]
}

const props = defineProps<Props>()
const emit = defineEmits<{
  'update:modelValue': [value: Record<string, any>]
  'update:valid': [value: boolean]
}>()

const typedConfigStore = useTypedConfigStore()

const mode = ref<'form' | 'json'>('form')
const schema = ref<ConfigSchema | null>(null)
// True from the first render: the schema request starts on mount, and nothing is validated before it ends.
const loading = ref(true)
const loadError = ref<string | null>(null)
const jsonText = ref('{}')
const jsonError = ref<string | null>(null)
const expandedSections = ref<Record<string, boolean>>({})
const localConfig = ref<ConfigBody>({})

watch(() => props.modelValue, (newValue) => {
  const incoming = newValue || {}
  localConfig.value = clone(incoming)
  jsonText.value = JSON.stringify(incoming, null, 2)
  // A body from outside replaces text that did not parse, and its error.
  jsonError.value = null
}, { immediate: true, deep: true })

// The parser's own message quotes the typed text, which can hold a password, so only the place is kept.
function parseError(error: any): string {
  const at = /line (\d+) column (\d+)/.exec(error?.message ?? '')
  return at ? `Not valid JSON (line ${at[1]}, column ${at[2]}).` : 'Not valid JSON.'
}

// The page passes the inherited configuration: the template layers alone, which is what a field
// falls back to when its override is removed. A secret that a template sets arrives as a mask.
const baseline = computed<ConfigBody>(() => props.inherited || {})

const errors = computed<Record<string, string>>(() =>
  schema.value?.properties
    ? validateOverrides(schema.value.properties, localConfig.value, baseline.value, undefined, props.layer)
    : {},
)

// A template form of a model apply supports offers what apply can write, plus what the template holds.
const offering = computed(() => !!props.layer && schema.value?.['x-apply-supported'] !== false)
const offered = computed(() => {
  const all = schema.value?.properties ?? {}
  return offering.value ? offeredSections(all, localConfig.value, baseline.value, lostLeftOut.value) : all
})
// What the body held when the form opened: a setting emptied since stays in sight.
const opened = clone(props.modelValue || {})
// A lost password is left out of the body and stays held; a lost text is in it, so removing it ends that.
const lostLeftOut = computed(() => (props.lost ?? []).filter((name) => getAt(opened, name.split('.')) === undefined))
// Off at each opening. It only shows more: the body is the same either way.
const showAll = ref(false)
const takeable = computed(() => offering.value
  ? devicesTake(offered.value, [localConfig.value, opened], baseline.value, lostLeftOut.value)
  : offered.value)
const hidden = computed(() => countSettings(offered.value) - countSettings(takeable.value))
const sections = computed(() => (showAll.value ? offered.value : takeable.value))
// Who cannot take a setting the form shows only because the template holds it.
const refusal = computed(() => {
  if (!offering.value) return undefined
  return props.deviceType
    ? 'A device of this model cannot take this setting.'
    : 'No device can take this setting.'
})

// The devices no note counts, because the server cannot tell what their type takes.
const uncounted = computed(() => {
  const unknown = schema.value?.['x-type-check']?.unknown
  if (!unknown) return ''
  return unknown === 1
    ? '1 device is not counted: Shelly Manager does not know what its type can take.'
    : `${unknown} devices are not counted: Shelly Manager does not know what their types can take.`
})

// The first generation devices whose firmware no stored reading shows.
const unread = computed(() => {
  const count = schema.value?.['x-type-check']?.unread
  if (!count) return ''
  return count === 1
    ? 'The firmware of 1 device is not known: Shelly Manager has no reading of its settings.'
    : `The firmware of ${count} devices is not known: Shelly Manager has no reading of their settings.`
})

// Valid means checked and clean. While the schema request is pending nothing is checked yet, so
// Save stays off. After a failed request the form says it cannot validate, and the server's
// validation on save is the check left.
const valid = computed(() =>
  jsonError.value === null &&
  !loading.value &&
  Object.keys(errors.value).length === 0,
)

watch(valid, (value) => emit('update:valid', value), { immediate: true })

function sectionErrorCount(section: string): number {
  return Object.keys(errors.value).filter(key => key === section || key.startsWith(`${section}.`)).length
}

// The number of the newest schema request. A template page changes the scope or the model while
// an older request may still be pending, and requests can finish in any order. Only the newest
// one may set the schema, the error and the loading state.
let schemaRequest = 0

async function loadSchema() {
  const request = ++schemaRequest
  loading.value = true
  loadError.value = null
  try {
    const loaded = await typedConfigStore.fetchSchema(props.deviceType, props.deviceId, props.scope)
    if (request !== schemaRequest) return
    schema.value = loaded
    if (loaded?.properties) {
      Object.entries(loaded.properties).forEach(([key, section]) => {
        // Open the sections that already hold overrides, and one whose saved password must be removed.
        expandedSections.value[key] = countOverrides(localConfig.value, [key]) > 0 ||
          (offering.value && !subtreeApplicable(section) && countOverrides(baseline.value, [key]) > 0)
      })
    }
  } catch (e: any) {
    if (request !== schemaRequest) return
    loadError.value = e?.message || 'unknown error'
  } finally {
    if (request === schemaRequest) loading.value = false
  }
}

function emitChange() {
  jsonText.value = JSON.stringify(localConfig.value, null, 2)
  // The form body is valid JSON again, so an earlier JSON syntax error no longer applies.
  jsonError.value = null
  emit('update:modelValue', clone(localConfig.value))
}

// A value equal to the inherited one is not an override: it would pin the field and stop it
// following later template changes. Setting it back removes the override instead.
function setField(path: ConfigPath, value: any) {
  localConfig.value = setOverride(localConfig.value, baseline.value, path, value)
  emitChange()
}

function resetField(path: ConfigPath) {
  localConfig.value = deleteAt(localConfig.value, path)
  emitChange()
}

const root = ref<HTMLElement | null>(null)

// Removes a setting no device can take, and moves the focus to the next control: the button goes with it.
// The server keeps a saved password that a body leaves out, also an empty one, so only a null
// removes it.
async function removeField(path: ConfigPath, button: HTMLElement, secret: boolean) {
  const controls = [...root.value!.querySelectorAll<HTMLElement>('button, input, select, textarea')]
  const at = controls.indexOf(button)
  localConfig.value = secret
    ? setAt(localConfig.value, path, null)
    : deleteAt(localConfig.value, path)
  emitChange()
  await nextTick()
  const usable = (control: HTMLElement) => control.isConnected && !control.matches(':disabled')
  const next = controls.slice(at + 1).find(usable) ?? controls.slice(0, at).reverse().find(usable)
  next?.focus()
}

function handleJsonChange() {
  try {
    localConfig.value = JSON.parse(jsonText.value || '{}')
    jsonError.value = null
    emit('update:modelValue', clone(localConfig.value))
  } catch (e: any) {
    jsonError.value = parseError(e)
  }
}

function getSectionIcon(key: string): string {
  const icons: Record<string, string> = {
    wifi: '📶', mqtt: '📡', auth: '🔐', system: '⚙️', cloud: '☁️',
    location: '📍', relay: '🔌', led: '💡', power_metering: '⚡',
    input: '🔘', coiot: '🔗', dimming: '🌗', light: '💡', roller: '🪟', color: '🎨',
    temp_protection: '🌡️', schedule: '📅', energy_meter: '📊',
    motion: '👁️', sensor: '🌡️'
  }
  return icons[key] || '📋'
}

function formatLabel(key: string): string {
  return key
    .replace(/_/g, ' ')
    .replace(/([A-Z])/g, ' $1')
    .replace(/^./, str => str.toUpperCase())
    .trim()
}

function toggleSection(key: string) {
  expandedSections.value[key] = !expandedSections.value[key]
}

onMounted(() => {
  loadSchema()
})

// A template page changes the scope or the model while the editor is open.
watch(() => [props.deviceType, props.deviceId, props.scope], () => {
  schema.value = null
  loadSchema()
})
</script>

<style scoped>
.config-editor {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.loading {
  padding: 24px;
  text-align: center;
  color: #64748b;
}

.editor-mode {
  display: flex;
  gap: 4px;
  padding: 4px;
  background: #f1f5f9;
  border-radius: 6px;
  width: fit-content;
}

.mode-btn {
  padding: 6px 12px;
  border: none;
  background: transparent;
  border-radius: 4px;
  cursor: pointer;
  font-size: 13px;
  color: #64748b;
}

.mode-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.mode-btn:hover {
  background: #e2e8f0;
}

.mode-btn.active {
  background: white;
  color: #1e293b;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.05);
}

.json-editor {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.code-textarea {
  width: 100%;
  padding: 12px;
  border: 1px solid #cbd5e1;
  border-radius: 6px;
  font-family: ui-monospace, monospace;
  font-size: 13px;
  resize: vertical;
}

.json-error {
  padding: 8px 12px;
  background: #fee2e2;
  color: #991b1b;
  border-radius: 4px;
  font-size: 13px;
}

.apply-note {
  padding: 8px 12px;
  margin-bottom: 8px;
  background: #fef3c7;
  color: #92400e;
  border-radius: 4px;
  font-size: 13px;
}

.type-check {
  margin: 8px 0;
  font-size: 13px;
  color: #475569;
}

.show-all {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 8px 0;
  font-size: 13px;
}

.section-not-on {
  padding: 6px 12px;
  background: #f9fafb;
  font-size: 12px;
  color: #92400e;
}

.section-count,
.section-errors {
  font-size: 12px;
  font-weight: 600;
  padding: 1px 8px;
  border-radius: 999px;
}

.section-count {
  background: #dbeafe;
  color: #1e40af;
}

.section-errors {
  background: #fee2e2;
  color: #991b1b;
}

.no-schema {
  padding: 16px;
  text-align: center;
  color: #64748b;
  background: #f9fafb;
  border-radius: 6px;
}

.sections {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.section {
  border: 1px solid #e5e7eb;
  border-radius: 6px;
  overflow: hidden;
}

.section-header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  background: #f9fafb;
  cursor: pointer;
  user-select: none;
  width: 100%;
  border: none;
  font: inherit;
  color: inherit;
  text-align: left;
}

.section-header:focus-visible {
  outline: 2px solid #2563eb;
  outline-offset: -2px;
}

.section-header:hover {
  background: #f1f5f9;
}

.section-header input[type="checkbox"] {
  width: 16px;
  height: 16px;
}

.section-icon {
  font-size: 16px;
}

.section-title {
  font-weight: 600;
  flex: 1;
}

.expand-icon {
  color: #64748b;
  font-weight: 600;
  font-size: 18px;
}

.section-content {
  padding: 12px;
  background: white;
  border-top: 1px solid #e5e7eb;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.field label {
  font-size: 13px;
  font-weight: 500;
  color: #374151;
}

.field-hint {
  font-size: 12px;
  color: #64748b;
  margin: 0;
}

.form-input,
.form-select,
.form-textarea {
  padding: 8px 10px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
  font-size: 14px;
}

.form-input:focus,
.form-select:focus,
.form-textarea:focus {
  outline: none;
  border-color: #2563eb;
  box-shadow: 0 0 0 2px rgba(37, 99, 235, 0.1);
}

.form-textarea {
  font-family: ui-monospace, monospace;
  font-size: 13px;
  resize: vertical;
}

input[type="checkbox"] {
  width: 18px;
  height: 18px;
}
</style>
