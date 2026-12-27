<template>
  <div class="changes">
    <div v-if="items.length > 3 && !open">
      {{ items.length }} settings changed
      <button type="button" class="link" data-testid="changes-show" @click="open = true">show</button>
    </div>
    <template v-else>
      <div v-for="change in items" :key="change.path" class="line" data-testid="change-line">
        <span class="name">{{ settingName(change.path, schema, reading, change.expected) }}:</span>
        <template v-if="isHidden(change)">changed, not shown</template>
        <template v-else>
          <ConfigValue :value="change.expected" :path="change.path" :schema="schemaAt(change.path, schema)" />
          →
          <ConfigValue :value="change.actual" :path="change.path" :schema="schemaAt(change.path, schema)" />
        </template>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import ConfigValue from './ConfigValue.vue'
import type { ReadingChange } from '@/api/deviceConfig'
import type { ConfigSchema } from '@/api/typedConfig'
import { isHidden, schemaAt, settingName } from '@/utils/reading'

// Changed settings under the names of the form. expected is the value before, actual the one after.
defineProps<{
  items: ReadingChange[]
  schema: ConfigSchema | null
  // The settings after the change, which name the items of a list.
  reading?: unknown
}>()
const open = ref(false)
</script>

<style scoped>
.line { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px; }
.name { font-weight: 600; }
.link { border: none; background: none; padding: 0; color: #2563eb; cursor: pointer; font: inherit; }
</style>
