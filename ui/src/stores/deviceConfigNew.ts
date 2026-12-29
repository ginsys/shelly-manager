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
import { StaleOverridesError } from '@/api/staleErrors'
import { describeReadFailure } from '@/utils/readFailure'

export const useDeviceConfigNewStore = defineStore('deviceConfigNew', () => {
  const templates = ref<ConfigTemplate[]>([])
  const templateIds = ref<number[]>([])
  const overrides = ref<DeviceConfiguration | null>(null)
  const overridesRevision = ref<number | undefined>(undefined)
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
  // Not 0 while the comparison of a new reading is awaited: what is shown is old until the answer asked last.
  const comparing = ref(0)
  // Why the comparison could not be fetched, where there is none for that reason.
  const comparisonError = ref('')
  function keep(asked: number, answer: KeptComparison | null, failure = '') {
    if (asked !== comparisonSeq) return
    comparing.value = 0
    comparison.value = answer
    comparisonError.value = failure
  }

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
      overridesRevision.value = o.revision
      desiredConfig.value = d.config
      sources.value = d.sources || {}
      inherited.value = d.inherited ?? null
      inheritedSources.value = d.inherited_sources || {}
      status.value = s
      keep(asked, d.comparison ?? null)
    } catch (e: any) {
      // The error of a refresh that was replaced is not the error of the device on screen.
      if (seq !== refreshSeq) return
      error.value = e?.message || 'Failed to load new config state'
      // The verdict held is of the configuration before this load.
      keep(asked, null, error.value ?? '')
      throw e
    } finally {
      // A refresh that a save replaced writes nothing, and nothing may stay awaited for it.
      if (asked === comparisonSeq) comparing.value = 0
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

  async function saveOverrides(deviceId: number | string, overridesNew: DeviceConfiguration, revision?: number) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = revision !== undefined
        ? await setDeviceOverridesNew(deviceId, overridesNew, revision)
        : await setDeviceOverridesNew(deviceId, overridesNew)
      if (epoch !== deviceEpoch) return
      // A refresh asked before this save would put the values from before it back.
      refreshSeq++
      overrides.value = result.overrides
      overridesRevision.value = result.revision
      if (result.desired_config !== undefined) desiredConfig.value = result.desired_config
    } catch (e) {
      if (e instanceof StaleOverridesError && epoch === deviceEpoch) {
        overrides.value = e.current
        overridesRevision.value = e.revision
      }
      throw e
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function patchOverrides(deviceId: number | string, patch: DeviceConfiguration, revision?: number) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      const result = revision !== undefined
        ? await patchDeviceOverridesNew(deviceId, patch, revision)
        : await patchDeviceOverridesNew(deviceId, patch)
      if (epoch !== deviceEpoch) return
      overrides.value = result
    } catch (e) {
      if (e instanceof StaleOverridesError && epoch === deviceEpoch) {
        overrides.value = e.current
        overridesRevision.value = e.revision
      }
      throw e
    } finally {
      if (epoch === deviceEpoch) loading.value = false
    }
  }

  async function clearOverrides(deviceId: number | string, revision?: number) {
    const epoch = deviceEpoch
    loading.value = true
    error.value = null

    try {
      if (revision !== undefined) {
        await deleteDeviceOverridesNew(deviceId, revision)
      } else {
        await deleteDeviceOverridesNew(deviceId)
      }
      if (epoch !== deviceEpoch) return
      // A refresh asked before this would put the values from before it back.
      refreshSeq++
      overrides.value = null
      overridesRevision.value = revision !== undefined ? revision + 1 : undefined
    } catch (e) {
      if (e instanceof StaleOverridesError && epoch === deviceEpoch) {
        overrides.value = e.current
        overridesRevision.value = e.revision
      }
      throw e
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
      keep(asked, result.comparison ?? null)
      return result
    } catch (e: any) {
      if (epoch === deviceEpoch) error.value = e?.message || 'Failed to load desired config'
      keep(asked, null, error.value ?? '')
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
    const asked = ++comparisonSeq
    comparing.value = asked
    // Where it cannot be fetched, the page says why rather than show the old one.
    const [answer, failure] = await getDesiredConfigNew(deviceId).then(
      (d) => [d.comparison ?? null, ''] as const,
      async (e) => [null, await describeReadFailure(e, 'the comparison')] as const)
    keep(asked, answer, failure)
  }

  function reset() {
    refreshSeq++ // a refresh still in flight now belongs to an earlier device
    deviceEpoch++
    comparisonSeq++
    templates.value = []
    templateIds.value = []
    overrides.value = null
    overridesRevision.value = undefined
    desiredConfig.value = null
    sources.value = {}
    inherited.value = null
    inheritedSources.value = {}
    status.value = null
    lastApply.value = null
    comparison.value = undefined
    comparisonError.value = ''
    comparing.value = 0
    loading.value = false
    error.value = null
  }

  return {
    templates,
    templateIds,
    overrides,
    overridesRevision,
    desiredConfig,
    sources,
    inherited,
    inheritedSources,
    status,
    lastApply,
    comparison,
    comparing,
    comparisonError,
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
