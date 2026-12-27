<template>
  <div class="lists" data-testid="setting-lists">
    <h3>Settings that differ</h3>
    <p v-if="lists.differences.length === 0" class="hint" data-testid="no-differences">
      No setting differs between the compared devices.
    </p>
    <ul v-else data-testid="differences">
      <li v-for="d in inFormOrder(lists.differences, schema)" :key="d.path">
        <strong>{{ name(d.path) }}</strong>: {{ differenceText(d) }}
      </li>
    </ul>
    <details v-if="lists.onlySome.length > 0" data-testid="only-some">
      <summary>Settings only some device types have ({{ lists.onlySome.length }})</summary>
      <ul>
        <li v-for="s in inFormOrder(lists.onlySome, schema)" :key="s.path">
          <strong>{{ name(s.path) }}</strong>: {{ s.types.join(', ') }}
        </li>
      </ul>
    </details>
    <details v-if="lists.notInTemplate.length > 0" data-testid="not-in-template">
      <summary>
        The same on every device that has it, but not in the template ({{ lists.notInTemplate.length }})
      </summary>
      <ul>
        <li v-for="s in inFormOrder(lists.notInTemplate, schema)" :key="s.path">
          <strong>{{ name(s.path) }}</strong>: {{ NOT_IN_TEMPLATE_REASONS[s.reason] ?? s.reason }}
        </li>
      </ul>
    </details>
  </div>
</template>

<script setup lang="ts">
import type { SettingLists } from '@/api/commonSettings'
import type { ConfigSchema } from '@/api/typedConfig'
import { settingName } from '@/utils/reading'
import { NOT_IN_TEMPLATE_REASONS, differenceText, inFormOrder } from '@/utils/settingLists'

// What the compared devices do not share. `schema` is the form of a template for all devices, whose
// titles name the settings; without it they are named from their keys.
const props = defineProps<{ lists: SettingLists; schema: ConfigSchema | null }>()

// A list item is named by its id, which the path holds.
const name = (path: string) => settingName(path, props.schema, {}, undefined)
</script>

<style scoped>
.lists { display: flex; flex-direction: column; gap: 8px; }
h3 { font-size: 15px; margin: 8px 0 0; }
ul { margin: 4px 0 0; padding-left: 20px; display: flex; flex-direction: column; gap: 4px; overflow-wrap: anywhere; }
summary { cursor: pointer; }
.hint { color: #475569; font-size: 13px; margin: 0; }
</style>
