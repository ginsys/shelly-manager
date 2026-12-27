<template>
  <div class="card" data-testid="reading-card">
    <div class="header-row">
      <h2>On the device</h2>
      <div class="spacer" />
      <button
        v-if="hasReading && isSettings(stored?.config)"
        class="btn"
        data-testid="create-template-from-import"
        @click="showFromImport = true"
      >
        Create template from this import
      </button>
      <button class="btn" data-testid="reading-read" :disabled="readBusy || applyBusy" @click="emit('read')">
        {{ readBusy ? 'Reading...' : 'Read from device' }}
      </button>
    </div>
    <CreateTemplateFromImportDialog v-if="showFromImport" :device-id="deviceId" @close="showFromImport = false" />

    <div v-if="applyNote" class="note" role="status" data-testid="reading-stale">{{ applyNote }}</div>
    <div v-if="readError" class="error" role="alert" data-testid="reading-error">{{ readError }}</div>
    <div v-if="loadError" class="error" data-testid="reading-load-error">{{ loadError }}</div>
    <div v-if="namesMissing" class="note" role="status" data-testid="reading-names-missing">
      The names of the settings could not be loaded. Click Refresh to try again.
    </div>

    <div v-if="hasReading" data-testid="reading">
      <p class="when" data-testid="reading-time">Read {{ formatDate(stored!.last_synced) }}.</p>

      <p v-if="since === null" data-testid="reading-since">There is nothing to compare this reading with.</p>
      <p v-else-if="since && !since.changed" data-testid="reading-since">Nothing changed since the reading before.</p>
      <div v-else-if="since" class="changes" data-testid="reading-since">
        <p>
          Changed since the reading before<template v-if="since.before_at">
            ({{ formatDate(since.before_at) }}, now {{ formatDate(stored!.last_synced) }})</template>:
        </p>
        <ul v-if="since.settings?.length">
          <li v-for="change in since.settings" :key="change.path" data-testid="reading-change">
            <span class="name">{{ settingName(change.path, schema, settings, change.expected) }}:</span>{{ ' ' }}
            <template v-if="isHidden(change)">changed, not shown</template>
            <template v-else>
              <ConfigValue :value="change.expected" :path="change.path" :schema="schemaAt(change.path, schema)" />
              →
              <ConfigValue :value="change.actual" :path="change.path" :schema="schemaAt(change.path, schema)" />
            </template>
          </li>
        </ul>
        <p v-else>Something changed that this list does not show. See everything the device reported below.</p>
      </div>
      <p v-else-if="!loadError" data-testid="reading-since">What changed since the reading before is not known.</p>

      <details class="all" data-testid="reading-all">
        <summary>Everything the device reported, in its own names</summary>
        <pre class="code-view">{{ asText(stored!.config) }}</pre>
      </details>
    </div>

    <div v-else-if="loaded" class="empty-state" data-testid="reading-none">
      <template v-if="stored">There is no reading to show: what is stored did not come from the device.</template>
      <template v-else>Not read yet.</template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import ConfigValue from './ConfigValue.vue'
import CreateTemplateFromImportDialog from './CreateTemplateFromImportDialog.vue'
import {
  getStoredDeviceConfig,
  getTypedReading,
  type ReadingChange,
  type SinceBefore,
  type StoredDeviceConfig,
} from '@/api/deviceConfig'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import { isSettings } from '@/utils/config-form'
import { formReading, schemaAt, settingName } from '@/utils/reading'
import { MASK } from '@/utils/templateFromImport'

// The last reading of one device, from the stored row. The page reads the device and keys this card by
// the device, so a late answer for the device shown before reaches a card that is gone.
const props = defineProps<{
  deviceId: number | string
  // A read by the button runs, and why the last one failed.
  readBusy?: boolean
  readError?: string
  // An apply changed the device after the reading shown; applyBusy while it still runs.
  applyNote?: string
  applyBusy?: boolean
}>()
// shown: the card now shows the reading of this date. extra: what the reading on the card holds that
// the model has no setting for, null where the card shows no reading.
const emit = defineEmits<{ read: []; shown: [date: string | null]; extra: [values: unknown] }>()
const namesMissing = ref(false)

