<template>
  <main style="padding:16px">
    <h1>Admin Settings</h1>
    <WifiAgentsCard />
    <ScheduledCheckCard />
    <RouterCard />
    <PageSettingsCard @changed="changes++" />
    <p v-if="noAdminKey" class="note">
      This server runs without an admin key (security.admin_auth: none), so there is no key to rotate.
    </p>
    <template v-else>
    <h2 class="key-heading">Admin key</h2>
    <form @submit.prevent="onRotate">
      <label for="admin-new-key">New admin key</label>
      <input
        id="admin-new-key"
        v-model="newKey"
        data-testid="admin-new-key"
        type="password"
        autocomplete="new-password"
        spellcheck="false"
      />
      <label for="admin-new-key-confirm">Repeat new admin key</label>
      <input
        id="admin-new-key-confirm"
        v-model="repeatKey"
        data-testid="admin-new-key-confirm"
        type="password"
        autocomplete="new-password"
        spellcheck="false"
      />
      <p v-if="mismatch" class="err" data-testid="admin-rotate-mismatch">The two keys do not match.</p>
      <p v-if="edgeSpace" class="err" data-testid="admin-rotate-edge-space">A key cannot start or end with a space.</p>
      <button type="submit" data-testid="admin-rotate-submit" :disabled="!canRotate">Rotate</button>
    </form>
    <p class="note" data-testid="admin-rotate-note">
      The new key applies to the running server only and is kept in memory: when the server restarts, the key from
      its configuration is back. Other browsers and tools that use the old key stop working until they are given the
      new key. This browser remembers the new key until you choose Forget key or the server refuses it.
    </p>
    <p
      :class="{ ok: ok, err: !ok }"
      data-testid="admin-rotate-message"
      aria-live="polite"
    >{{ message }}</p>
    </template>
    <ConfigurationCard :reload="changes" />
  </main>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { rotateAdminKey } from '@/api/admin'
import { noAdminKey } from '@/api/serverAuth'
import { errorEnvelopeDetails, errorEnvelopeMessage } from '@/api/errorBody'
import ScheduledCheckCard from '../components/ScheduledCheckCard.vue'
import RouterCard from '../components/RouterCard.vue'
import ConfigurationCard from '../components/ConfigurationCard.vue'
import PageSettingsCard from '../components/PageSettingsCard.vue'
import WifiAgentsCard from '../components/provisioning/WifiAgentsCard.vue'

// The configuration card reads again after a change: it shows the new value, or that the key was changed.
const changes = ref(0)
const newKey = ref('')
const repeatKey = ref('')
const loading = ref(false)
const message = ref('')
const ok = ref(false)

// The key reaches the server in a header, which loses leading and trailing whitespace. The server
// would store " k3y " as typed and then refuse every client that sends it, this browser included, so
// such a key is never sent. Spaces inside the key are fine and the key is otherwise sent as typed.
const edgeSpace = computed(() => newKey.value !== '' && newKey.value !== newKey.value.trim())
const mismatch = computed(() => repeatKey.value !== '' && repeatKey.value !== newKey.value)
const canRotate = computed(
  () => !loading.value && newKey.value !== '' && !edgeSpace.value && newKey.value === repeatKey.value
)

async function onRotate() {
  // A submit does not have to go through the button, so the rules are checked again here.
  if (!canRotate.value) return
  loading.value = true
  message.value = ''
  try {
    await rotateAdminKey(newKey.value)
    changes.value++
    ok.value = true
    message.value = 'Admin key rotated. This browser now uses the new key.'
    newKey.value = ''
    repeatKey.value = ''
  } catch (e:any) {
    ok.value = false
    // A validation refusal has its reason in `details`, the other refusals in `message`.
    const body = e?.response?.data
    message.value = (await errorEnvelopeDetails(body)) || (await errorEnvelopeMessage(body)) || e?.message || 'Rotation failed'
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
form { display:flex; flex-direction:column; gap:8px; align-items:flex-start; margin:8px 0; max-width:24rem; }
input { width:100%; }
.key-heading { font-size:16px; margin:24px 0 4px; }
.note { max-width:40rem; color:#4b5563 }
.ok { color:#065f46 }
.err { color:#b91c1c }
</style>
