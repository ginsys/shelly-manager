<template>
  <div class="tab" data-testid="tab-settings">
    <div class="toolbar">
      <div class="spacer" />
      <span v-if="sendOffered && !sending && offWhy" class="why" data-testid="apply-off-why">
        {{ offWhy }}
      </span>
      <span v-else-if="sendOffered && !changed" class="writes" data-testid="send-writes">
        Writes everything set here that the device has.
      </span>
      <button
        v-if="sendOffered"
        class="btn primary"
        data-testid="send-to-device"
        @click="handleSend"
        :disabled="noAddress || store.loading || deviceBeingRead || changed || saving || sending || templateBusy"
        :title="noAddress ? NO_ADDRESS : changed ? 'Save or discard your changes first.' : deviceBeingRead ? 'Off until the read of the device is done.' : undefined"
      >
        Send to device
      </button>
    </div>
    <p v-if="sendOffered && !changed && networkWarning" class="warn" data-testid="send-network-warning">
      {{ networkWarning }}
    </p>

    <ErrorDisplay
      :error="actionError"
      :show-retry="false"
      data-testid="config-action-error"
      @dismiss="clearActionError"
    />

    <!-- Outside the loading states below, so a refresh keeps what is open in them. Keyed by device. -->
    <DeviceTemplatesLine
      v-if="store.status"
      :key="`templates-${deviceId}`"
      :device-id="deviceId"
      :templates="store.templates"
      :off="templatesOff"
      :writing="saving || sending"
      :change="changeTemplate"
    />

    <DeviceSettingsTable
      ref="table"
      :key="String(deviceId)"
      :device-id="deviceId"
      :comparison="store.comparison"
      :not-read="notRead"
      :extra="readingExtra"
      :apply-offered="sendOffered"
      :note="shownAfterApply?.note"
      :read-busy="!!lastRead?.busy || !!shownAfterApply?.busy || store.comparing > 0"
      :read-error="lastRead?.failed ? lastRead.reason : undefined"
      :read-off="store.loading || noAddress"
      :edit="lineEdit"
      @read="readAgain"
      @schema="schema = $event ?? null; schemaPending = $event === undefined"
      @set="setLine"
      @reset="resetLine"
      @incomplete="setIncomplete"
      @reset-all="resetEverything"
    />

    <div v-if="store.loading" class="card state">Loading...</div>
    <!-- The store sets its error only when a load fails; an action failure shows in the error panel above. -->
    <div v-else-if="store.error" class="card state error">{{ store.error }}</div>

    <!-- The last reading of the device. Own state, so a refresh of the page above neither hides it nor
         closes what is open in it. Keyed by device: a late answer for the device shown before reaches a
         card that is gone. -->
    <DeviceReadingCard
      :key="String(deviceId)"
      ref="readingCard"
      :device-id="deviceId"
      :read-error="lastRead?.failed ? lastRead.reason : undefined"
      :apply-note="shownAfterApply?.note"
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
      :off="templateBusy ? 'Off until the page is up to date.' : undefined"
      :errors="barErrors"
      :also-sent="alsoSent"
      :network-warning="networkWarning"
      :send-off="noAddress ? NO_ADDRESS : deviceBeingRead ? 'Off until the read of the device is done.' : undefined"
      :sending="sending"
      :progress="progress"
      :end="sendEnd"
      @save="handleSaveOverrides()"
      @send="handleSaveAndSend"
      @discard="discardChanges"
      @dismiss="sendEnd = null"
    />
  </div>
</template>

