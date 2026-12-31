<template>
  <section class="devices-file" data-testid="devices-file">
    <h2>Devices and templates as a file</h2>
    <p>
      All devices with their settings, and all templates, in one JSON or YAML file. Schedules, checks, notifications
      and history are not in it.
    </p>
    <div class="row">
      <label>
        Format
        <select v-model="format" data-testid="devices-file-format" :disabled="downloading">
          <option value="yaml">YAML</option>
          <option value="json">JSON</option>
        </select>
      </label>
      <label>
        <input v-model="passwords" type="checkbox" data-testid="devices-file-passwords" :disabled="downloading" />
        Include passwords
      </label>
      <button type="button" data-testid="devices-file-download" :disabled="downloading" @click="download">
        Download file
      </button>
    </div>
    <p v-if="passwords" class="warning" data-testid="devices-file-warning">
      Passwords are readable in this file. Keep it as you keep a password.
    </p>
    <p v-else data-testid="devices-file-query">
      Saved passwords are left out. What stands after a ? in an address, such as a token, stays in the file.
    </p>
    <p v-if="downloadError" class="failed" role="alert" data-testid="devices-file-download-error">
      No file was made. {{ downloadError }}
    </p>

    <div class="row">
      <button type="button" data-testid="devices-file-choose" :disabled="importing" @click="input?.click()">
        Choose a file to import
      </button>
      <input ref="input" type="file" accept=".yaml,.yml,.json" hidden data-testid="devices-file-input" @change="chosen" />
      <span v-if="checking" role="status">Checking {{ fileName }}…</span>
    </div>
    <p v-if="failure" class="failed" role="alert" data-testid="devices-file-failure">{{ failure }}</p>

    <template v-if="checked">
      <p>{{ fileName }}</p>
      <div v-if="checked.new_devices.length" data-testid="new-devices">
        <h3>New devices ({{ checked.new_devices.length }})</h3>
        <ShortList :items="checked.new_devices" />
      </div>
      <div v-if="checked.new_templates.length" data-testid="new-templates">
        <h3>New templates ({{ checked.new_templates.length }})</h3>
        <ShortList :items="checked.new_templates" />
      </div>
      <div v-if="checked.different.length" data-testid="different">
        <h3>Here and different ({{ checked.different.length }})</h3>
        <ShortList v-slot="{ item }" :items="checked.different">
          <strong>{{ described(item) }}</strong>
          <div>differs in: {{ item.fields.join(', ') }}</div>
          <div v-if="item.lost_passwords?.length">Replacing removes: {{ item.lost_passwords.join(', ') }}</div>
          <label>
            <input
              type="checkbox"
              :data-testid="`replace-${item.kind}-${item.key}`"
              :checked="chosenKeys(item.kind).includes(item.key)"
              :disabled="importing"
              @change="toggle(item)"
            />
            Replace
          </label>
        </ShortList>
      </div>
      <p v-if="same" data-testid="same">{{ same }}</p>
      <div v-if="checked.followers.length" data-testid="followers">
        <h3>Devices that follow a replaced template ({{ checked.followers.length }})</h3>
        <ShortList :items="checked.followers" />
      </div>
      <div v-if="checked.send_again.length" data-testid="send-ends">
        <h3>Devices whose waiting Send would end ({{ checked.send_again.length }})</h3>
        <ShortList :items="checked.send_again" />
      </div>
    </template>

    <div v-if="outcome" data-testid="devices-file-outcome" role="status">
      <p>{{ imported }} <router-link to="/">Show devices</router-link></p>
      <div v-if="notReplaced.length" data-testid="not-replaced">
        <h3>Not replaced ({{ notReplaced.length }})</h3>
        <ShortList :items="notReplaced" />
      </div>
      <div v-if="outcome.send_again.length" data-testid="send-again">
        <h3>Press Send again for ({{ outcome.send_again.length }})</h3>
        <ShortList :items="outcome.send_again" />
      </div>
    </div>

    <template v-if="shown">
      <div v-if="shown.need_password.length" data-testid="need-password">
        <h3>Places that still need a password ({{ shown.need_password.length }})</h3>
        <ShortList :items="shown.need_password" />
      </div>
      <div v-if="shown.unreadable_templates.length" data-testid="unreadable">
        <h3>Templates saved here that cannot be read ({{ shown.unreadable_templates.length }})</h3>
        <p>Their devices do not get those settings.</p>
        <ShortList :items="shown.unreadable_templates" />
      </div>
    </template>

    <template v-if="checked">
      <p v-if="!label" data-testid="nothing">Nothing in this file would be written.</p>
      <button
        type="button"
        class="primary"
        data-testid="devices-file-import"
        :disabled="!label || checking || importing"
        @click="runImport"
      >
        {{ label || 'Import' }}
      </button>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import {
  checkDevicesFile,
  downloadDevicesFile,
  importDevicesFile,
  DEVICES_FILE_LIMIT_MB,
  type DevicesDifference,
  type DevicesImportChoice,
  type DevicesImportReport,
} from '@/api/devicesFile'
import ShortList from './ShortList.vue'

