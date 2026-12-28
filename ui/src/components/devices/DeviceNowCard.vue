<template>
  <div class="card" data-testid="now-card">
    <div class="head">
      <h2>Now</h2>
      <span v-if="askedAt" class="hint">asked from the device {{ new Date(askedAt).toLocaleTimeString() }}</span>
      <div class="spacer" />
      <button type="button" class="btn" @click="emit('refresh')">Refresh</button>
    </div>

    <div v-if="statusRead.state === 'pending'" class="hint" data-testid="status-pending">Reading from the device...</div>
    <div v-else-if="statusRead.state === 'failed'" class="error" data-testid="status-failed">{{ statusRead.message }}</div>
    <!-- A device without a meter fails the energy read as a matter of course, so only "the device did not
         answer" is shown (and the status says the same). -->
    <div v-if="energyRead.state === 'failed' && energyRead.message" class="error" data-testid="energy-failed">
      {{ energyRead.message }}
    </div>

    <div v-if="tiles.length" class="tiles">
      <div v-for="tile in tiles" :key="tile.label" class="tile" data-testid="tile">
        <span class="label">{{ tile.label }}</span> <span class="value">{{ tile.value }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { DeviceEnergy, DeviceStatus } from '@/api/devices'

// What the device answers now. A value it does not report has no tile.
type ReadState = { state: 'pending' | 'done' | 'failed'; message?: string }
const props = defineProps<{
  status: DeviceStatus | null
  statusRead: ReadState
  energy: DeviceEnergy | null
  energyRead: ReadState
  // When the status on screen was read.
  askedAt: string | null
  // The generation in words, empty where it is not known.
  generation: string
}>()
const emit = defineEmits<{ refresh: [] }>()

function duration(seconds: number): string {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} ${days === 1 ? 'day' : 'days'} ${hours} h`
  if (hours > 0) return `${hours} h ${mins} min`
  return `${mins} min`
}

const tiles = computed(() => {
  const s = props.status
  const e = props.energy
  const out: { label: string; value: string }[] = []
  const add = (label: string, value: number | undefined, show: (v: number) => string) => {
    if (value !== undefined) out.push({ label, value: show(value) })
  }
  // The list comes in no fixed order.
  const switches = [...(s?.switches ?? [])].sort((a, b) => a.id - b.id)
  for (const sw of switches) {
    out.push({ label: switches.length > 1 ? `Switch ${sw.id + 1}` : 'Switch', value: sw.output ? 'On' : 'Off' })
  }
  add('Power', e?.power, (v) => `${v.toFixed(1)} W`)
  add('Voltage', e?.voltage, (v) => `${v.toFixed(1)} V`)
  add('Current', e?.current, (v) => `${v.toFixed(2)} A`)
  // A first-generation device counts from its last start. For a later one Shelly does not say.
  const used = props.generation === 'first generation' ? 'Used since the last start' : 'Energy used'
  add(used, e?.total, (v) => `${v.toFixed(2)} kWh`)
  add('Total Returned', e?.total_returned, (v) => `${v.toFixed(2)} kWh`)
  // A status with no temperature of the device itself says 0; a second-generation device reports them
  // per switch.
  add('Temperature', s?.temperature || switches.find((sw) => sw.temperature)?.temperature, (v) => `${v}°C`)
  if (s?.wifi) {
    const { connected, ssid, rssi } = s.wifi
    const network = ssid && rssi !== undefined ? `${ssid} (${rssi} dBm)` : ssid
    const value = connected === false ? 'Not connected' : network
    if (value) out.push({ label: 'Wi-Fi', value })
  }
  if (s?.mqtt) out.push({ label: 'MQTT', value: s.mqtt.connected ? 'Connected' : 'Disconnected' })
  if (s?.cloud) out.push({ label: 'Shelly cloud', value: s.cloud.connected ? 'Connected' : 'Disconnected' })
  add('Running since', s?.uptime, duration)
  return out
})
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 16px; }
.head { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.head h2 { margin: 0; font-size: 16px; }
.spacer { flex: 1; }
.hint { color: #64748b; font-size: 13px; }
.error { color: #b91c1c; margin-bottom: 8px; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font: inherit; }
.tiles { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 8px; }
.tile { display: flex; flex-direction: column; gap: 2px; padding: 10px 12px; background: #f9fafb; border-radius: 6px; min-width: 0; }
.label { color: #64748b; font-size: 12px; }
.value { font-size: 16px; font-weight: 600; overflow-wrap: anywhere; }
</style>
