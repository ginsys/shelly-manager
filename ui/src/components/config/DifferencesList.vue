<template>
  <section v-for="group in groups" :key="group.kind" :data-testid="`differences-${group.kind}`">
    <h2>{{ group.title }}</h2>
    <p class="words">{{ group.words }}</p>
    <label v-if="selectable" class="tick">
      <input
        type="checkbox"
        :data-testid="`tick-all-${group.kind}`"
        :disabled="disabled"
        :checked="group.devices.every((d) => selected.includes(d.id))"
        @change="tick(group.devices.map((d) => d.id), $event)"
      />
      Tick all
    </label>
    <article v-for="d in group.devices" :key="d.id" class="card" :data-testid="`differences-device-${d.id}`">
      <h3>
        <input
          v-if="selectable"
          type="checkbox"
          :data-testid="`tick-${d.id}`"
          :aria-label="`Tick ${d.name || `Device ${d.id}`}`"
          :disabled="disabled"
          :checked="selected.includes(d.id)"
          @change="tick([d.id], $event)"
        />
        <template v-if="d.gone">{{ d.name || `Device ${d.id}` }} (deleted since this check)</template>
        <router-link v-else :to="`/devices/${d.id}/settings`" class="rowlink">{{ d.name || `Device ${d.id}` }}</router-link>
      </h3>
      <p v-if="d.read_at" class="small">Read {{ ageOf(d.read_at) }}{{ d.before_send ? ', before the last send.' : '' }}</p>
      <p v-if="d.not_sent?.model" data-testid="not-on-model">{{ notSentWords({ model: d.not_sent.model }, false) }}</p>
      <p v-if="d.reason">{{ d.reason }}</p>
      <p v-else-if="!d.read_at">No reading of this device is stored, so nothing is compared.</p>
      <p v-else-if="d.rows.length === 0">No difference found in this reading.</p>
      <table v-else>
        <thead>
          <tr><th scope="col">Setting</th><th scope="col">Set here</th><th scope="col">On the device</th></tr>
        </thead>
        <tbody>
          <tr v-for="row in d.rows" :key="row.path">
            <th scope="row">{{ row.name }}</th>
            <td>{{ setText(row) }}</td>
            <td>{{ deviceText(row) }}</td>
          </tr>
        </tbody>
      </table>
    </article>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { DifferingDevice } from '@/api/devices'
import type { ConfigSchema } from '@/api/typedConfig'
import { notSentWords } from '@/utils/notSent'
import { ageOf } from '@/utils/settingsSent'
import { deviceText, differingRows, setText } from '@/utils/settingsTable'

// Devices with their settings that differ. It loads nothing: the caller gives the devices, their
// differing lines and the schemas that name them. A caller that sends asks for tick boxes and holds the
// ticked ids; without that there is nothing to tick.
const props = withDefaults(defineProps<{
  devices: DifferingDevice[]
  schemas: Record<string, ConfigSchema>
  selectable?: boolean
  disabled?: boolean
  selected?: number[]
}>(), { selected: () => [] })
const emit = defineEmits<{ 'update:selected': [ids: number[]] }>()

function tick(ids: number[], event: Event) {
  const on = (event.target as HTMLInputElement).checked
  const others = props.selected.filter((id) => !ids.includes(id))
  emit('update:selected', on ? [...others, ...ids] : others)
}

const KINDS = [
  { kind: 'run', title: 'Drifted', words: 'At this check the device had something else than the saved settings.' },
  { kind: 'drifted', title: 'Drifted', words: 'The device has something else than what was sent to it.' },
  {
    kind: 'not_sent',
    title: 'Not sent yet',
    words: 'Saved here, not confirmed on the device. Where the last reading can be compared, its differences are shown.',
  },
] as const

const groups = computed(() => KINDS
  .map((group) => ({
    ...group,
    devices: props.devices.filter((d) => d.kind === group.kind)
      .map((d) => ({ ...d, rows: differingRows(props.schemas[d.schema] ?? null, d) })),
  }))
  .filter((group) => group.devices.length > 0))
</script>

<style scoped>
h2 { font-size: 16px; margin: 8px 0 0; }
h3 { font-size: 15px; margin: 0; }
p { margin: 4px 0; }
.words { color: #475569; }
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 12px; margin-top: 8px; overflow-x: auto; }
.small { font-size: 12px; color: #475569; }
.tick { display: inline-flex; gap: 6px; align-items: center; font-size: 13px; }
h3 input { margin-right: 8px; }
.rowlink { color: #2563eb; text-decoration: none; }
.rowlink:hover { text-decoration: underline; }
table { width: 100%; border-collapse: collapse; table-layout: fixed; }
th, td { text-align: left; vertical-align: top; padding: 6px 8px; border-top: 1px solid #f1f5f9; overflow-wrap: anywhere; }
thead th { border-top: 0; font-size: 12px; color: #475569; }
tbody th { font-weight: 500; }
</style>
