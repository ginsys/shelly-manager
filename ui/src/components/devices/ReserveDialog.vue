<template>
  <div class="modal-overlay" @keydown.esc="close">
    <div class="modal" role="dialog" aria-modal="true" aria-labelledby="reserve-title" data-testid="reserve-dialog">
      <h2 id="reserve-title">Reserve an address</h2>

      <!-- The most serious state comes first. -->
      <div v-if="down || failure || (applied && applied.applied !== 'yes')" class="trouble" role="alert" data-testid="reserve-trouble">
        <p v-if="down && uncertain === 'apply'">
          <strong>DHCP does not run on the router now.</strong> The restart can still be under way: wait.
        </p>
        <p v-else-if="down">
          <strong>DHCP can be down for the whole network.</strong> Start Kea on the router (Services, Kea DHCP){{ canApply ? ', or press Try again.' : '.' }}
        </p>
        <p v-if="applied && applied.applied !== 'yes'">{{ notApplied }}</p>
        <p v-if="applied && applied.applied !== 'yes' && applied.service === 'unknown'">
          The state of the DHCP service could not be read.
        </p>
        <p v-if="failure">{{ failure }}</p>
      </div>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>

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
        <button v-if="!busy && (!state || uncertain)" class="btn" data-testid="reserve-read" @click="read">Read again</button>
        <button v-if="canApply" class="btn" data-testid="reserve-apply" :disabled="!!busy || !!uncertain" @click="apply">
          {{ tried ? 'Try again' : 'Put into effect' }}
        </button>
        <button v-if="state?.proposal" class="btn primary" data-testid="reserve-save" :disabled="!!busy || !!uncertain || !changes" @click="save">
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
import { forgetUnapplied, markUnapplied, unappliedOf } from '@/composables/useUnapplied'

const props = defineProps<{ deviceId: number }>()
const emit = defineEmits<{ close: []; changed: [] }>()

const BLOCKED: Partial<Record<ReservationState['blocked'], string>> = {
  no_mac: 'The device list has no hardware address for this device, so nothing can be reserved.',
  kea_off: 'Kea is switched off on the router, so nothing can be saved or put into effect.',
  kea_own_file: 'Kea uses its own configuration file on the router, so nothing can be saved or put into effect.',
  kea_stopped: 'Kea does not run on the router, so nothing can be saved.',
  range_unusable: 'The range set for reservations leaves the network or meets a pool, so no new reservation can be made.',
}
const BUSY = { reading: 'Reading the router…', saving: 'Saving…', applying: 'Putting into effect. This can take a minute.' }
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

function show(next: ReservationState) {
  state.value = next
  address.value = next.proposal?.ip ?? ''
}

// What the server says where it answered with an error. An empty text stands for no answer at all: then it
// is not known what happened.
function serverWords(e: any): string {
  const error = e?.response?.data?.error
  return !error?.code || error.code === 'REQUEST_TIMEOUT' ? '' : error.message || error.code
}

async function fetchState() {
  try {
    show(await getDeviceReservation(props.deviceId))
  } catch (e: any) {
    state.value = null
    notice.value = `${notice.value} Could not read the router: ${serverWords(e) || 'no answer'}.`.trim()
  }
}

async function read() {
  busy.value = 'reading'
  notice.value = ''
  failure.value = ''
  applied.value = null
  uncertain.value = ''
  await fetchState()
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

const unapplied = computed(() => unappliedOf(props.deviceId))
const down = computed(() => state.value?.blocked === 'kea_stopped' || applied.value?.service === 'stopped')
// Only where something of this device is saved, and Kea takes settings. A stopped Kea is what a failed apply
// leaves, and applying again is the way back.
const canApply = computed(() => {
  const s = state.value
  if (!s?.reservation || s.blocked === 'kea_off' || s.blocked === 'kea_own_file') return false
  // The router marks nothing until the device asks it again, so an apply that answered "yes" counts too.
  return !!unapplied.value || down.value || (s.in_effect !== 'yes' && applied.value?.applied !== 'yes')
})
const inEffect = computed(() => {
  if (unapplied.value === 'saved') return 'Not yet: saved, not in effect.'
  if (unapplied.value) return 'Not known: a save was sent, and nothing was put into effect since.'
  if (applied.value?.applied === 'yes' || state.value?.in_effect === 'yes') return 'Yes'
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
  try {
    applied.value = await applyRouter()
    if (applied.value.applied === 'yes') forgetUnapplied()
    if (applied.value.applied === 'unknown') uncertain.value = 'apply'
  } catch (e: any) {
    const words = serverWords(e)
    failure.value = words
      ? `Nothing was sent: ${words}.`
      : 'No answer to putting it into effect. The restart can still be under way. Wait, then press Read again.'
    if (!words) uncertain.value = 'apply'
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

// Enter must not save: the focus starts on Close.
const closeButton = ref<HTMLButtonElement>()
onMounted(() => {
  closeButton.value?.focus()
  void read()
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