<script setup lang="ts">
import { NO_ADDRESS } from '../utils/deviceStatus'
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useDeviceConfigNewStore } from '@/stores/deviceConfigNew'
import DeviceReadingCard from '@/components/config/DeviceReadingCard.vue'
import DeviceSettingsTable from '@/components/config/DeviceSettingsTable.vue'
import DeviceTemplatesLine from '@/components/config/DeviceTemplatesLine.vue'
import {
  afterApplyOf, applyRefused, applyStarted, deviceBusy, lateWritesOf, readingShown, readSettingsOf, settingsReadOf, wroteLate,
} from '@/components/devices/settingsReads'
import ErrorDisplay from '@/components/shared/ErrorDisplay.vue'
import { usePageError, useLateResult } from '@/composables/useNotice'
import SettingsChangeBar from '@/components/config/SettingsChangeBar.vue'
import {
  deleteAt, formErrorKey, getAt, hasAt, isSettings, nullRemovedSecrets, pathKey, sameValue,
  savedAddressErrors, setAt, validateOverrides,
  type ConfigPath,
} from '@/utils/config-form'
import { settingName, settingsChanges } from '@/utils/settingsChanges'
import { allChannelsLimit, CUT_OFF, goesAlong, joinsNetwork } from '@/utils/settingsTable'
import { deviceSilent, notSentWhileRead, sendAnswered, sendFailed, type SendEnd } from '@/utils/sendOutcome'
import { TemplateSaveError, type FieldError } from '@/api/templates'
import {
  applyDeviceConfigNew, deleteDeviceOverridesNew, getDeviceOverridesNew, setDeviceOverridesNew,
} from '@/api/configNew'
import { StaleOverridesError } from '@/api/staleErrors'
import type { ConfigSchema } from '@/api/typedConfig'

const route = useRoute()
const store = useDeviceConfigNewStore()
// False while the device page shows another tab: this one stays, out of sight.
// notRead: why the reading that is shown is not one of now, as the head of the page says it.
const props = withDefaults(defineProps<{ shown?: boolean; notRead?: string; noAddress?: boolean }>(),
  { shown: true, notRead: '', noAddress: false })

// Follows the route: the router reuses this component when the address changes from one device
// to another, and every save, apply and template change below must target the device on screen.
const deviceId = computed<number | string>(() => route.params.id as string)
// What the lines of the table write: the body a save sends.
const overridesData = ref<Record<string, any>>({})
// The schema of the device, which the table loads.
const schema = ref<ConfigSchema | null>(null)
// True until the table's first answer about it. Save waits: a clear sent before then skips the check for
// required passwords.
const schemaPending = ref(true)
const table = ref<InstanceType<typeof DeviceSettingsTable> | null>(null)
const saving = ref(false)
// Lines whose box holds no complete number.
const incomplete = ref<Record<string, string>>({})
// The number of the newest write: only that one may turn the boxes on again.
let writes = 0
// True from a save that worked until the next change.
const saved = ref(false)
// Fields the server refused on the last Save, as the template page lists them.
const saveErrors = ref<FieldError[]>([])
// The same refusals keyed for the lines, by relay id, against the body that was sent: the server names
// a list item by its position in that body, and an edit made since must not move them to another item.
const refusedKeys = ref<Record<string, string>>({})
// The overrides as they were saved, which the required-field check reads. Only a load of them sets it.
const overridesHeld = ref<Record<string, any>>({})
// The revision of overridesHeld when it was loaded from the server.
const overridesRevisionHeld = ref<number | undefined>(undefined)
// Set when the server refused a save as stale (409), even if masked JSON looks identical (e.g. secret change).
const saveRefusedStale = ref(false)
// True while a template is added or removed: nothing else is written meanwhile.
const templateBusy = ref(false)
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

// A failed action shows as an error panel under the toolbar. It goes to the app notice after the page was
// left or while another tab is shown.
const { error: actionError, setError: setActionError, clearError: clearActionError } = usePageError(() => !props.shown)
// What the last send came to. It is a result, not an error: an end nobody can know is neither a failure
// nor a success. It stays until Dismiss, the next change or the next send, on this device only.
const sendEnd = ref<SendEnd | null>(null)
// One flag from the press to the end of a send, so two quick presses are one.
const sending = ref(false)
const progress = ref('')
const bar = ref<InstanceType<typeof SettingsChangeBar> | null>(null)
const reportLateResult = useLateResult(() => !props.shown)

function loadOverrides(body: Record<string, any> | null | undefined, revision?: number) {
  overridesData.value = JSON.parse(JSON.stringify(body || {}))
  overridesHeld.value = JSON.parse(JSON.stringify(body || {}))
  overridesRevisionHeld.value = revision
  saveRefusedStale.value = false
  incomplete.value = {}
}

// What the buffer changes against the saved overrides it started from.
const changes = computed(() => {
  const limit = (body: Record<string, any>) => allChannelsLimit(schema.value, store.comparison ?? null, body, store.inherited)
  return settingsChanges(overridesHeld.value, overridesData.value, store.inherited, schema.value,
    { before: limit(overridesHeld.value), after: limit(overridesData.value) })
})
// An unfinished number is a change not saved, although the body holds the saved value.
// A saved section without a setting is in no change line, and "Reset everything" still has to remove it.
const emptied = computed(() =>
  Object.keys(overridesData.value).length === 0 && Object.keys(overridesHeld.value).length > 0)
