<template>
  <div>
    <p :id="noteId" data-note="not-on">{{ notOnText(types) }}</p>
    <details v-if="older" class="which">
      <summary>Which devices?</summary>
      Older firmware: {{ older }}.
    </details>
  </div>
</template>

<script setup lang="ts">
// The note beside a setting that not every device in use can take. The names of the devices with an
// older firmware are one step away, so the line stays short.
import { computed } from 'vue'
import type { NotOnType } from '@/api/typedConfig'
import { notOnText } from '@/utils/config-form'

const props = defineProps<{ noteId: string; types: NotOnType[] }>()
const older = computed(() => props.types.flatMap(type => type.older_firmware ?? []).join(', '))
</script>

<style scoped>
p { margin: 0; }
.which { margin-top: 2px; color: #475569; }
.which summary { cursor: pointer; width: fit-content; }
</style>
