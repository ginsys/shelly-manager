<template>
  <div class="page-settings">
    <div v-if="loadError" class="err" role="alert" data-testid="settings-load-error">
      {{ loadError }} <button type="button" data-testid="settings-retry" @click="load">Retry</button>
    </div>
    <template v-else-if="answer">
      <section v-for="card in cards" :key="card.title" class="card">
        <h2>{{ card.title }}</h2>
        <div v-for="setting in card.settings" :key="setting.name" :data-testid="`page-setting-${setting.name}`">
          <form v-if="editing === setting.name && !fixed(setting)" @submit.prevent="save(setting.name)">
            <label :for="`set-${setting.name}`">{{ labels[setting.name] }}</label>
            <select v-if="setting.name === 'logging.level'" :id="`set-${setting.name}`" v-model="typed" :disabled="saving">
              <option v-for="level in ['debug', 'info', 'warn', 'error']" :key="level">{{ level }}</option>
            </select>
            <input v-else :id="`set-${setting.name}`" v-model="typed" :disabled="saving" type="text" spellcheck="false" />
            <button type="submit" data-testid="save" :disabled="saving">Save</button>
            <button type="button" data-testid="cancel" :disabled="saving" @click="editing = ''">Cancel</button>
          </form>
          <p v-else>
            {{ labels[setting.name] }}: <strong data-testid="value">{{ shown(setting) }}</strong>
            <span class="from" data-testid="from">{{ from(setting) }}</span>
            <button v-if="!fixed(setting)" type="button" data-testid="change" :disabled="saving" @click="edit(setting)">
              Change
            </button>
            <button
              v-if="setting.origin === 'set_on_page'"
              type="button"
              data-testid="reset"
              :disabled="saving"
              @click="reset(setting.name)"
            >Back to the default</button>
          </p>
          <p v-if="setting.page_value_unused" class="note" data-testid="unused">
            A value set on this page is stored and not used.
          </p>
          <p v-if="failed === setting.name" class="err" role="alert" data-testid="save-error">
            {{ saveError }}
          </p>
        </div>
        <p v-if="card.note && card.settings.some(s => !fixed(s))" class="note" data-testid="card-note">{{ card.note }}</p>
      </section>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { getPageSettings, resetPageSetting, setPageSetting, type PageSetting, type PageSettings } from '@/api/admin'

// The page shows a changed value in its other cards too.
const emit = defineEmits<{ changed: [] }>()

const labels: Record<PageSetting['name'], string> = {
  'discovery.networks': 'Networks to search',
  'discovery.timeout': 'Wait for a device to answer',
  'logging.level': 'Log level',
}

const answer = ref<PageSettings | null>(null)
const loadError = ref('')
const editing = ref('')
const typed = ref('')
const saving = ref(false)
const failed = ref('')
const saveError = ref('')

const cards = computed(() => {
  const all = answer.value?.settings ?? []
  // The server takes over a level that another server saved with its look for joined devices.
  const others = answer.value?.several_servers
    ? ' Another server of this database takes a new level over within a few seconds, unless its configuration fixes one.'
    : ''
  return [
    {
      title: 'Search for devices',
      note: 'A search that is running finishes with the values it started with.',
      settings: all.filter(s => s.name !== 'logging.level'),
    },
    {
      title: 'Log',
      note: `With warn or error, the log leaves out information lines, also many that the guides tell you to look for.${others}`,
      settings: all.filter(s => s.name === 'logging.level'),
    },
  ]
})

const fixed = (s: PageSetting) => s.origin !== 'default' && s.origin !== 'set_on_page'

function shown({ name, value }: PageSetting) {
  if (name === 'discovery.timeout') return `${value} seconds`
  return value || 'none'
}

function from({ origin, variable }: PageSetting): string {
  switch (origin) {
    case 'default': return 'Default'
    case 'set_on_page': return 'Set on this page'
    case 'file': return '🔒 Fixed by the settings file'
    case 'variable': return `🔒 Fixed by the variable ${variable}`
    case 'secret_file': return `🔒 Fixed by the secret file that ${variable} names`
  }
}

async function load() {
  loadError.value = ''
  answer.value = null
  try {
    answer.value = await getPageSettings()
  } catch (e: any) {
    loadError.value = `The settings could not be read: ${e?.message || 'unknown error'}`
  }
}

function edit(setting: PageSetting) {
  editing.value = setting.name
  typed.value = setting.value
  failed.value = ''
}

async function send(name: string, change: () => Promise<PageSettings>) {
  saving.value = true
  failed.value = ''
  try {
    answer.value = await change()
    editing.value = ''
  } catch (e: any) {
    saveError.value = `${e?.refused ? 'Not saved' : 'Saving was not confirmed'}: ${e?.message || 'unknown error'}`
    failed.value = name
    // The change may have reached the server, with only the answer lost. What was typed stays, so say what
    // counts now.
    try {
      answer.value = await getPageSettings()
      const now = answer.value.settings.find(s => s.name === name)
      if (!e?.refused && now) saveError.value += `. The server uses ${shown(now)} now.`
    } catch {
      if (!e?.refused) saveError.value += '. The value in use could not be read.'
    }
  } finally {
    saving.value = false
    emit('changed')
  }
}

const save = (name: string) => send(name, () => setPageSetting(name, typed.value))
const reset = (name: string) => {
  editing.value = ''
  return send(name, () => resetPageSetting(name))
}

onMounted(load)
</script>

<style scoped>
.card { margin-top: 24px; }
.card h2 { font-size: 16px; margin: 0 0 4px; }
.card p, form { margin: 8px 0; max-width: 40rem; }
form { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.from { margin: 0 8px; color: #4b5563 }
button + button { margin-left: 8px; }
form button + button { margin-left: 0; }
.note { color: #4b5563 }
.err { color: #b91c1c }
</style>
