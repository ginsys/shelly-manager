<template>
  <div class="modal-overlay" @keydown.esc="close">
    <div class="modal" role="dialog" aria-modal="true" aria-labelledby="reserve-title" data-testid="reserve-dialog">
      <h2 id="reserve-title">Reserve an address</h2>

      <!-- The most serious state comes first. -->
      <div v-if="down || failure || (applied && applied.applied !== 'yes')" class="trouble" role="alert" data-testid="reserve-trouble">
        <p v-if="down">
          <strong>DHCP can be down for the whole network.</strong> <template v-if="uncertain === 'apply'">The restart can still be under way: wait.</template>
          <template v-else>Start Kea on the router (Services, Kea DHCP){{ canApply ? `, or press ${applyLabel}.` : '.' }}</template>
        </p>
        <p v-if="applied && applied.applied !== 'yes'">{{ notApplied }}</p>
        <p v-if="applied && applied.applied !== 'yes' && applied.service === 'unknown'">
          The state of the DHCP service could not be read.
        </p>
        <p v-if="failure">{{ failure }}</p>
      </div>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>
      <p v-if="!state && applied?.applied === 'yes' && !unapplied" class="notice">What is saved on the router was put into effect.</p>

      <template v-if="state">
        <dl v-if="state.reservation">
          <dt>Saved on the router</dt>
          <dd data-testid="reserve-saved">Yes: {{ state.reservation.ip || 'no address' }}</dd>
          <dt>In effect</dt>
          <dd data-testid="reserve-in-effect">{{ inEffect }}</dd>
          <dt>Used by the device</dt>
          <dd data-testid="reserve-used">{{ used }}</dd>
        </dl>
        <p v-for="other in state.elsewhere" :key="other.network" class="hint">
          The router also reserves {{ other.ip }} for this device in the network {{ other.network }}. It stays as it is.
        </p>
        <p v-if="BLOCKED[state.blocked]" class="warning">{{ BLOCKED[state.blocked] }}</p>

        <template v-if="state.proposal">
          <p class="hint">
            The device has {{ state.device_address || 'no known address' }} now. A new address has to be free and in
            the range {{ state.range_start }} to {{ state.range_end }}.
          </p>
          <table>
            <thead>
              <tr><th /><th v-if="state.reservation">On the router</th><th>{{ state.reservation ? 'New' : 'To be saved' }}</th></tr>
            </thead>
            <tbody>
              <tr>
                <th>Hardware address</th>
                <td v-if="state.reservation">{{ mac }}</td>
                <td>{{ mac }}</td>
              </tr>
              <tr
                v-for="row in rows"
                :key="row.name"
                :class="{ changed: row.changed }"
                :data-testid="row.changed ? 'reserve-change' : undefined"
              >
                <th>{{ row.name }}</th>
                <td v-if="state.reservation">{{ row.old || '(empty)' }}</td>
                <td v-if="row.name === 'Address'">
                  <input v-model="address" aria-label="Address" data-testid="reserve-address" :disabled="!!busy" />
                </td>
                <td v-else>{{ row.new || '(empty)' }}</td>
              </tr>
            </tbody>
          </table>
          <p v-if="state.hostname_unusable" class="hint">The name the device reports cannot be a host name.</p>
          <p class="warning">
            Saving restarts the DHCP service of the router for a moment. It also puts into effect what somebody saved
            there and did not apply yet.
            <template v-if="canApply">{{ applyLabel }} does the same without saving anything.</template>
          </p>
          <p v-if="full" class="warning">
            No address of the range is free. Free one on the router, then press Read again.
          </p>
        </template>
        <p v-else-if="canApply" class="warning">
          Putting it into effect restarts the DHCP service of the router, and also puts into effect what somebody saved
          there and did not apply yet.
        </p>
        <p v-if="state.proposal || canApply" class="hint">
          A device takes its new address only when it asks the router again, for example after a restart. Shelly
          Manager does not restart it.
        </p>
      </template>

      <p v-if="busy" class="hint" role="status">{{ BUSY[busy] }}</p>

      <div class="modal-actions">
        <button ref="closeButton" class="btn" data-testid="reserve-close" :disabled="busy === 'saving' || busy === 'applying'" @click="close">
          Close
        </button>
        <button v-if="!busy && (!state || uncertain || full)" class="btn" data-testid="reserve-read" @click="read">Read again</button>
        <button v-if="canApply" class="btn" data-testid="reserve-apply" :disabled="!!busy || !!uncertain" @click="send(apply)">
          {{ applyLabel }}
        </button>
        <button v-if="state?.proposal" class="btn primary" data-testid="reserve-save" :disabled="!!busy || !!uncertain || !changes" @click="send(save)">
          {{ state.reservation ? 'Change the reservation' : 'Save the reservation' }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  applyRouter, getDeviceReservation, saveDeviceReservation,
  type ReservationState, type ReservationValues, type RouterApplied,
} from '@/api/dhcp'
import { applyStarted, markUnapplied, sendFor, sendingFor, unappliedOf } from '@/composables/useUnapplied'

