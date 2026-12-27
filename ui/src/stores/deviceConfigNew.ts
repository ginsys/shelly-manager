import { defineStore } from 'pinia'
import { ref } from 'vue'
import {
  addDeviceTemplateNew,
  applyDeviceConfigNew,
  deleteDeviceOverridesNew,
  getConfigStatusNew,
  getDesiredConfigNew,
  getDeviceOverridesNew,
  getDeviceTemplatesNew,
  patchDeviceOverridesNew,
  removeDeviceTemplateNew,
  setDeviceOverridesNew,
  setDeviceTemplatesNew,
  type ConfigApplyData,
  type ConfigStatusData,
  type DesiredConfigData,
  type DeviceConfiguration,
  type KeptComparison,
} from '@/api/configNew'
import type { ConfigTemplate } from '@/api/templates'

export const useDeviceConfigNewStore = defineStore('deviceConfigNew', () => {
  const templates = ref<ConfigTemplate[]>([])
  const templateIds = ref<number[]>([])
  const overrides = ref<DeviceConfiguration | null>(null)
  const desiredConfig = ref<DeviceConfiguration | null>(null)
  const sources = ref<Record<string, string>>({})
  // The template layers alone: what a field falls back to when its override is removed.
  const inherited = ref<DeviceConfiguration | null>(null)
  const inheritedSources = ref<Record<string, string>>({})
  const status = ref<ConfigStatusData | null>(null)
  const lastApply = ref<ConfigApplyData | null>(null)
  // undefined: not loaded yet; null: the server sends no comparison.
  const comparison = ref<KeptComparison | null | undefined>(undefined)
  // Only the answer asked for last is kept: a read and a refresh can both be fetching one.
  let comparisonSeq = 0
  // The request for the comparison alone that is under way, 0 for none: what is shown is old until then.
  const comparing = ref(0)

  const loading = ref(false)
  const error = ref<string | null>(null)

  // Counts refresh calls and resets. A refresh that finishes after a newer refresh or a reset
  // belongs to an earlier device and must not write its answer into the store.
  let refreshSeq = 0

  // Counts resets. An action that started for one device and finishes after a reset must hand its
  // answer back to its caller but must not write it into the store, which now holds another device.
  let deviceEpoch = 0

  async function refresh(deviceId: number | string) {
    const seq = ++refreshSeq
    const asked = ++comparisonSeq
    loading.value = true
    error.value = null

    try {
      const [t, o, d, s] = await Promise.all([
        getDeviceTemplatesNew(deviceId),
        getDeviceOverridesNew(deviceId),
        getDesiredConfigNew(deviceId),
        getConfigStatusNew(deviceId),
      ])
      if (seq !== refreshSeq) return

      templates.value = t.templates
      templateIds.value = t.template_ids
      overrides.value = o.overrides
      desiredConfig.value = d.config
      sources.value = d.sources || {}
      inherited.value = d.inherited ?? null
      inheritedSources.value = d.inherited_sources || {}
      status.value = s
      if (asked === comparisonSeq) comparison.value = d.comparison ?? null
    } catch (e: any) {
      // The error of a refresh that was replaced is not the error of the device on screen.
      if (seq !== refreshSeq) return
      error.value = e?.message || 'Failed to load new config state'
      // The verdict held is of the configuration before this load.
      if (asked === comparisonSeq) comparison.value = null
      throw e
    } finally {
      if (seq === refreshSeq) loading.value = false
    }
  }

  // The actions below share one shape. They remember the epoch when they start. If a reset ran
  // meanwhile, the store holds another device: the caller still gets the answer, or the error, but
  // the store keeps its own state. An action that fails throws and sets no `error`: the caller
  // knows what it was doing and shows the failure where it happened. `error` is for a load that
  // failed (`refresh`, `fetchDesired`, `fetchStatus`), which leaves the page without its data.
  // An action still clears a stale `error` when it starts.
  async function addTemplate(deviceId: number | string, templateId: number | string, position?: number) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const updated = await addDeviceTemplateNew({ deviceId, templateId, position })
      if (epoch !== deviceEpoch) return
      templates.value = updated
      templateIds.value = updated.map((t) => t.id)
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function removeTemplate(deviceId: number | string, templateId: number | string) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const updated = await removeDeviceTemplateNew(deviceId, templateId)
      if (epoch !== deviceEpoch) return
      templates.value = updated
      templateIds.value = updated.map((t) => t.id)
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function setTemplates(deviceId: number | string, templateIdsNew: number[]) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = await setDeviceTemplatesNew(deviceId, templateIdsNew)
      if (epoch !== deviceEpoch) return
      templates.value = result.templates
      templateIds.value = result.template_ids
      if (result.desired_config !== undefined) desiredConfig.value = result.desired_config
      if (result.sources) sources.value = result.sources
      if (result.inherited !== undefined) inherited.value = result.inherited
      if (result.inherited_sources) inheritedSources.value = result.inherited_sources
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function saveOverrides(deviceId: number | string, overridesNew: DeviceConfiguration) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = await setDeviceOverridesNew(deviceId, overridesNew)
      if (epoch !== deviceEpoch) return
      // A refresh asked before this save would put the values from before it back.
      refreshSeq++
      overrides.value = result.overrides
      if (result.desired_config !== undefined) desiredConfig.value = result.desired_config
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function patchOverrides(deviceId: number | string, patch: DeviceConfiguration) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = await patchDeviceOverridesNew(deviceId, patch)
      if (epoch !== deviceEpoch) return
      overrides.value = result
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function clearOverrides(deviceId: number | string) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      await deleteDeviceOverridesNew(deviceId)
      if (epoch !== deviceEpoch) return
      overrides.value = null
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function fetchDesired(deviceId: number | string): Promise<DesiredConfigData> {
    const epoch = deviceEpoch
    const asked = ++comparisonSeq
    loading.value = true
    error.value = null

    try {
      const result = await getDesiredConfigNew(deviceId)
      if (epoch !== deviceEpoch) return result
      desiredConfig.value = result.config
      sources.value = result.sources || {}
      inherited.value = result.inherited ?? null
      inheritedSources.value = result.inherited_sources || {}
      if (asked === comparisonSeq) comparison.value = result.comparison ?? null
      return result
    } catch (e: any) {
      if (epoch === deviceEpoch) error.value = e?.message || 'Failed to load desired config'
      if (epoch === deviceEpoch && asked === comparisonSeq) comparison.value = null
      throw e
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function fetchStatus(deviceId: number | string) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = await getConfigStatusNew(deviceId)
      if (epoch === deviceEpoch) status.value = result
      return result
    } catch (e: any) {
      if (epoch === deviceEpoch) error.value = e?.message || 'Failed to load status'
      throw e
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function apply(deviceId: number | string) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      // The caller gets the answer of this apply, whatever happens to the store meanwhile. The caller
      // reloads the page data after an apply, so the status is not read a second time here: a failed
      // read must not make an apply that changed the device look like a failed apply.
      const result = await applyDeviceConfigNew(deviceId)
      if (epoch === deviceEpoch) lastApply.value = result
      return result
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  // The comparison alone, after the device was read: the page stays as it is meanwhile.
  async function fetchComparison(deviceId: number | string) {
    const epoch = deviceEpoch
    const asked = ++comparisonSeq
    comparing.value = asked
    // Where it cannot be fetched, the table says there is none rather than show the old one.
    const answer = await getDesiredConfigNew(deviceId).then((d) => d.comparison ?? null, () => null)
    if (comparing.value === asked) comparing.value = 0
    if (epoch === deviceEpoch && asked === comparisonSeq) comparison.value = answer
  }

  function reset() {
    refreshSeq++ // a refresh still in flight now belongs to an earlier device
    deviceEpoch++
    templates.value = []
    templateIds.value = []
    overrides.value = null
    desiredConfig.value = null
    sources.value = {}
    inherited.value = null
    inheritedSources.value = {}
    status.value = null
    lastApply.value = null
    comparison.value = undefined
    comparing.value = 0
    loading.value = false
    error.value = null
  }

  return {
    templates,
    templateIds,
    overrides,
    desiredConfig,
    sources,
    inherited,
    inheritedSources,
    status,
    lastApply,
    comparison,
    comparing,
    loading,
    error,

    refresh,
    addTemplate,
    removeTemplate,
    setTemplates,
    saveOverrides,
    patchOverrides,
    clearOverrides,
    fetchDesired,
    fetchStatus,
    apply,
    fetchComparison,
    reset,
  }
})