// Another number after a put back: the devices and templates here may be others.
const props = defineProps<{ dataGeneration?: number }>()

const format = ref<'yaml' | 'json'>('yaml')
const passwords = ref(false)
const downloading = ref(false)
const downloadError = ref('')

async function download() {
  downloading.value = true
  downloadError.value = ''
  try {
    const { blob, filename } = await downloadDevicesFile(format.value, passwords.value)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename || `devices.${format.value}`
    a.click()
    URL.revokeObjectURL(url)
  } catch (e: any) {
    downloadError.value = e.message
  } finally {
    downloading.value = false
  }
}

const input = ref<HTMLInputElement | null>(null)
// The only copy of the chosen file. It goes when it was sent for import, at another choice and after a
// failure.
const fileText = ref('')
const fileName = ref('')
const checking = ref(false)
const importing = ref(false)
const failure = ref('')
const checked = ref<DevicesImportReport | null>(null)
const outcome = ref<DevicesImportReport | null>(null)
const choice = ref<DevicesImportChoice>({ replace_devices: [], replace_templates: [] })
// The newest choice of a file, check or import. An answer to an older one is dropped.
let newest = 0
// The newest check's request. One that no longer counts is cancelled: it holds the file it was made of.
let checkRequest: AbortController | undefined

onUnmounted(() => {
  newest++
  checkRequest?.abort()
})

function fail(text: string) {
  checkRequest?.abort()
  failure.value = text
  fileText.value = ''
  checked.value = null
  checking.value = false
}

// A check compared the file with what may be replaced now, so it goes. A running import keeps its answer.
watch(
  () => props.dataGeneration,
  () => {
    if (importing.value) return
    newest++
    fail(failure.value)
  },
)

function readBytes(file: File): Promise<ArrayBuffer> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result as ArrayBuffer)
    reader.onerror = () => reject(reader.error)
    reader.readAsArrayBuffer(file)
  })
}

async function chosen() {
  const file = input.value?.files?.[0]
  if (!file) return
  input.value!.value = '' // the same file can be chosen again
  const mine = ++newest
  outcome.value = null
  choice.value = { replace_devices: [], replace_templates: [] }
  fail('')
  fileName.value = file.name
  if (file.size === 0) return fail('This file is empty. Nothing was imported.')
  if (file.size > DEVICES_FILE_LIMIT_MB * 1024 * 1024) {
    return fail(`This file is larger than ${DEVICES_FILE_LIMIT_MB} MB, the most the server takes. Nothing was imported.`)
  }
  let bytes: ArrayBuffer
  try {
    bytes = await readBytes(file)
  } catch {
    if (mine === newest) fail('This file could not be read. Nothing was imported.')
    return
  }
  if (mine !== newest) return
  try {
    // The browser would put other characters where the bytes are no UTF-8, and the server would keep them.
    fileText.value = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    return fail('This file is not UTF-8 text. Nothing was imported.')
  }
  await check()
}

async function check() {
  const mine = ++newest
  checking.value = true
  checkRequest?.abort()
  checkRequest = new AbortController()
  try {
    const answer = await checkDevicesFile(fileText.value, choice.value, checkRequest.signal)
    if (mine !== newest) return
    checked.value = answer
    checking.value = false
    // Only a choice that is shown is sent.
    const shownKeys = (kind: DevicesDifference['kind']) =>
      chosenKeys(kind).filter((key) => answer.different.some((d) => d.kind === kind && d.key === key))
    choice.value = { replace_devices: shownKeys('device'), replace_templates: shownKeys('template') }
  } catch (e: any) {
    if (mine !== newest) return
    fail(e.refused ? `Nothing was imported. ${e.message}` : `The file could not be checked. Nothing was imported. ${e.message}`)
  }
}

