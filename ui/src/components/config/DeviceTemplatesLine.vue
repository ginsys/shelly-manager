<template>
  <div ref="root" class="card line" data-testid="templates-line" @keydown.esc="closeToChoice">
    <div class="row">
      <span>{{ templates.length ? 'Values come from, in this order:' : 'Values come from: this device' }}</span>
      <ol v-if="templates.length">
        <li v-for="(template, at) in templates" :key="template.id">
          {{ at + 1 }} · {{ template.name }}
          <button
            type="button"
            class="remove"
            :aria-label="`Remove template ${template.name}`"
            :aria-disabled="off ? 'true' : undefined"
            :title="off"
            @click="remove(template, at)"
          >×</button>
        </li>
      </ol>
      <span v-if="templates.length">then this device</span>
      <button
        ref="choice"
        type="button"
        class="btn"
        data-testid="add-template"
        :aria-expanded="open"
        :aria-disabled="off ? 'true' : undefined"
        :title="off"
        @click="toggle"
      >Add a template…</button>
    </div>
    <div v-if="open" ref="listBox" class="choice" data-testid="template-choice">
      <p v-if="failure" class="failed" role="alert">
        The templates could not be checked: {{ failure }}
        <button type="button" class="btn" @click="retry">Try again</button>
      </p>
      <p v-else-if="!rows">Checking which templates this device can take…</p>
      <p v-else-if="others.length === 0">
        No other template. Make one on the <router-link to="/templates">Templates page</router-link>.
      </p>
      <ul v-else>
        <li v-for="row in others" :key="row.id">
          <button
            type="button"
            class="btn"
            :aria-disabled="off || refused(row) ? 'true' : undefined"
            :aria-describedby="notes(row).length ? `template-why-${row.id}` : undefined"
            :title="off"
            @click="add(row)"
          >{{ row.name }}</button>
          <span v-if="notes(row).length" :id="`template-why-${row.id}`" class="why">{{ notes(row).join(' ') }}</span>
          <router-link v-if="row.blocked.length" :to="`/templates/${row.id}`" class="why" data-testid="open-template">Open the template</router-link>
        </li>
      </ul>
    </div>
    <!-- Always in the page, so that what comes to stand in it is read out. -->
    <p class="said" role="status" data-testid="templates-said">{{ said }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getDeviceTemplateFit, type TemplateFitTemplate } from '@/api/templates'
import { cannotTake, fitNotes } from '@/utils/templateFit'

// Where the values of one device come from: its templates in their order, then what is set on the device
// itself. A template is added and removed here by its name. The page keys this line by the device.
interface Named { id: number; name: string }

const props = defineProps<{
  deviceId: number | string
  templates: Named[]
  // Why nothing can be added or removed now.
  off?: string
  // A save or a send runs: what was last done here may no longer be true.
  writing: boolean
  // Stores the change. True when it was stored and this device is still shown.
  change: (what: 'add' | 'remove', template: Named) => Promise<boolean>
}>()

const root = ref<HTMLElement | null>(null)
const choice = ref<HTMLButtonElement | null>(null)
const listBox = ref<HTMLElement | null>(null)
const open = ref(false)
// null until the answer. It is asked for each time the list opens.
const rows = ref<TemplateFitTemplate[] | null>(null)
const failure = ref('')
const said = ref('')
const others = computed(() => (rows.value ?? []).filter(row => !row.assigned))
const notes = (row: TemplateFitTemplate) => fitNotes(row, row.device_type)
const refused = (row: TemplateFitTemplate) => !!row.check_failed || cannotTake(row)

// Only the answer to the newest question counts, and none once the list is closed.
let asked = 0
async function ask() {
  const question = ++asked
  rows.value = null
  failure.value = ''
  try {
    const answer = await getDeviceTemplateFit(props.deviceId)
    if (question === asked) rows.value = answer
  } catch (e: any) {
    if (question === asked) failure.value = e?.response?.data?.error?.message || e?.message || 'no answer'
  }
}
// "Try again" leaves the page with the failure, so the focus goes to the choice.
function retry() {
  choice.value?.focus()
  void ask()
}
function close() {
  asked++
  open.value = false
}
function closeToChoice() {
  if (!open.value) return
  close()
  choice.value?.focus()
}
function toggle() {
  if (props.off) return
  if (open.value) return close()
  open.value = true
  void ask()
}

// Where the focus goes once the pressed button has left the page: the remove button at this place, else
// the choice.
let lost: number | null = null
const ids = computed(() => props.templates.map(template => template.id).join())
// The list goes once its answers are about settings as they were.
function dropList() {
  if (listBox.value?.contains(document.activeElement)) choice.value?.focus()
  close()
}
watch(ids, () => {
  // Another change than one made here.
  said.value = ''
  if (lost !== null && document.activeElement === document.body) {
    const next = root.value?.querySelectorAll<HTMLButtonElement>('button.remove')[lost]
    ;(next ?? choice.value)?.focus()
  }
  dropList()
}, { flush: 'post' })
watch(() => props.writing, (now) => {
  if (!now) return
  said.value = ''
  dropList()
})

async function store(what: 'add' | 'remove', template: Named, at: number) {
  said.value = ''
  lost = at
  const stored = await props.change(what, template)
  lost = null
  // After a failed request the line, loaded again, says whether the change was stored all the same.
  const made = stored || props.templates.some(t => t.id === template.id) === (what === 'add')
  said.value = made
    ? `${template.name} ${what === 'add' ? 'added' : 'removed'}${stored ? '' : ', with an error'}. Not on the device yet.`
    : `${what === 'add' ? 'Adding' : 'Removing'} ${template.name} gave an error.`
}
function remove(template: Named, at: number) {
  if (!props.off) void store('remove', template, at)
}
function add(row: TemplateFitTemplate) {
  if (!props.off && !refused(row)) void store('add', { id: row.id, name: row.name }, Number.MAX_SAFE_INTEGER)
}
</script>

<style scoped>
.card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 12px 16px; }
.row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 14px; }
ol { display: contents; list-style: none; }
ol li { display: inline-flex; align-items: center; gap: 4px; padding: 2px 4px 2px 10px; border-radius: 999px; background: #e0e7ff; color: #3730a3; }
.remove { border: none; background: none; padding: 0 6px; font-size: 16px; color: inherit; cursor: pointer; }
.btn { padding: 6px 12px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; font-size: 14px; }
button[aria-disabled] { opacity: 0.5; cursor: not-allowed; }
.choice { margin-top: 12px; font-size: 14px; }
.choice ul { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }
.choice li { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px; }
.why { color: #92400e; font-size: 13px; }
.failed { color: #991b1b; }
.said { margin: 8px 0 0; font-size: 14px; color: #475569; }
.said:empty { margin: 0; }
</style>
