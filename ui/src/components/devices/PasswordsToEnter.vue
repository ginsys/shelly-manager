<template>
  <p v-if="readable && !failed" class="quiet" data-testid="passwords-readable">Passwords are stored readable: no encryption key is set.</p>
  <div v-if="failed" class="notice" role="alert" data-testid="passwords-failed">
    <p>The list of passwords to enter again could not be loaded.</p>
    <button type="button" class="btn" @click="read">Try again</button>
  </div>
  <div v-else-if="places.length > 0" class="notice" data-testid="passwords-to-enter">
    <strong>Passwords to enter again</strong>
    <p>These are not saved here. Type each one again.</p>
    <ShortList v-slot="{ item }" :items="places">
      <router-link :to="pageOf(item)">{{ lineOf(item) }}</router-link>
    </ShortList>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { getPasswordsToEnter, type LostPlace } from '@/api/passwords'
import ShortList from '@/components/backup/ShortList.vue'

const places = ref<LostPlace[]>([])
const failed = ref(false)
const readable = ref(false)

// Only the answer of the latest read counts: an older one could hide a newer failure.
let reads = 0

async function read() {
  const mine = ++reads
  try {
    const answer = await getPasswordsToEnter()
    if (mine !== reads) return
    places.value = answer.places
    readable.value = answer.storedReadable
    failed.value = false
  } catch {
    if (mine === reads) failed.value = true
  }
}

function pageOf({ kind, id }: LostPlace): string {
  if (kind === 'template') return `/templates/${id}`
  if (kind === 'channel') return `/notifications/channels/${id}`
  // The device page keeps its login card closed unless the address asks for it.
  return kind === 'device_settings' ? `/devices/${id}/settings` : `/devices/${id}?login`
}

function lineOf({ kind, name, missing }: LostPlace): string {
  const what = kind === 'template' ? 'Template' : kind === 'channel' ? 'Channel' : 'Device'
  return `${what} ${name}: ${missing.join(', ')}`
}

onMounted(read)
defineExpose({ read })
</script>

<style scoped>
.notice {
  margin: 0 0 12px;
  padding: 10px 12px;
  border: 1px solid #f59e0b;
  border-radius: 6px;
  background: #fffbeb;
  color: #334155;
}
.quiet { margin: 0 0 12px; color: #64748b; font-size: 13px; }
.notice p { margin: 4px 0; }
.notice a { color: #2563eb; }
.btn { padding: 6px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
</style>
