<template>
  <span :class="['status-badge', `status-${notKnown ? 'not-known' : task.status}`]">{{ notKnown ? 'Not known' : task.status }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ProvisioningTask } from '@/api/provisioning'

const props = defineProps<{ task: ProvisioningTask }>()

// The server keeps a setup whose end nobody saw as failed. The page says that the end is not known. A canceled
// task stays canceled whatever its agent reports afterwards.
const notKnown = computed(() =>
  props.task.status === 'failed' && props.task.error !== 'canceled' && props.task.result?.not_known === true)
</script>

<style scoped>
.status-badge { padding: 2px 8px; border-radius: 4px; font-size: 12px; font-weight: 500; white-space: nowrap; }
.status-pending { background: #fef3c7; color: #92400e; }
.status-running { background: #dbeafe; color: #1e40af; }
.status-completed { background: #d1fae5; color: #065f46; }
.status-failed { background: #fee2e2; color: #991b1b; }
.status-not-known { background: #e5e7eb; color: #374151; }
</style>
