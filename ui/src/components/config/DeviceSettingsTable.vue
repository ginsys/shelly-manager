<template>
  <div v-if="comparison !== undefined" class="card" data-testid="settings-table">
    <div class="summary" :class="{ differs: !readBusy && differs > 0 }" role="status" data-testid="settings-summary">
      <!-- While the device is read, no number of the reading before: the page is about to replace it. -->
      <span v-if="readBusy">{{ CHECKING }}</span>
      <span v-else-if="!shown">No comparison from the server.</span>
      <span v-else-if="shown.reason">{{ shown.reason }}</span>
      <span v-else-if="!shown.read_at">This device has not been read yet.</span>
      <span v-else>
        <strong>{{ nothingSet ? verdict(shown) : differsWords(differs) }}.</strong>
        Read {{ when }}<template v-if="notRead">, {{ notRead }}</template>.
        <template v-if="unchecked">{{ unchecked }}</template>
      </span>
      <span v-if="shown && !shown.reason && !shown.read_at && !anySet">Nothing is set here.</span>
      <!-- Always there: it also loads again what the page or this table could not. -->
      <button class="btn" data-testid="settings-read" :disabled="readOff" @click="emit('read')">
        Read again
      </button>
    </div>
    <p v-if="schemaFailed" class="failed" role="alert">The list of settings could not be loaded. Press Read again to try again.</p>
    <p v-if="note" class="will" role="status">{{ note }}</p>
    <p v-if="readError" class="failed" role="alert" data-testid="settings-read-error">{{ readError }}</p>
    <p v-if="notSent && !readBusy" class="will" data-testid="settings-not-sent">{{ notSent }}</p>
    <p v-if="applyOffered" class="will" data-testid="settings-apply-will">{{ applyWill }}</p>

    <table v-if="groups.length > 0">
      <thead>
        <tr><th scope="col">Setting</th><th scope="col">Set here</th><th scope="col">On the device</th><th scope="col">State</th></tr>
      </thead>
      <tbody v-for="group in groups" :key="group.key" :data-group="group.key">
        <tr class="group" :class="{ differs: !readBusy && group.differs }">
          <th scope="rowgroup">
            <button class="toggle" :aria-expanded="isOpen(group)" @click="toggle(group)">
              <span aria-hidden="true">{{ isOpen(group) ? '▾' : '▸' }}</span> {{ group.title }}
            </button>
          </th>
          <td colspan="2" class="set-summary">
            <template v-if="!isOpen(group)">
              <template v-for="(entry, at) in group.entries" :key="entry.path">{{ at ? ' · ' : '' }}{{ entry.name }} <strong>{{ entry.value }}</strong></template>
              {{ group.rest }}
            </template>
          </td>
          <td :class="{ warn: !readBusy && group.differs }">{{ readBusy ? '—' : group.state }}</td>
        </tr>
        <template v-if="isOpen(group)">
          <tr v-for="row in group.rows" :key="row.path" :class="{ differs: !readBusy && row.state === 'differs' }" :data-path="row.path">
            <th scope="row">
              {{ row.name }}
              <button class="info" :aria-label="`Technical name of ${row.name}`" :aria-expanded="named.has(row.path)" @click="showName(row.path)">i</button>
              <code v-if="named.has(row.path)">{{ row.path }}</code>
              <small v-if="row.description">{{ row.description }}</small>
            </th>
            <td data-cell="set">
              <div v-if="edit && boxed(row)" class="set-box">
                <ConfigSchemaField
                  bare
                  :name="row.name"
                  :legend="row.name.startsWith(group.title) ? row.name : `${group.title} › ${row.name}`"
                  :schema="row.schema!"
                  :path="row.form!"
                  :overrides="edit.overrides"
                  :inherited="inheritedFor(row)"
                  :errors="edit.errors"
                  :disabled="edit.disabled"
                  :saved="getAt(edit.held, row.form!)"
                  :lost="lostOf(row)"
                  :unfinished="isUnfinished(row)"
                  @set="(path, value) => { keepOpen(group.key); emit('set', path, value) }"
                  @reset="(path) => { keepOpen(group.key); emit('reset', path) }"
                  @incomplete="(path, now) => { if (now) keepOpen(group.key); emit('incomplete', path, now) }"
                />
                <span v-if="boxSource(row)" class="source">{{ sourceName(boxSource(row)!) }}</span>
              </div>
              <template v-else>
                <template v-if="ownValue(row) !== undefined">{{ ownText(row) }}</template>
                <template v-else-if="!row.line || row.line.state === 'not_set'">{{ row.state === 'not_set' ? 'Not set' : '—' }}</template>
                <template v-else>
                  {{ savedText(row) }}
                  <span v-if="row.line.source" class="source">{{ sourceName(row.line.source) }}</span>
                </template>
                <button
                  v-if="ownValue(row) !== undefined"
                  type="button"
                  class="reset"
                  :aria-label="`${resetWords(row)}: ${row.name}`"
                  :disabled="edit!.disabled"
                  @click="keepOpen(group.key); emit('reset', row.reset!)"
                >
                  {{ resetWords(row) }}
                </button>
              </template>
            </td>
            <td data-cell="device">{{ readBusy ? '—' : deviceText(row, unread) }}</td>
            <td data-cell="state" :class="{ warn: unsaved(row) || (!readBusy && row.state === 'differs') }">{{ unsaved(row) ? 'Not saved' : readBusy || row.holder ? '—' : stateWords(row) }}</td>
          </tr>
        </template>
      </tbody>
    </table>
    <p v-if="groups.length > 0" class="legend">“Not set here” means Shelly Manager leaves that setting on the device alone.</p>
    <button
      v-if="edit && Object.keys(edit.overrides).length > 0"
      type="button"
      class="everything"
      data-testid="reset-everything"
      :disabled="edit.disabled"
      @click="emit('resetAll')"
    >
      Reset everything set on this device
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { KeptComparison } from '@/api/configNew'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'
import ConfigSchemaField from '@/components/config/ConfigSchemaField.vue'
import {
  getAt, isIPv6Literal, isSettings, lostAt, pathKey, sameValue, SAVED_SECRET_MASK, setAt, sourceKey, type ConfigBody, type ConfigPath,
} from '@/utils/config-form'
import { CHECKING, differsWords, verdict } from '@/utils/differences'
import { notSentWords } from '@/utils/notSent'
import {
  ALSO_REPORTED, allChannelsLimit, deviceText, groupState, isChannelLimit, isNotSent, isPassword, isSetHere, setText,
  STATE_WORDS, tableGroups, valueText, type TableGroup, type TableRow,
} from '@/utils/settingsTable'

