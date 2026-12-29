import api from './client'
import type { APIResponse, Metadata } from './types'

// Exact list DTO returned by GET /export/plugins. Mirrors the backend
// `pluginDTO` (internal/api/sync_handlers.go). This is a precise contract, NOT
// a permissive superset: fields the list endpoint does not return (health,
// config_schema, example_config, metadata) are intentionally absent so consumers
// cannot read list-absent data without a type error.
export interface Plugin {
  name: string
  display_name: string
  description: string
  version: string
  category: string
  capabilities: string[]
  status: PluginStatus
}

// A listed plugin is compiled in, so the backend sends available and enabled as
// true (internal/api/sync_handlers.go). The UI reads neither. There is no stored
// plugin configuration, so the answer has no "configured".
export interface PluginStatus {
  available: boolean
  enabled: boolean
}

export interface PluginSchema {
  version: string
  properties: Record<string, PluginSchemaProperty>
  required: string[] | null
  examples?: Record<string, any>[]
}

export interface PluginSchemaProperty {
  type: 'string' | 'number' | 'boolean' | 'array' | 'object'
  description: string
  default?: any
  enum?: any[]
  minimum?: number
  maximum?: number
  pattern?: string
  items?: PluginSchemaProperty
  properties?: Record<string, PluginSchemaProperty>
  sensitive?: boolean
}

export interface PluginCategory {
  name: string
  display_name: string
  description: string
  plugin_count: number
  plugins: Plugin[]
}

export interface ListPluginsResult {
  plugins: Plugin[]
  categories: PluginCategory[]
  meta?: Metadata
}

/**
 * List all available plugins with optional filtering
 */
export async function listPlugins(category?: string): Promise<ListPluginsResult> {
  const res = await api.get<APIResponse<{ plugins: Plugin[]; categories: PluginCategory[] }>>('/export/plugins', {
    params: { 
      category: category || undefined
    },
  })
  
  if (!res.data.success) {
    throw new Error(res.data.error?.message || 'Failed to load the formats')
  }
  
  return { 
    plugins: res.data.data?.plugins || [], 
    categories: res.data.data?.categories || [],
    meta: res.data.meta 
  }
}

/**
 * Get configuration schema for a plugin
 */
export async function getPluginSchema(name: string): Promise<PluginSchema> {
  const res = await api.get<APIResponse<PluginSchema>>(`/export/plugins/${name}/schema`)
  
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to load export options')
  }

  return res.data.data
}