const chosenKeys = (kind: DevicesDifference['kind']) =>
  kind === 'device' ? choice.value.replace_devices : choice.value.replace_templates

function toggle({ kind, key }: DevicesDifference) {
  const keys = chosenKeys(kind)
  const next = keys.includes(key) ? keys.filter((k) => k !== key) : [...keys, key]
  choice.value = { ...choice.value, [kind === 'device' ? 'replace_devices' : 'replace_templates']: next }
  check()
}

async function runImport() {
  if (!label.value || checking.value || importing.value) return
  const mine = ++newest
  const text = fileText.value
  importing.value = true
  fileText.value = ''
  try {
    const answer = await importDevicesFile(text, choice.value)
    if (mine !== newest) return
    checked.value = null
    outcome.value = answer
  } catch (e: any) {
    if (mine !== newest) return
    fail(
      e.refused
        ? `Nothing was imported. ${e.message}`
        : `It is not known whether the file was imported. Choose it again: the check shows what is still missing. ${e.message}`,
    )
  } finally {
    importing.value = false
  }
}

const count = (n: number, one: string) => (n ? `${n} ${one}${n === 1 ? '' : 's'}` : '')
const both = (devices: string, templates: string) => [devices, templates].filter(Boolean).join(' and ')
const replaced = (report: DevicesImportReport, kind: DevicesDifference['kind']) =>
  report.different.filter((d) => d.kind === kind && d.replaced).length

/** What Import would write, empty where it would write nothing. */
const label = computed(() => {
  const report = checked.value
  if (!report) return ''
  const added = both(count(report.new_devices.length, 'new device'), count(report.new_templates.length, 'new template'))
  const changed = both(count(replaced(report, 'device'), 'device'), count(replaced(report, 'template'), 'template'))
  if (added) return changed ? `Import ${added} and replace ${changed}` : `Import ${added}`
  return changed ? `Replace ${changed}` : ''
})

const same = computed(() => {
  const report = checked.value
  if (!report) return ''
  const n = report.same_devices + report.same_templates
  const what = both(count(report.same_devices, 'device'), count(report.same_templates, 'template'))
  return n ? `${what} ${n === 1 ? 'is' : 'are'} the same.` : ''
})

const imported = computed(() => {
  const report = outcome.value!
  const what = both(
    count(report.new_devices.length + replaced(report, 'device'), 'device'),
    count(report.new_templates.length + replaced(report, 'template'), 'template'),
  )
  return what ? `Imported ${what}. Nothing was sent to a device.` : 'Nothing had to be written.'
})

const described = (d: DevicesDifference) => {
  const kind = d.kind === 'device' ? 'Device' : 'Template'
  if (!d.name || d.name === d.key) return `${kind} ${d.key}`
  return `${kind} ${d.name} (${d.key})`
}

const notReplaced = computed(() => (outcome.value?.different ?? []).filter((d) => !d.replaced).map(described))

/** The report whose places with no password and unreadable templates are shown. */
const shown = computed(() => outcome.value ?? checked.value)
</script>

<style scoped>
.devices-file {
  margin-bottom: 24px;
  padding: 16px;
  background: #f9fafb;
  border: 1px solid #e5e7eb;
  border-radius: 6px;
  color: #374151;
  font-size: 0.875rem;
  overflow-wrap: anywhere;
}

/* As large and dark as the headings of the other parts of the page. */
.devices-file h2 {
  color: initial;
  font-size: 1.5rem;
}

.devices-file h3 {
  margin: 12px 0 4px;
  font-size: 1rem;
}

.row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
  margin: 12px 0;
}

button {
  padding: 8px 16px;
  border: 1px solid #d1d5db;
  border-radius: 6px;
  background: white;
  color: #374151;
  cursor: pointer;
}

button:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

button.primary {
  margin-top: 12px;
  padding: 10px 20px;
  border: none;
  background: #3b82f6;
  color: white;
  font-weight: 500;
}

button.primary:disabled {
  background: #9ca3af;
  opacity: 1;
}

select {
  margin-left: 4px;
  padding: 8px 12px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
  background: white;
  font-size: 0.875rem;
}

.warning {
  color: #92400e;
}

.failed {
  padding: 10px 14px;
  border: 1px solid #fecaca;
  border-radius: 6px;
  background: #fee2e2;
  color: #991b1b;
}
</style>
