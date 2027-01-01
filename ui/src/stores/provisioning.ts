import { defineStore } from 'pinia'
import {
  getTasks,
  getTask,
  cancelTask,
  getAgents,
  approveAgent,
  rejectAgent,
  preapproveFingerprint,
  type ProvisioningTask,
  type ProvisioningAgent,
  type GetTasksParams
} from '@/api/provisioning'

let latestTaskRead = 0
let latestTaskListRead = 0
// What the list read now under way was asked for.
let listReadUnderWay: { params?: GetTasksParams } | null = null
let latestAgentsRead = 0

export const useProvisioningStore = defineStore('provisioning', {
  state: () => ({
    // Tasks
    tasks: [] as ProvisioningTask[],
    currentTask: null as ProvisioningTask | null,
    tasksLoading: false,
    tasksError: '' as string,
    // The read of the one task a detail page shows, apart from the list's.
    taskLoading: false,
    taskError: '' as string,
    tasksPage: 1,
    tasksLimit: 50,

    // Agents
    agents: [] as ProvisioningAgent[],
    agentsLoading: false,
    agentsError: '' as string
  }),

  getters: {
    pendingAgents: (state) => state.agents.filter((a) => a.enrolmentState === 'pending'),

    taskById: (state) => (id: string) => state.tasks.find((t) => t.id === id),
    agentById: (state) => (id: string) => state.agents.find((a) => a.id === id)
  },

  actions: {
    // Tasks
    // As with the agents below, only the newest read may set the list: a slow answer for an earlier filter
    // must not put its rows under the one chosen since.
    async fetchTasks(params?: GetTasksParams) {
      const read = ++latestTaskListRead
      listReadUnderWay = { params }
      this.tasksLoading = true
      this.tasksError = ''
      try {
        const options = {
          status: params?.status,
          page: params?.page || this.tasksPage,
          limit: params?.limit || this.tasksLimit
        }
        const tasks = await getTasks(options)
        if (read !== latestTaskListRead) return
        this.tasks = tasks
        if (params?.page) this.tasksPage = params.page
        if (params?.limit) this.tasksLimit = params.limit
      } catch (e: any) {
        if (read === latestTaskListRead) this.tasksError = e?.message || 'Failed to load tasks'
      } finally {
        if (read === latestTaskListRead) {
          this.tasksLoading = false
          listReadUnderWay = null
        }
      }
    },

    // Only the newest read may set the task, its error and its loading state: a read for a page that was
    // left must not put that task on the next page (ginsys/shelly-manager#1044).
    async fetchTask(id: string) {
      const read = ++latestTaskRead
      if (this.currentTask?.id !== id) this.currentTask = null
      this.taskLoading = true
      this.taskError = ''
      try {
        const task = await getTask(id)
        if (read === latestTaskRead) this.currentTask = task
      } catch (e: any) {
        if (read === latestTaskRead) this.taskError = e?.message || 'Failed to load task'
      } finally {
        if (read === latestTaskRead) this.taskLoading = false
      }
    },

    // An action (cancel) rethrows its failure and leaves `tasksError` and the list alone:
    // `tasksError` is the failure of the last list load, and the page that acted shows the failure of its
    // own action (ginsys/shelly-manager#701).
    async cancelProvisioningTask(id: string) {
      this.tasksLoading = true
      try {
        // A set-up that had already finished stays as it was: only the answer says how it stands.
        const task = await cancelTask(id)
        const row = this.tasks.findIndex((t) => t.id === id)
        if (row >= 0) this.tasks[row] = task
        if (this.currentTask?.id === id) this.currentTask = task
        // A list read that started before the cancel ended may hold the old row: asking again drops it.
        if (listReadUnderWay) await this.fetchTasks(listReadUnderWay.params)
      } finally {
        // A list read still under way ends the loading itself.
        this.tasksLoading = listReadUnderWay !== null
      }
    },

    // Agents
    // Only the newest list read may replace the list: a read that started before an enrolment act must
    // not put the old state back when it lands late.
    async fetchAgents() {
      const read = ++latestAgentsRead
      this.agentsLoading = true
      this.agentsError = ''
      try {
        const agents = await getAgents()
        if (read === latestAgentsRead) this.agents = agents
      } catch (e: any) {
        if (read === latestAgentsRead) this.agentsError = e?.message || 'Failed to load agents'
      } finally {
        if (read === latestAgentsRead) this.agentsLoading = false
      }
    },

    // The enrolment acts rethrow a failure like the task actions. After one succeeds the list is loaded
    // again, because the manager's answer has other field names and the row may have moved meanwhile.
    async approveAgent(id: string) {
      await approveAgent(id)
      await this.fetchAgents()
    },

    async rejectAgent(id: string) {
      await rejectAgent(id)
      await this.fetchAgents()
    },

    async preapproveFingerprint(fingerprint: string) {
      await preapproveFingerprint(fingerprint)
      await this.fetchAgents()
    },

    setTasksPage(page: number) {
      this.tasksPage = page
    },

    setTasksLimit(limit: number) {
      this.tasksLimit = limit
    },

    clearCurrentTask() {
      this.currentTask = null
    }
  }
})