const props = defineProps<{ deviceId: number; mac: string }>()
const emit = defineEmits<{ close: []; changed: [] }>()

const BLOCKED: Partial<Record<ReservationState['blocked'], string>> = {
  no_mac: 'The device list has no hardware address for this device, so nothing can be reserved.',
  kea_off: 'Kea is switched off on the router, so nothing can be saved or put into effect.',
  kea_own_file: 'Kea uses its own configuration file on the router, so nothing can be saved or put into effect.',
  kea_stopped: 'Kea does not run on the router, so nothing can be saved.',
  range_unusable: 'The range set for reservations leaves the network or meets a pool, so no new reservation can be made.',
}
const BUSY = {
  waiting: 'Waiting for what was sent to the router. This can take a minute.',
  reading: 'Reading the router…',
  saving: 'Saving…',
  applying: 'Putting into effect. This can take a minute.',
}
const AGAIN = 'Read the router again before you save a second time.'
const WHY_NOT_SAVED: Record<string, string> = {
  refused: 'The router turned the values down',
  key_refused: 'The router refuses the key',
  no_right: 'The key may not save reservations',
  failed: 'The router did not take it',
}

const state = ref<ReservationState | null>(null)
const address = ref('')
const busy = ref<'' | keyof typeof BUSY>('')
const notice = ref('')
// The answer of the last apply of this dialog, and why there is none.
const applied = ref<RouterApplied | null>(null)
const failure = ref('')
// What was sent and may still be on its way. Nothing more is sent until the person reads the router again.
const uncertain = ref<'' | 'save' | 'apply'>('')
// Putting into effect was tried and did not answer "yes".
const tried = ref(false)
const applyLabel = computed(() => tried.value ? 'Try again' : 'Put into effect')
// Kea does not run, as the newest answer that says something about it has it. A read that fails leaves it.
const down = ref(false)
// The reservation that the last apply covered.
const covered = ref('')

function show(next: ReservationState) {
  // Where Kea is off or uses its own file, the server says nothing about the service.
  if (next.blocked !== 'kea_off' && next.blocked !== 'kea_own_file') down.value = next.blocked === 'kea_stopped'
  state.value = next
  address.value = next.proposal?.ip ?? ''
}

// What the server says where it answered with an error. An empty text stands for no answer at all: then it
// is not known what happened.
function serverWords(e: any): string {
  const error = e?.response?.data?.error
  if (!error?.code || error.code === 'REQUEST_TIMEOUT') return ''
  return typeof error.details === 'string' ? error.details : error.message || error.code
}

async function fetchState() {
  try {
    const next = await getDeviceReservation(props.deviceId)
    show(next)
    // Without a router the page of a device shows nothing of one.
    if (!next.configured) {
      emit('changed')
      emit('close')
    }
    return true
  } catch (e: any) {
    state.value = null
    notice.value = `${notice.value} Could not read the router: ${serverWords(e) || 'no answer'}.`.trim()
    return false
  }
}

