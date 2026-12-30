<template>
  <section class="router" data-testid="router-card">
    <h2>Router</h2>
    <p class="note">
      The OPNsense router whose address reservations this server reads. It is set in the server's settings, not
      here. Test changes nothing on the router. Optional, and only for OPNsense: everything else works without a router.
    </p>
    <button type="button" data-testid="router-test" :disabled="testing" @click="onTest">
      {{ testing ? 'Testing...' : 'Test' }}
    </button>
    <p :class="ok ? 'ok' : 'err'" data-testid="router-result" aria-live="polite">{{ words }}</p>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { testRouter, type RouterResult } from '@/api/dhcp'
import { errorEnvelopeMessage } from '@/api/errorBody'

const WORDS: Record<RouterResult, string> = {
  not_configured: 'Not set up. The server has no router in its settings.',
  no_answer: 'The router does not answer.',
  certificate: "The router's certificate does not check out.",
  key_refused: 'The router refuses the key.',
  no_right: 'The key may not read the Kea reservations.',
  no_network: 'The router has no Kea network with the set address.',
  range_outside: 'The address range does not lie within the network.',
  pool_overlap: 'The address range meets an address pool of the router.',
  unreadable: "The router's answer cannot be read.",
  ok: "The router answers, the key may read, and the range is free of the router's pools."
}

const testing = ref(false)
const words = ref('')
const ok = ref(false)

async function onTest() {
  testing.value = true
  words.value = ''
  ok.value = false
  try {
    const result = await testRouter()
    ok.value = result === 'ok'
    words.value = WORDS[result]
  } catch (e: any) {
    const reason = (await errorEnvelopeMessage(e?.response?.data)) || e?.message
    words.value = `The test could not run: ${reason}`
  } finally {
    testing.value = false
  }
}
</script>

<style scoped>
.router { margin-top: 24px; }
.router h2 { font-size: 16px; margin: 0 0 4px; }
.note { max-width: 40rem; color: #4b5563 }
.ok { color: #065f46 }
.err { color: #b91c1c }
</style>
