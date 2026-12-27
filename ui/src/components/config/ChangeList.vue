<template>
  <div class="changes">
    <div v-if="count > 3 && !open">
      {{ count }} settings changed
      <button type="button" class="link" data-testid="changes-show" @click="open = true">show</button>
    </div>
    <template v-else>
      <div v-for="change in items" :key="change.path" class="line" data-testid="change-line">
        <span class="name">{{ settingName(change.path, schema, reading, change.expected) }}:</span>
        <template v-if="isHidden(change)">changed, not shown</template>
        <template v-else>
          <ConfigValue :value="withoutMasks(change.expected)" :path="change.path" :schema="schemaAt(change.path, schema)" />
          →
          <ConfigValue :value="withoutMasks(change.actual)" :path="change.path" :schema="schemaAt(change.path, schema)" />
        </template>
      </div>
      <div v-if="own?.length" data-testid="change-own">
        {{ items.length > 0 ? 'Also changed' : 'Changed' }}, in the device's own names: {{ own.join(', ') }}
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import ConfigValue from './ConfigValue.vue'
import type { ReadingChange } from '@/api/deviceConfig'
import type { ConfigSchema } from '@/api/typedConfig'
import { isHidden, schemaAt, settingName } from '@/utils/reading'
import { MASK } from '@/utils/templateFromImport'

// Changed settings under the names of the form. expected is the value before, actual the one after.
const props = defineProps<{
  items: ReadingChange[]
  // Changed paths that have no name in the form.
  own?: string[]
  schema: ConfigSchema | null
  // The settings after the change, which name the items of a list.
  reading?: unknown
}>()
const open = ref(false)
const count = computed(() => props.items.length + (props.own?.length ?? 0))

// A secret inside a section that came or went is masked too: it is said to be there, never shown as its mask.
function withoutMasks(value: unknown): unknown {
  if (value === MASK) return 'not shown'
  if (Array.isArray(value)) return value.map(withoutMasks)
  if (value === null || typeof value !== 'object') return value
  return Object.fromEntries(Object.entries(value).map(([key, child]) => [key, withoutMasks(child)]))
}
</script>

<style scoped>
.line { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px; }
.name { font-weight: 600; }
.link { border: none; background: none; padding: 0; color: #2563eb; cursor: pointer; font: inherit; }
</style>