async function read() {
  busy.value = 'reading'
  notice.value = ''
  // What the last apply left is kept until the router was read again, and a "yes" also after that.
  if (await fetchState()) {
    failure.value = ''
    if (applied.value?.applied !== 'yes') applied.value = null
    uncertain.value = ''
  }
  busy.value = ''
}

const wanted = computed<ReservationValues>(() => ({
  ip: address.value.trim(),
  hostname: state.value?.proposal?.hostname ?? '',
  description: state.value?.proposal?.description ?? '',
}))
const rows = computed(() => {
  const old = state.value?.reservation
  return ([['Address', 'ip'], ['Host name', 'hostname'], ['Description', 'description']] as const).map(([name, key]) => ({
    name, old: old?.[key], new: wanted.value[key], changed: !!old && old[key] !== wanted.value[key],
  }))
})
const changes = computed(() => !!wanted.value.ip && (!state.value?.reservation || rows.value.some((row) => row.changed)))

const full = computed(() => !!state.value?.proposal && !state.value.proposal.ip)
const unapplied = computed(() => unappliedOf(props.deviceId))
// A "yes" counts for the reservation that the apply covered, while Kea runs and takes settings.
const appliedNow = computed(() =>
  applied.value?.applied === 'yes' && !down.value && state.value?.blocked !== 'kea_off' &&
  state.value?.blocked !== 'kea_own_file' && covered.value === JSON.stringify(state.value?.reservation))
// Only where something of this device is saved, and Kea takes settings. A stopped Kea is what a failed apply
// leaves, and applying again is the way back.
const canApply = computed(() => {
  const s = state.value
  if (!s?.reservation || s.blocked === 'kea_off' || s.blocked === 'kea_own_file') return false
  // The router marks nothing until the device asks it again, so an apply that answered "yes" counts too.
  // After an apply that answered "no" the button stays, whatever the router marks.
  return !!unapplied.value || down.value || applied.value?.applied === 'no' || (s.in_effect !== 'yes' && !appliedNow.value)
})
const inEffect = computed(() => {
  if (unapplied.value === 'saved') return 'Not yet: saved, not in effect.'
  if (unapplied.value === 'sent') return 'Not known: a save was sent, and nothing was put into effect since.'
  if (unapplied.value) return 'Not known: it was not confirmed that it was put into effect.'
  if (appliedNow.value || state.value?.in_effect === 'yes') return 'Yes'
  return 'The router does not say whether it is in effect.'
})
const used = computed(() => {
  if (state.value?.used === 'yes') return 'Yes'
  if (state.value?.used === 'no') return `Not yet: the device has ${state.value.device_address || 'another address'}.`
  return 'The router does not say.'
})
const notApplied = computed(() => {
  if (applied.value?.why === 'key_refused') return 'The router refuses the key, so nothing was put into effect.'
  if (applied.value?.why === 'no_right') return 'The key may not restart the DHCP service, so nothing was put into effect.'
  return applied.value?.applied === 'unknown'
    ? 'It is not known whether it was put into effect: the restart can still be under way. Wait, then press Read again.'
    : 'Putting it into effect failed.'
})

async function apply() {
  busy.value = 'applying'
  failure.value = ''
  applied.value = null
  uncertain.value = ''
  covered.value = JSON.stringify(state.value?.reservation)
  const ended = applyStarted(props.deviceId)
  try {
    applied.value = await applyRouter()
    if (applied.value.service !== 'unknown') down.value = applied.value.service === 'stopped'
    if (applied.value.applied === 'yes') ended(true)
    if (applied.value.applied === 'unknown') {
      ended(false)
      uncertain.value = 'apply'
    }
  } catch (e: any) {
    const words = serverWords(e)
    const blocked = BLOCKED[e?.response?.data?.error?.details?.blocked as ReservationState['blocked']]
    failure.value = blocked
      ? `Nothing was sent. ${blocked}`
      : words
        ? `Nothing was sent: ${words}.`
        : 'No answer to putting it into effect. The restart can still be under way. Wait, then press Read again.'
    if (!words) {
      ended(false)
      uncertain.value = 'apply'
    }
  }
  tried.value = applied.value?.applied !== 'yes'
  // Read before anything can be sent again.
  await fetchState()
  busy.value = ''
  emit('changed')
}

