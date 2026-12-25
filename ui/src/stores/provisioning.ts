import { defineStore } from 'pinia'
import {
  getTasks,
  getTask,
  createTask,
  cancelTask,
  getAgents,
  getAgentStatus,
  approveAgent,
  rejectAgent,
  preapproveFingerprint,
  isWorkingAgent,
  type ProvisioningTask,
  type ProvisioningAgent,
  type GetTasksParams,
  type NewDeviceTaskRequest
} from '@/api/provisioning'

let latestTaskRead = 0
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
    tasksStatusFilter: '' as string,

    // Agents
    agents: [] as ProvisioningAgent[],
    agentsLoading: false,
    agentsError: '' as string
  }),

  getters: {
    pendingTasks: (state) => state.tasks.filter((t) => t.status === 'pending'),
    runningTasks: (state) => state.tasks.filter((t) => t.status === 'running'),
    completedTasks: (state) => state.tasks.filter((t) => t.status === 'completed'),
    failedTasks: (state) => state.tasks.filter((t) => t.status === 'failed'),

    // The counts leave out a row that is not a working agent (see `isWorkingAgent`).
    workingAgents: (state) => state.agents.filter(isWorkingAgent),
    onlineAgents: (state) => state.agents.filter((a) => isWorkingAgent(a) && a.status === 'online'),
    busyAgents: (state) => state.agents.filter((a) => isWorkingAgent(a) && a.status === 'busy'),
    offlineAgents: (state) => state.agents.filter((a) => isWorkingAgent(a) && a.status === 'offline'),
    pendingAgents: (state) => state.agents.filter((a) => a.enrolmentState === 'pending'),
    notEnrolledAgents: (state) => state.agents.filter((a) => !isWorkingAgent(a)),

    taskById: (state) => (id: string) => state.tasks.find((t) => t.id === id),
    agentById: (state) => (id: string) => state.agents.find((a) => a.id === id)
  },

  actions: {
    // Tasks
    async fetchTasks(params?: GetTasksParams) {
      this.tasksLoading = true
      this.tasksError = ''
      try {
        const options = {
          status: params?.status || this.tasksStatusFilter || undefined,
          page: params?.page || this.tasksPage,
          limit: params?.limit || this.tasksLimit
        }
        this.tasks = await getTasks(options)
        if (params?.page) this.tasksPage = params.page
        if (params?.limit) this.tasksLimit = params.limit
        if (params?.status !== undefined) this.tasksStatusFilter = params.status
      } catch (e: any) {
        this.tasksError = e?.message || 'Failed to load tasks'
      } finally {
        this.tasksLoading = false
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

    // An action (add, cancel) rethrows its failure and leaves `tasksError` and the list alone:
    // `tasksError` is the failure of the last list load, and the page that acted shows the failure of its
    // own action (ginsys/shelly-manager#701).
    async addTask(data: Partial<ProvisioningTask> | NewDeviceTaskRequest) {
      this.tasksLoading = true
      try {
        const newTask = await createTask(data)
        this.tasks.unshift(newTask)
        return newTask
      } finally {
        this.tasksLoading = false
      }
    },

    async cancelProvisioningTask(id: string) {
      this.tasksLoading = true
      try {
        await cancelTask(id)
        const task = this.tasks.find((t) => t.id === id)
        if (task) {
          task.status = 'failed'
        }
        if (this.currentTask?.id === id) {
          this.currentTask.status = 'failed'
        }
      } finally {
        this.tasksLoading = false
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

    // Like the task actions: a failed refresh rethrows and leaves `agentsError` and the list alone.
    async refreshAgentStatus(id: string) {
      const read = latestAgentsRead
      this.agentsLoading = true
      try {
        const updatedAgent = await getAgentStatus(id)
        const index = this.agents.findIndex((a) => a.id === id)
        // A list read that started meanwhile is newer than this status read.
        if (index !== -1 && read === latestAgentsRead) {
          this.agents[index] = updatedAgent
        }
        return updatedAgent
      } finally {
        this.agentsLoading = false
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

    setTasksStatusFilter(status: string) {
      this.tasksStatusFilter = status
      this.tasksPage = 1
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