// Every setting of one device: what is set here, what its last reading holds and whether the two
// agree, as the server judged it. The page keys this table by the device.
const props = defineProps<{
  deviceId: number | string
  // undefined: not loaded yet. null: the server sends no comparison.
  comparison: KeptComparison | null | undefined
  // What the reading holds that the model has no setting for.
  extra?: Record<string, unknown> | null
  applyOffered?: boolean
  readBusy?: boolean
  // The page is being loaded: no second press meanwhile. A read of the device does not hold the button, so
  // that the page can be loaded again while it runs; a second read is not started.
  readOff?: boolean
  // Why the reading is not one of now.
  notRead?: string
  // Why the last read failed, and what an apply left to read.
  readError?: string
  note?: string
  // What the boxes of the lines show and write. Without it every line is text.
  edit?: {
    overrides: ConfigBody
    // The overrides as they were saved: a box that differs from them is not saved.
    held: ConfigBody
    inherited: ConfigBody | null
    sources: Record<string, string>
    errors: Record<string, string>
    // The lines whose box holds no complete number.
    unfinished?: string[]
    disabled: boolean
  }
  // The places of the device's own settings whose saved value is gone.
  lost?: string[]
  // The same of each template, by its name.
  lostTemplates?: Map<string, string[]>
}>()
const emit = defineEmits<{
  read: []
  set: [path: ConfigPath, value: unknown]
  reset: [path: ConfigPath]
  incomplete: [path: ConfigPath, now: boolean]
  resetAll: []
  // Undefined: asked for, not answered yet.
  schema: [schema: ConfigSchema | null | undefined]
}>()