const changed = computed(() =>
  emptied.value || changes.value.length > 0 || Object.keys(incomplete.value).length > 0)
watch(changed, (now) => {
  emit('editing', now)
  if (now) {
    saved.value = false
  } else {
    saveErrors.value = []
    refusedKeys.value = {}
    // An outdated change typed back by hand: the boxes go on to what is saved now.
    if (
      saveRefusedStale.value ||
      canonical(store.overrides ?? {}) !== canonical(overridesHeld.value) ||
      (store.overridesRevision !== undefined && overridesRevisionHeld.value !== undefined && store.overridesRevision !== overridesRevisionHeld.value)
    ) {
      loadOverrides(store.overrides, store.overridesRevision)
    }
  }
})

// A refresh never rewrites an open change (ginsys/shelly-manager#855). Without one the buffer is the saved
// overrides, and every change of the store lands here. Discard, Save and a device change load
// for themselves, so none of them depends on this watch.
watch([() => store.overrides, () => store.overridesRevision], ([newOverrides, newRev]) => {
  if (!changed.value) loadOverrides(newOverrides, newRev)
}, { immediate: true, deep: true })

// The saved overrides differ from the ones these changes started from, so a save would overwrite them. Key
// order is ignored by sorting the keys. `canonicalize` in utils/jcs.ts is not used: it throws on a lone
// surrogate, a depth over 64 and an undefined member, and a throw inside a computed would break the page.
const canonical = (v: unknown) =>
  JSON.stringify(v, (_k, x) => (isSettings(x) ? Object.fromEntries(Object.keys(x).sort().map((k) => [k, x[k]])) : x))
const overridesStale = computed(() =>
  changed.value && (
    saveRefusedStale.value ||
    canonical(store.overrides ?? {}) !== canonical(overridesHeld.value) ||
    (store.overridesRevision !== undefined && overridesRevisionHeld.value !== undefined && store.overridesRevision !== overridesRevisionHeld.value)
  ))
// Every further edit ends the last result, not only the first one, an undo included: an end can arrive while
// changes are open. A reload of the saved values, with nothing open before or after, is no edit.
const edited = computed(() => canonical([overridesData.value, incomplete.value]))
watch([edited, changed], ([, open], [, wasOpen]) => { if (open || wasOpen) sendEnd.value = null })

const errors = computed(() => ({
  ...(schema.value?.properties
    ? validateOverrides(schema.value.properties, overridesData.value, store.inherited, overridesHeld.value)
    : {}),
  ...savedAddressErrors(overridesData.value, overridesHeld.value),
  ...incomplete.value,
}))
const barErrors = computed(() => [
  ...saveErrors.value,
  ...Object.entries(errors.value).map(([path, message]) => ({ path, message })),
].map((err: FieldError & { name?: string }) => ({ ...err, name: err.name ?? settingName(err.path, schema.value) })))
const valid = computed(() =>
  !schemaPending.value && Object.keys(errors.value).length === 0)
// Why no template can be added or removed now.
const templatesOff = computed(() => {
  if (saving.value || sending.value) return 'Off while settings are saved or sent.'
  return templateBusy.value || store.loading ? 'Off until the page is up to date.' : undefined
})

const lineEdit = computed(() => ({
  overrides: overridesData.value,
  held: overridesHeld.value,
  inherited: store.inherited,
  sources: store.inheritedSources,
  errors: { ...refusedKeys.value, ...errors.value },
  unfinished: Object.keys(incomplete.value),
  disabled: saving.value || templateBusy.value,
}))

// The body without a line's value.
const without = (path: ConfigPath) => deleteAt(overridesData.value, path, overridesHeld.value)

// A saved list of actions that sets addresses, or none, is the device's own: the mask reads the same for
// any addresses, so it never counts as equal to the template's.
const holdsAddresses = (kept: unknown) =>
  Array.isArray(kept) && kept.some((action) => isSettings(action) && action.secret_urls !== undefined)
