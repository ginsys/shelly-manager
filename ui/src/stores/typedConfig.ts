import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getConfigSchema, type ConfigSchema } from '@/api/typedConfig'

export const useTypedConfigStore = defineStore('typedConfig', () => {
  // Schema cache: cache key (device, model or default) -> schema
  const schemaCache = ref<Map<string, ConfigSchema>>(new Map())

  // Fetch configuration schema. The answer for a model or a device is cached. The schema of a global
  // or group template is not: it names the types of the stored devices, which a search, an import or
  // a delete changes.
  async function fetchSchema(deviceType?: string, deviceId?: number | string, scope?: string) {
    let cacheKey = 'default'
    if (deviceId !== undefined && deviceId !== '') cacheKey = `device:${deviceId}`
    else if (deviceType) cacheKey = deviceType
    else if (scope) return getConfigSchema(deviceType, deviceId, scope)

    const cached = schemaCache.value.get(cacheKey)
    if (cached) return cached

    const schema = await getConfigSchema(deviceType, deviceId, scope)
    schemaCache.value.set(cacheKey, schema)
    return schema
  }

  return { fetchSchema }
})