// Without the schema the table still has every line the server sent, under the names of its path.
const schema = ref<ConfigSchema | null>(null)
const schemaFailed = ref(false)
// One request at a time: an older failure must not take away a schema that a later one brought.
let asking = false
async function loadSchema() {
  if (asking) return
  asking = true
  emit('schema', undefined)
  const loaded = await getConfigSchema(undefined, props.deviceId).catch(() => null)
  asking = false
  schema.value = loaded
  schemaFailed.value = !loaded?.properties
  emit('schema', loaded ?? null)
}
onMounted(loadSchema)
// "Read again" also asks again for a list that did not load.
defineExpose({ reloadSchema: () => { if (schemaFailed.value) void loadSchema() } })

// The server address as a save would send it, else as the comparison has it.
function serverText(): string {
  const { held, overrides, inherited } = props.edit!
  const at = ['mqtt', 'server']
  const compared = getAt(held, at) === undefined ? lines.value.find((line) => line.path === 'mqtt.server')?.set : undefined
  return String(getAt(overrides, at) ?? getAt(inherited, at) ?? compared ?? '')
}
// A value the server says is set here, that neither the saved body nor a template has at this place,
// comes from another setting (a port in the server address, a limit for all channels): it stays text.
function fromElsewhere(row: TableRow): boolean {
  const { held, overrides, inherited } = props.edit!
  // A colon is a port in the address, or a text apply refuses: no second port beside it, and a saved one
  // is text with "Reset". A bare IPv6 address takes its port here. So does an address typed anew: what
  // the reading has of the old one is gone with that text.
  if (row.path === 'mqtt.port') {
    const server = serverText()
    if (/^\[|:/.test(server) && !isIPv6Literal(server)) return true
    const at = ['mqtt', 'server']
    if (isIPv6Literal(server) || !sameValue(getAt(overrides, at), getAt(held, at))) return false
  }
  // A value in the body keeps its box: an unsaved one must not be hidden by a newer comparison.
  if ([held, overrides, inherited].some((body) => getAt(body, row.form!) !== undefined)) return false
  return !!row.line && row.line.state !== 'not_set'
}
const isUnfinished = (row: TableRow) => !!row.form && !!props.edit?.unfinished?.includes(pathKey(row.form))
// The limit for all channels, on the line of a channel without one of its own.
function limitOf(row: TableRow): number | undefined {
  const { overrides, inherited } = props.edit!
  if (!row.form || !isChannelLimit(row.path) || getAt(inherited, row.form) !== undefined) return undefined
  return allChannelsLimit(schema.value, shown.value, overrides, inherited)
}
function inheritedFor(row: TableRow): ConfigBody | null {
  const limit = limitOf(row)
  return limit === undefined ? props.edit!.inherited : setAt(props.edit!.inherited ?? {}, row.form!, limit)
}
// An unfinished number keeps its box, whatever else changes what the line says.
const boxed = (row: TableRow) => !!props.edit && !!row.form &&
  (isUnfinished(row) || limitOf(row) !== undefined || !fromElsewhere(row))
const unsaved = (row: TableRow) => {
  const at = boxed(row) ? row.form : row.reset
  return !!props.edit && !!at && !sameValue(getAt(props.edit.overrides, at), getAt(props.edit.held, at))
}
// What a line without a box holds in the body, which only "Reset" can change.
const ownValue = (row: TableRow): unknown =>
  (!props.edit || !row.reset || boxed(row) ? undefined : getAt(props.edit.overrides, row.reset))
// The lost places that say something of a line: the device's own while its own value stands there, else those
// of the template whose value it shows.
function lostOf(row: TableRow): string[] {
  const at = row.form ?? row.reset
  const own = !!at && getAt(props.edit?.overrides, at) !== undefined
  const source = own ? 'device-override' : row.form && props.edit ? boxSource(row) : row.line?.source
  return (source === 'device-override' ? props.lost : props.lostTemplates?.get(source ?? '')) ?? []
}
const isLost = (row: TableRow) => lostAt(lostOf(row), row.path)
// Only text, where nothing can be typed.
const NOT_SAVED = 'Not saved here.'
const savedText = (row: TableRow) => (isLost(row) ? NOT_SAVED : setText(row))
const ownText = (row: TableRow) => {
  if (isLost(row)) return NOT_SAVED
  return row.line?.secret || ownValue(row) === SAVED_SECRET_MASK ? 'Set' : valueText(ownValue(row))
}
const resetWords = (row: TableRow) => {
  const value = ownValue(row)
  return Array.isArray(value) && value.every(isSettings) ? 'Reset the list' : 'Reset'
}
// Whose value the box shows: this device's, or that of the template named.
function boxSource(row: TableRow): string | undefined {
  const { overrides, inherited, sources } = props.edit!
  if (getAt(overrides, row.form!) !== undefined) return 'device-override'
  if (limitOf(row) !== undefined) return 'all channels'
  const at = sourceKey(inherited, row.form!)
  return at === undefined ? undefined : sources[at]
}
const refused = (row: TableRow) => {
  if (!boxed(row)) return false
  const key = pathKey(row.form!)
  return Object.keys(props.edit!.errors).some((other) => other === key || other.startsWith(`${key}.`))
}

const shown = computed(() => props.comparison ?? null)
const differs = computed(() => shown.value?.differs ?? 0)
// The head of the page says "Nothing set here yet" then, and so does this line.
const nothingSet = computed(() => verdict(shown.value) === 'Nothing set here yet')
const when = computed(() => (shown.value?.read_at ? new Date(shown.value.read_at).toLocaleString() : ''))
const lines = computed(() => shown.value?.lines ?? [])
// A saved or inherited value is set here also where the server lists no line for it: its row says so.
const anySet = computed(() => lines.value.some((line) => line.state !== 'not_set') ||
  groups.value.some((group) => group.key !== ALSO_REPORTED && group.rows.some((row) => row.state !== 'not_set')))

const unchecked = computed(() => {
  const left = lines.value.filter((line) => line.state === 'not_checked')
  const passwords = left.filter(isPassword).length
  const actions = left.some((line) => line.why === 'not_in_reading')
  const other = left.filter((line) => !line.secret && !line.why).length
  return [
    passwords ? `${passwords === 1 ? '1 password is' : `${passwords} passwords are`} not checked: the device never shows ${passwords === 1 ? 'it' : 'them'}.` : '',
    actions ? 'The actions set here are not checked: a reading does not hold them.' : '',
    other ? `${other === 1 ? '1 other setting is' : `${other} other settings are`} not checked.` : '',
  ].filter(Boolean).join(' ')
})

const sourceName = (source: string) => (source === 'device-override' ? 'this device' : source)
const unread = computed(() => !!shown.value && !shown.value.read_at)
const stateWords = (row: TableRow) => (isNotSent(row) ? 'Not sent' : STATE_WORDS[row.state])
const notSent = computed(() => notSentWords(shown.value?.not_sent, false))

const groups = computed(() =>
  tableGroups(
    schema.value, shown.value, props.extra ?? null,
    props.edit ? [props.edit.held, props.edit.overrides, props.edit.inherited ?? {}] : [],
    props.edit?.unfinished,
    props.edit ? [props.edit.held, props.edit.inherited ?? {}] : [],
  ).map((group) => {
    const also = group.key === ALSO_REPORTED
    const set = also ? [] : group.rows.filter(isSetHere)
    // The short name, unless two settings of the group would then read the same.
    const entries = set.slice(0, 4).map((row) => ({
      path: row.path,
      name: set.filter((other) => other.short === row.short).length > 1 ? row.name : row.short,
      value: savedText(row),
    }))
    const settings = group.rows.filter((row) => !row.holder).length
    const count = settings === 1 ? '1 setting' : `${settings} settings`
    // A failed comparison that lists no line does not say what is set here.
    const unknown = !shown.value || (!!shown.value.reason && lines.value.length === 0) ||
      group.rows.some((row) => row.state === 'not_checked')
    const rest = also ? `${group.rows.length} values`
      : set.length === 0 ? (unknown ? count : `nothing set here, ${count}`)
        : set.length > 4 ? ' · …' : ''
    return {
      ...group,
      entries,
      rest,
      differs: group.rows.some((row) => row.state === 'differs'),
      state: groupState(group.rows),
    }
  }))

// A group with a difference is open and any other closed, until a person chooses; the choice stays
// when the next reading changes what differs. A group a box was used in counts as chosen open, and one
// with a line that has an error is open whatever was chosen.
const chosen = ref(new Map<string, boolean>())
const isOpen = (group: TableGroup & { differs: boolean }) =>
  group.rows.some(refused) || (chosen.value.get(group.key) ?? group.differs)
const keepOpen = (key: string) => chosen.value.set(key, true)
function toggle(group: TableGroup & { differs: boolean }) {
  chosen.value.set(group.key, !isOpen(group))
}
const named = ref(new Set<string>())
function showName(path: string) {
  if (!named.value.delete(path)) named.value.add(path)
}

const NAMED = 5
const applyWill = computed(() => {
  const all = 'Send to device writes everything set here that the device has.'
  const passwords = lines.value.some((line) => isPassword(line) && line.state !== 'not_set')
    ? ' Passwords set here are written too, although nobody can see whether they change.'
    : ''
  if (props.readBusy) return `${all} ${CHECKING}${passwords}`
  if (!shown.value?.read_at || shown.value.reason) return `${all} Without a comparison nobody can say what it changes.${passwords}`
  const changes = groups.value.flatMap((group) => group.rows.filter((row) => row.state === 'differs').map((row) => {
    const name = `${group.title} › ${row.name}`
    if (row.line?.why === 'not_on_device') return `${name} (not on the device)`
    const before = row.line?.secret ? undefined : row.line?.device
    return before === undefined ? `${name} to ${setText(row)}` : `${name} from ${valueText(before)} to ${setText(row)}`
  }))
  if (changes.length === 0) return `${all} By the reading of ${when.value} no checked setting changes.${passwords}`
  const more = changes.length > NAMED ? `; and ${changes.length - NAMED} more` : ''
  return `${all} By the reading of ${when.value} it changes: ${changes.slice(0, NAMED).join('; ')}${more}.${passwords}`
})
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; overflow-x: auto; }
.summary { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 12px; background: #f1f5f9; border-radius: 6px; }
.summary.differs { background: #fffbeb; color: #92400e; }
.summary .btn { margin-left: auto; padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.summary .btn:disabled { opacity: 0.5; cursor: not-allowed; }
.will { margin: 12px 0 0; font-size: 14px; }
.failed { margin: 12px 0 0; padding: 12px; background: #fee2e2; color: #991b1b; border-radius: 6px; }
table { width: 100%; margin-top: 12px; border-collapse: collapse; font-size: 14px; }
th, td { padding: 8px; border-bottom: 1px solid #e5e7eb; text-align: left; vertical-align: top; overflow-wrap: anywhere; }
thead th { font-size: 12px; text-transform: uppercase; color: #64748b; }
tbody th { font-weight: 400; }
tbody tr:not(.group) th { padding-left: 24px; }
.group { background: #f9fafb; }
tr.differs { background: #fffbeb; }
.warn { color: #92400e; font-weight: 600; }
.toggle { border: none; background: none; padding: 0; font: inherit; font-weight: 600; color: inherit; cursor: pointer; text-align: left; }
.set-summary { color: #475569; }
.info { width: 18px; height: 18px; border: 1px solid #cbd5e1; border-radius: 999px; background: #fff; color: #64748b; font-size: 12px; line-height: 1; cursor: pointer; }
th code { display: block; font-size: 12px; color: #64748b; }
th small { display: block; color: #64748b; }
.source { margin-left: 6px; padding: 1px 6px; border-radius: 999px; font-size: 11px; background: #e0e7ff; color: #3730a3; white-space: nowrap; }
.set-box { display: flex; align-items: flex-start; gap: 6px; }
.set-box > .field { flex: 1; min-width: 0; }
.set-box > .source { margin-top: 8px; }
.legend { margin: 8px 0 0; font-size: 13px; color: #64748b; }
.reset { margin-left: 8px; border: none; background: none; padding: 0; color: #2563eb; cursor: pointer; font-size: 12px; }
.everything { margin-top: 8px; padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.reset:disabled, .everything:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