function setLine(path: ConfigPath, value: unknown) {
  const kept = getAt(overridesHeld.value, path)
  const inherited = hasAt(store.inherited, path) && sameValue(getAt(store.inherited, path), value)
  const own = kept !== undefined && (sameValue(kept, value) || holdsAddresses(kept))
  overridesData.value = inherited && !own
    ? without(path)
    : setAt(overridesData.value, path, value)
}
function setIncomplete(path: ConfigPath, now: boolean) {
  const { [pathKey(path)]: _was, ...others } = incomplete.value
  incomplete.value = now ? { ...others, [pathKey(path)]: 'Enter a complete number.' } : others
  if (!now) return
  // What was typed before the number broke off is not saved either: the saved value stands.
  const kept = getAt(overridesHeld.value, path)
  overridesData.value = kept === undefined ? without(path) : setAt(overridesData.value, path, kept)
}
function resetLine(path: ConfigPath) {
  setIncomplete(path, false)
  overridesData.value = without(path)
}

// An open change like any other: the bar lists it, and nothing is written before a press there.
function resetEverything() {
  incomplete.value = {}
  overridesData.value = {}
  bar.value?.focus()
}

function discardChanges() {
  saveErrors.value = []
  refusedKeys.value = {}
  loadOverrides(store.overrides, store.overridesRevision)
}

const savedText = computed(() => {
  if (!saved.value) return undefined
  return store.status?.pending_changes ? 'Saved here. Not on the device yet: press "Send to device".' : 'Saved here.'
})

// What a send writes beside the open changes, by the comparison. It tells only where the device was read,
// and read after the last send.
const comparisonKnown = computed(() => !deviceBeingRead.value && !!store.comparison?.read_at &&
  !store.comparison.reason && !shownAfterApply.value && !lastRead.value?.failed)
// A send is offered while something saved here was not sent, and where the device is known to differ: a send
// that left settings out ends with nothing pending, and the device may still drift from the rest.
const sendOffered = computed(() => !!store.status?.pending_changes ||
  (comparisonKnown.value && (store.comparison?.differs ?? 0) > 0))
