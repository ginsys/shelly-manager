<template>
  <section class="configuration" data-testid="configuration-card">
    <h2>Configuration</h2>
    <p class="note">
      How this server is set up. Read only. Change a setting where it comes from, then restart the server. The networks,
      the search time and the log level can also be changed above, without a restart, where no configuration fixes them.
      Settings that only the Wi-Fi agent uses are not shown here.
    </p>
    <p v-if="error" class="err" data-testid="configuration-error">The configuration could not be read: {{ error }}</p>
    <template v-if="configuration">
      <p class="file">Settings file: <code>{{ configuration.settings_file }}</code></p>
      <p v-if="configuration.page_values_unread" class="err" data-testid="page-values-unread">The values set on this page could not be read, so a search network, search time or log level shown as default may be another value now.</p>
      <component :is="part.folded ? 'details' : 'div'" v-for="part in parts" :key="part.title">
        <component :is="part.folded ? 'summary' : 'h3'">{{ part.title }} ({{ part.count }})</component>
        <table v-if="part.count">
          <thead>
            <tr><th scope="col">Setting</th><th scope="col">Value</th><th scope="col">From</th></tr>
          </thead>
          <tbody v-for="group in part.groups" :key="group.name">
            <tr><th class="group" colspan="3" scope="colgroup">{{ group.name }}</th></tr>
            <tr
              v-for="setting in group.settings"
              :key="setting.name"
              :class="{ changed: setting.origin !== 'default' }"
              :data-testid="`setting-${setting.name}`"
            >
              <td><code>{{ setting.name }}</code></td>
              <td class="value">{{ setting.value }}</td>
              <td class="from">{{ from(setting) }}</td>
            </tr>
          </tbody>
        </table>
      </component>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { getConfiguration, type Configuration, type Setting } from '@/api/admin'
import { errorEnvelopeMessage } from '@/api/errorBody'

// The page raises it after a change that the card shows, such as a new admin key.
const props = defineProps<{ reload?: number }>()

const configuration = ref<Configuration | null>(null)
const error = ref('')

function grouped(settings: Setting[]) {
  const found: { name: string; settings: Setting[] }[] = []
  for (const setting of settings) {
    const last = found[found.length - 1]
    if (last?.name === setting.group) last.settings.push(setting)
    else found.push({ name: setting.group, settings: [setting] })
  }
  return found
}

// What somebody or something set comes first; the defaults are folded away.
const parts = computed(() => [false, true].map(folded => {
  const settings = (configuration.value?.settings ?? []).filter(s => (s.origin === 'default') === folded)
  const title = folded ? 'At their default' : 'Not at their default'
  return { title, folded, count: settings.length, groups: grouped(settings) }
}))

function from({ origin, variable }: Setting): string {
  switch (origin) {
    case 'default': return 'default'
    case 'file': return 'settings file'
    case 'variable': return `variable ${variable}`
    case 'secret_file': return `secret file (${variable})`
    case 'changed_on_page': return 'changed on the Admin page, until the server restarts'
    case 'changed_while_running': return 'changed while the server runs, until restart'
    case 'set_on_page': return 'set on this page'
  }
}

// A reading that answers after a newer one was asked for is dropped.
let latest = 0

async function load() {
  const asked = ++latest
  error.value = ''
  try {
    const answer = await getConfiguration()
    if (asked === latest) configuration.value = answer
  } catch (e: any) {
    const message = (await errorEnvelopeMessage(e?.response?.data)) || e?.message
    if (asked !== latest) return
    configuration.value = null
    error.value = message
  }
}

onMounted(load)
watch(() => props.reload, load)
</script>

<style scoped>
.configuration { margin-top: 24px; }
.configuration h2 { font-size: 16px; margin: 0 0 4px; }
.note { max-width: 40rem; color: #4b5563 }
.err { color: #b91c1c }
h3, summary { font-size: 14px; font-weight: 600; margin: 12px 0 0; }
summary { cursor: pointer; }
table { border-collapse: collapse; width: 100%; max-width: 60rem; }
th, td { text-align: left; padding: 3px 8px; vertical-align: top; overflow-wrap: anywhere; }
.group { padding-top: 14px; border-bottom: 1px solid #d1d5db; }
td:first-child { border-left: 3px solid transparent; white-space: nowrap; }
.changed td:first-child { border-left-color: #2563eb; }
.changed .from { font-weight: 600; }
/* A row stacks on a narrow screen: name, value, then where it came from. */
@media (max-width: 600px) {
  thead { display: none; }
  table, tbody, tr, th, td { display: block; }
  tr { padding: 4px 0; }
  td { padding: 0 8px; border-left: 3px solid transparent; }
  td:first-child { white-space: normal; }
  .changed td { border-left-color: #2563eb; }
  .from { color: #4b5563; }
}
</style>