async function save() {
  const sent = wanted.value
  busy.value = 'saving'
  notice.value = ''
  uncertain.value = ''
  try {
    const answer = await saveDeviceReservation(props.deviceId, state.value?.reservation ?? null, sent)
    if (answer.saved !== 'no') markUnapplied(props.deviceId, answer.saved === 'yes' ? 'saved' : 'sent')
    if (answer.saved === 'unknown') uncertain.value = 'save'
    if (answer.state) show(answer.state)
    else await fetchState()
    if (answer.saved === 'yes') {
      emit('changed')
      await apply()
      return
    }
    notice.value = answer.saved === 'no'
      ? `Nothing was saved. ${WHY_NOT_SAVED[answer.why] ?? answer.why}${answer.router_text ? `: ${answer.router_text}` : ''}.`
      : `It is not known whether it was saved: the write can still be on its way. ${AGAIN}`
  } catch (e: any) {
    const words = serverWords(e)
    if (e?.response?.data?.error?.code === 'RESERVATION_CHANGED' && e.response.data.error.details) {
      show(e.response.data.error.details)
      notice.value = 'Nothing was saved: the router holds something else than this page showed. Check the values and save again.'
    } else if (words) {
      notice.value = `Nothing was saved: ${words}.`
    } else {
      notice.value = 'No answer to the save, and nothing was sent a second time.'
      await fetchState()
      const held = state.value?.reservation
      const there = !!held && held.ip === sent.ip && held.hostname === sent.hostname && held.description === sent.description
      markUnapplied(props.deviceId, there ? 'saved' : 'sent')
      if (!there) {
        uncertain.value = 'save'
        notice.value = `${notice.value} ${AGAIN}`
      }
    }
  }
  busy.value = ''
  emit('changed')
}

function close() {
  if (busy.value !== 'saving' && busy.value !== 'applying') emit('close')
}

// The page can be left while something is on its way: it is kept for the next dialog of this device.
const send = (work: () => Promise<void>) => sendFor(props.deviceId, work)

// Enter must not save: the focus starts on Close.
const closeButton = ref<HTMLButtonElement>()
onMounted(async () => {
  closeButton.value?.focus()
  const sent = sendingFor(props.deviceId)
  if (sent) {
    busy.value = 'waiting'
    await sent
    emit('changed')
  }
  await read()
})
</script>

<style scoped>
.modal-overlay { position: fixed; inset: 0; background: rgba(15, 23, 42, 0.35); display: flex; align-items: center; justify-content: center; padding: 16px; z-index: 50; }
.modal { width: min(640px, 100%); max-height: calc(100vh - 32px); overflow-y: auto; background: #fff; border-radius: 12px; border: 1px solid #e5e7eb; padding: 14px; }
h2 { font-size: 16px; margin: 0; }
p { margin: 8px 0; }
dl { display: grid; grid-template-columns: max-content 1fr; gap: 6px 16px; margin: 10px 0; }
dt { color: #64748b; font-size: 13px; }
dd { margin: 0; }
table { width: 100%; border-collapse: collapse; margin: 8px 0; }
th, td { text-align: left; padding: 4px 8px 4px 0; vertical-align: top; overflow-wrap: anywhere; }
thead th, tbody th { color: #64748b; font-size: 13px; font-weight: 400; }
tr.changed td { background: #fef3c7; }
.hint { color: #64748b; font-size: 13px; }
.warning, .notice { color: #92400e; }
.trouble { color: #b91c1c; border: 1px solid #fecaca; background: #fef2f2; border-radius: 8px; padding: 0 10px; margin-top: 8px; }
.modal-actions { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: 8px; padding-top: 12px; border-top: 1px solid #e5e7eb; margin-top: 12px; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
.btn.primary { background: #2563eb; color: white; border-color: #2563eb; }
.btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
