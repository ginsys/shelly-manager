import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import {
  listTemplates,
  createTemplate,
  updateTemplate,
  deleteTemplate,
  type ConfigTemplate,
  type TemplateScope,
  type UpdateTemplateRequest,
} from '@/api/templates'

// The value of the model filter for the templates of all models. A model filters by its code.
export const ALL_MODELS = '*'

export const useTemplatesStore = defineStore('templates', () => {
  const templates = ref<ConfigTemplate[]>([])
  // The number of requests in flight. `loading` is true while any is, so a request that ends
  // cannot release the busy state of one that has not.
  const pending = ref(0)
  const loading = computed(() => pending.value > 0)
  const error = ref<string | null>(null)

  const searchFilter = ref<string>('')

  // One entry for each model that a listed template is made for.
  const models = computed(() => {
    const named = new Map<string, string>()
    for (const t of templates.value) {
      if (t.scope === 'device_type' && t.device_type) named.set(t.device_type, t.model_name || t.device_type)
    }
    return [...named].map(([code, name]) => ({ code, name })).sort((a, b) => a.name.localeCompare(b.name))
  })

  // '' shows all templates. A chosen model that no listed template has any more reads as that.
  const chosenModel = ref('')
  const modelFilter = computed({
    get: () => {
      const chosen = chosenModel.value
      return chosen === ALL_MODELS || models.value.some((m) => m.code === chosen) ? chosen : ''
    },
    set: (value: string) => {
      chosenModel.value = value
    },
  })

  const filteredTemplates = computed(() => {
    const search = searchFilter.value.trim().toLowerCase()
    const model = modelFilter.value

    return templates.value
      .filter((t) => {
        if (!model) return true
        if (model === ALL_MODELS) return t.scope !== 'device_type'
        return t.scope === 'device_type' && t.device_type === model
      })
      .filter((t) => {
        if (!search) return true
        return (t.name || '').toLowerCase().includes(search)
      })
      .sort((a, b) => (b.updated_at || '').localeCompare(a.updated_at || ''))
  })

  async function fetchTemplates() {
    pending.value++
    error.value = null

    try {
      const result = await listTemplates()
      templates.value = result
    } catch (e: any) {
      error.value = e?.message || 'Failed to load templates'
      throw e
    } finally {
      pending.value--
    }
  }

  // An action (create, update, remove) rethrows its failure and leaves `error` and the list alone:
  // `error` is the failure of the last list load, and the page that acted shows the failure of its own
  // action (ginsys/shelly-manager#701).
  async function create(data: {
    name: string
    description?: string
    scope: TemplateScope | string
    device_type?: string
    config: Record<string, any>
  }) {
    pending.value++

    try {
      const created = await createTemplate(data)
      templates.value = [created, ...templates.value]
      return created
    } finally {
      pending.value--
    }
  }

  async function update(id: number | string, data: UpdateTemplateRequest) {
    pending.value++

    try {
      const updated = await updateTemplate(id, data)
      const index = templates.value.findIndex((t) => t.id === Number(id))
      if (index !== -1) templates.value[index] = updated.template
      return updated
    } finally {
      pending.value--
    }
  }

  async function remove(id: number | string) {
    pending.value++

    try {
      await deleteTemplate(id)
      templates.value = templates.value.filter((t) => t.id !== Number(id))
    } finally {
      pending.value--
    }
  }

  function reset() {
    // `pending` is not reset: a request still in flight releases its own share when it ends.
    templates.value = []
    error.value = null
    chosenModel.value = ''
    searchFilter.value = ''
  }

  return {
    templates,
    filteredTemplates,
    loading,
    error,

    models,
    modelFilter,
    searchFilter,

    fetchTemplates,
    create,
    update,
    remove,
    reset,
  }
})