const stored = ref<StoredDeviceConfig | null>(null)
const settings = ref<Record<string, any> | null>(null)
// undefined: the server cannot tell; null: nothing to compare the reading with.
const since = ref<SinceBefore | null | undefined>(undefined)
const schema = ref<ConfigSchema | null>(null)
const loaded = ref(false)
const loadError = ref('')
const showFromImport = ref(false)

// Only a row that a read wrote is a reading: an edit and a restore leave it "pending".
const hasReading = computed(() => stored.value?.sync_status === 'synced')

const isHidden = (change: ReadingChange) => change.expected === MASK || change.actual === MASK

const messageOf = (e: any, fallback: string): string => e?.response?.data?.error?.message || e?.message || fallback

const asText = (config: unknown) => (typeof config === 'string' ? config : JSON.stringify(config, null, 2))

function formatDate(iso: string | null) {
  return iso ? new Date(iso).toLocaleString() : 'at an unknown time'
}

// An answer fills the card only while it is that of the newest load. Whoever waits for an overtaken
// load waits for the newest one.
let loads = 0
let newest: Promise<void> = Promise.resolve()
// answered is the row a read of the device just answered with, for this load alone where it cannot
// fetch the row.
function load(answered?: StoredDeviceConfig): Promise<void> {
  newest = fill(++loads, answered)
  return newest
}

async function fill(seq: number, answered?: StoredDeviceConfig, again = false): Promise<void> {
  let row: StoredDeviceConfig | null
  // Where the typed form fails, the reading is still there in the device's own names.
  let failure = ''
  try {
    row = await getStoredDeviceConfig(props.deviceId)
  } catch (e: any) {
    if (seq !== loads) return newest
    failure = messageOf(e, 'Failed to load the last reading')
    if (!answered) {
      stored.value = null
      loaded.value = false
      loadError.value = failure
      return
    }
    row = answered
  }
  let typed: Awaited<ReturnType<typeof getTypedReading>> | null = null
  let form: ConfigSchema | null = null
  let noNames = false
  if (!failure && row?.sync_status === 'synced' && isSettings(row.config)) {
    try {
      // Without the schema the reading is shown in the order the server sent it.
      ;[typed, form] = await Promise.all([
        getTypedReading(props.deviceId),
        getConfigSchema(undefined, props.deviceId).catch(() => {
          noNames = true
          return null
        }),
      ])
      // The typed form is a second read of the stored row. Where a save or a restore wrote the row in
      // between, the two do not belong together: read both once more. If the row changed again, show the
      // newest one without the typed form.
      const after = await getStoredDeviceConfig(props.deviceId)
      if (after?.updated_at !== row.updated_at) {
        if (!again) return fill(seq, answered, true)
        row = after
        typed = null
        failure = 'The stored settings keep changing. Click Refresh to read them again.'
      }
    } catch (e: any) {
      typed = null
      failure = messageOf(e, 'Failed to load the last reading')
    }
  }
  if (seq !== loads) return newest
  stored.value = row
  schema.value = form
  settings.value = typed ? formReading(typed.configuration, form) : null
  since.value = typed?.since_before
  loadError.value = failure
  namesMissing.value = noNames
  loaded.value = true
  emit('extra', row?.sync_status === 'synced' ? typed?.configuration.raw : null)
  if (row?.sync_status === 'synced') emit('shown', row.last_synced)
}

onMounted(() => load())
defineExpose({ load })
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.header-row { display: flex; align-items: center; gap: 8px; margin-bottom: 16px; }
.header-row h2 { margin: 0; font-size: 16px; }
.spacer { flex: 1; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn:hover { background: #f8fafc; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
.note { padding: 12px; margin-bottom: 12px; background: #fffbeb; color: #92400e; border-radius: 6px; }
.error { padding: 12px; margin-bottom: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
.when { margin: 0 0 8px; color: #64748b; }
.changes ul { margin: 0 0 12px; padding-left: 20px; }
.name { font-weight: 600; }
.all { margin-top: 12px; }
.all summary { cursor: pointer; font-weight: 600; margin-bottom: 8px; }
.code-view { background: #f8fafc; padding: 12px; border-radius: 6px; overflow-x: auto; font-family: ui-monospace, monospace; font-size: 13px; margin: 0; }
.empty-state { padding: 24px; text-align: center; color: #64748b; background: #f9fafb; border-radius: 6px; }
</style>
