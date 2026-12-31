<template>
  <main style="padding:16px">
    <h1>New devices</h1>

    <p role="status" class="agent-line" data-testid="agent-line">
      <template v-if="line">{{ line }} <router-link to="/admin#wifi-agents">Wi-Fi agents on the Admin page</router-link></template>
    </p>

    <ProvisioningSession
      style="margin-bottom:24px; overflow-x:auto"
      tabindex="0"
      aria-label="Wi-Fi setup session"
      :quiet-no-agent="noneOnline"
      @read="sessionRead"
    />

    <router-link v-if="earlier" to="/provisioning/tasks" class="secondary-button">{{ earlier }}</router-link>
  </main>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import ProvisioningSession from '@/components/provisioning/ProvisioningSession.vue'
import {
  getAgents,
  getTasks,
  isNotKnown,
  isWorkingAgent,
  type ProvisioningAgent,
  type ProvisioningTask,
} from '@/api/provisioning'
import { retryAfter } from '@/api/errorBody'
import type { SessionAnswer } from '@/api/session'

// The server lets one address make 50 requests an hour under /api/v1/provisioning, the session's reads apart
// (RateLimitByPath in internal/api/middleware/security.go). So the agents are read at opening, when the words of
// the session on them change, when the tab comes back and every 5 minutes; the tasks at opening and when a
// session ends.
const AGENTS_MS = 300_000
const AGENTS_GAP_MS = 120_000
const NAME_LENGTH = 40

// undefined before the first answer, null after a read that failed.
const agents = ref<ProvisioningAgent[] | null>()
const tasks = ref<ProvisioningTask[] | null>()

const waiting = computed(() => agents.value?.filter((a) => a.enrolmentState === 'pending') ?? [])
const noneOnline = computed(
  () => !!agents.value && !waiting.value.length && !agents.value.some((a) => isWorkingAgent(a) && a.status !== 'offline'),
)

const line = computed(() => {
  if (waiting.value.length > 1) return `${waiting.value.length} Wi-Fi agents wait for your approval.`
  if (waiting.value.length) {
    // The name is what an agent that nobody approved yet sent.
    const name = [...(waiting.value[0].name ?? '')]
    if (!name.length) return 'A Wi-Fi agent waits for your approval.'
    const cut = name.length > NAME_LENGTH ? `${name.slice(0, NAME_LENGTH).join('')}…` : name.join('')
    return `A Wi-Fi agent waits for your approval: ${cut}.`
  }
  if (!noneOnline.value) return ''
  return agents.value!.length
    ? 'No Wi-Fi agent is online.'
    : 'No Wi-Fi agent is online. Start one on a computer with Wi-Fi near the new devices.'
})

const earlier = computed(() => {
  const list = tasks.value
  if (list === undefined || list?.length === 0) return ''
  if (!list) return 'Earlier set-ups'
  const failed = list.filter((t) => t.status === 'failed' && !isNotKnown(t)).length
  return `Earlier set-ups (${list.length}${failed ? `, ${failed} failed` : ''})`
})

let gone = false
// The request limit refused a read: none is made before this time.
let notBefore = 0
let agentsAt = 0
let agentsTimer: ReturnType<typeof setTimeout> | undefined
let agentReads = 0
let tasksTimer: ReturnType<typeof setTimeout> | undefined
let taskReads = 0
let tasksOwed = false

const hidden = () => document.visibilityState === 'hidden'

function planAgents(at: number) {
  clearTimeout(agentsTimer)
  agentsTimer = setTimeout(readAgents, Math.max(at, notBefore) - Date.now())
}

async function readAgents() {
  if (gone || hidden()) return
  if (Date.now() < notBefore) return planAgents(notBefore)
  agentsAt = Date.now()
  planAgents(agentsAt + AGENTS_MS)
  const mine = ++agentReads
  try {
    const next = await getAgents()
    if (!gone && mine === agentReads) agents.value = next
  } catch (e) {
    if (gone || mine !== agentReads) return
    // After the request limit, what stands here was true a few minutes ago.
    const wait = retryAfter(e)
    if (!wait) {
      agents.value = null
      return
    }
    notBefore = Date.now() + wait * 1000
    planAgents(notBefore)
  }
}

async function readTasks() {
  clearTimeout(tasksTimer)
  tasksOwed = hidden()
  if (gone || tasksOwed) return
  if (Date.now() < notBefore) {
    tasksTimer = setTimeout(readTasks, notBefore - Date.now())
    return
  }
  const mine = ++taskReads
  try {
    const next = await getTasks()
    if (!gone && mine === taskReads) tasks.value = next
  } catch (e) {
    if (gone || mine !== taskReads) return
    const wait = retryAfter(e)
    if (!wait) {
      tasks.value = null
      return
    }
    tasks.value ??= null
    notBefore = Date.now() + wait * 1000
    tasksTimer = setTimeout(readTasks, wait * 1000)
  }
}

let seen: { words: string; running: boolean } | undefined
// The session is read for free, so its words say when the agents are worth another read.
function sessionRead({ agentWarning, session }: SessionAnswer) {
  const running = !!session?.running
  const words = JSON.stringify([agentWarning, running ? session!.warnings : []])
  if (seen && seen.words !== words) planAgents(agentsAt + AGENTS_GAP_MS)
  if (seen?.running && !running) void readTasks()
  seen = { words, running }
}

// A hidden page reads nothing; on return it reads what it is behind with.
function visibilityChanged() {
  if (hidden()) return
  planAgents(agentsAt + AGENTS_GAP_MS)
  if (tasksOwed) void readTasks()
}

onMounted(() => {
  document.addEventListener('visibilitychange', visibilityChanged)
  void readAgents()
  void readTasks()
})

onBeforeUnmount(() => {
  gone = true
  clearTimeout(agentsTimer)
  clearTimeout(tasksTimer)
  document.removeEventListener('visibilitychange', visibilityChanged)
})
</script>

<style scoped>
.agent-line:not(:empty) { margin: 0 0 12px; padding: 8px 12px; background: #fef3c7; color: #92400e; border-radius: 6px; overflow-wrap: anywhere; }
.agent-line:empty { margin: 0; }
.secondary-button { display: inline-block; padding: 8px 16px; background: #e5e7eb; border-radius: 6px; text-decoration: none; color: inherit; }
</style>