const along = computed(() => goesAlong(schema.value, store.comparison ?? null,
  changes.value.map((change) => change.path.replace(/#/g, '')), [overridesData.value, store.inherited ?? {}]))
const NAMED = 5
const alsoSent = computed(() => {
  if (!comparisonKnown.value) return 'What else differs on the device is not known. Everything set here that the device has is sent.'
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
const networkWarning = computed(() => {
  if (changes.value.some(joinsNetwork) || (comparisonKnown.value && along.value.joins)) {
    return `This changes how the device joins your network. ${CUT_OFF}`
  }
  const wifiSetHere = [overridesData.value, store.inherited]
    .some((body) => Object.keys(body?.wifi ?? {}).some((key) => joinsNetwork({ path: `wifi.${key}` })))
  // The device never shows its Wi-Fi password, so a password set here can never be compared. It can be a new
  // one only while something saved here was not sent yet: without that, the device already took it. Where the
  // device differs, a send is offered anyway and writes the password again.
  const passwordSet = [overridesData.value, store.inherited].some((body) => Object.keys(body?.wifi ?? {}).includes('password'))
  const unsure = comparisonKnown.value
    ? passwordSet && (store.status?.pending_changes !== false || sendOffered.value)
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

// "Read again" reads the device and the page. The reloads after a write fetch only what the manager holds.
function readAgain() {
  if (!deviceBusy(deviceId.value)) void readSettingsOf(deviceId.value)
  table.value?.reloadSchema()
  void handleRefresh()
}

// The reads of this device, whoever asked for them, and what an apply left to read. Both are kept outside the
// page (components/devices/settingsReads.ts).
const lastRead = computed(() => settingsReadOf(deviceId.value))
const shownAfterApply = computed(() => afterApplyOf(deviceId.value))
// No apply while the shown device is read, or while the table is still the one from before that read.
const deviceBeingRead = computed(() => deviceBusy(deviceId.value) || store.comparing > 0)
const offWhy = computed(() => {
  if (props.noAddress) return NO_ADDRESS
  if (changed.value) return 'Save or discard your changes first.'
  return deviceBeingRead.value ? 'Send to device is off until the read of the device is done.' : ''
})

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

// A failure or an apply result that arrives after the page moved to another device is still shown:
// the apply changed a physical device. The error panel names its device in its context line, and the
// result card names it when it is not the device on screen.

// Stores one added or removed template at once; nothing is sent to the device. True when it was stored and
// this device is still shown.
async function changeTemplate(what: 'add' | 'remove', template: { id: number }): Promise<boolean> {
  if (templateBusy.value) return false
  const id = deviceId.value
  const generation = routeGeneration
  templateBusy.value = true
  clearActionError()
  try {
    await (what === 'add' ? store.addTemplate(id, template.id) : store.removeTemplate(id, template.id))
    if (routeGeneration !== generation) {
      wroteLate(id)
      return false
    }
    await handleRefresh()
    return routeGeneration === generation
  } catch (e: any) {
    setActionError(e, { action: what === 'add' ? 'Add template' : 'Remove template', resource: 'Device', resourceId: id })
    // The server may have stored the change before the answer failed: the page shows what it holds now.
    if (routeGeneration === generation) await handleRefresh()
    else wroteLate(id)
    return false
  } finally {
    if (routeGeneration === generation) templateBusy.value = false
  }
}

// True once the changes are saved. thenSend: a send follows, which reads the page again after it.
async function handleSaveOverrides(thenSend = false): Promise<boolean> {
  if (saving.value || templateBusy.value || !changed.value || !valid.value || overridesStale.value) return false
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
    const heldRevision = overridesRevisionHeld.value
    sent = nullRemovedSecrets(overridesData.value, held, schema.value)
    // With nothing left the clear request says so: a body that leaves a password out would keep it.
    const nothingLeft = Object.keys(overridesData.value).length === 0
    // Where the server gave no revision (older server or mock), keep the pre-read check.
    if (heldRevision === undefined) {
      const { overrides: now, revision: nowRev } = await getDeviceOverridesNew(id)
      if (canonical(now ?? {}) !== canonical(held)) {
        if (routeGeneration !== generation) throw new Error('The saved overrides changed, so nothing was saved.')
        store.overrides = now
        store.overridesRevision = nowRev
        void store.fetchComparison(id)
        return false
      }
    }
    // The store holds the device on screen: the answer for one that was left must not reach it.
    if (routeGeneration !== generation) {
      if (nothingLeft) {
        await (heldRevision !== undefined ? deleteDeviceOverridesNew(id, heldRevision) : deleteDeviceOverridesNew(id))
      } else {
        await (heldRevision !== undefined ? setDeviceOverridesNew(id, sent, heldRevision) : setDeviceOverridesNew(id, sent))
      }
      wroteLate(id)
      return true
    }
    if (nothingLeft) {
      await (heldRevision !== undefined ? store.clearOverrides(id, heldRevision) : store.clearOverrides(id))
    } else {
      await (heldRevision !== undefined ? store.saveOverrides(id, sent, heldRevision) : store.saveOverrides(id, sent))
    }
    if (routeGeneration !== generation) {
      wroteLate(id)
      return true
    }
    loadOverrides(store.overrides, store.overridesRevision)
    saving.value = false
    saved.value = true
    if (!thenSend) await handleRefresh()
    return true
  } catch (e: any) {
    if (e instanceof StaleOverridesError) {
      const stillHere = routeGeneration === generation
      if (stillHere) {
        saveRefusedStale.value = true
        store.overrides = e.current
        store.overridesRevision = e.revision
        void store.fetchComparison(id)
      }
      if (!stillHere || !props.shown) {
        setActionError(e, { action: 'Save overrides', resource: 'Device', resourceId: id })
      }
      return false
    }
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
  let silent = false
  try {
    // The store holds the device on screen: a send to another one must not put that one into its loading state.
    end = sendAnswered(await (here() ? store.apply(id) : applyDeviceConfigNew(id)), savedFirst)
  } catch (e) {
    end = sendFailed(e, savedFirst)
    silent = deviceSilent(e)
  }
  // Nothing was sent to a silent device: its reading is not old, and it is not asked again.
  if (silent) applyRefused(id)
  report(id, generation, end)
  // A send that did not answer may have written: what is shown of the device may be old.
  if (here()) await handleRefresh()
  else {
    wroteLate(id)
    emit('changed')
  }
  // Whatever else the send came to, it may have changed the device.
  if (!silent) void readSettingsOf(id)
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
  schema.value = null
  schemaPending.value = true
  saving.value = false
  saved.value = false
  saveErrors.value = []
  refusedKeys.value = {}
  templateBusy.value = false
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
</style>
