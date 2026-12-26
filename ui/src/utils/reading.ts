import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import { formatLabel } from '@/utils/config-form'

// The keys of value in the order the form has them: the order of the schema, with what the schema
// does not name after it.
function inFormOrder(value: unknown, schema: SchemaProperty | undefined): unknown {
  if (Array.isArray(value)) return value.map((item) => inFormOrder(item, schema?.items))
  if (value === null || typeof value !== 'object') return value
  const known = Object.keys(schema?.properties ?? {})
  const rank = (key: string) => (known.includes(key) ? known.indexOf(key) : known.length)
  return Object.fromEntries(
    Object.entries(value as Record<string, unknown>)
      .sort(([a], [b]) => rank(a) - rank(b))
      .map(([key, child]) => [key, inFormOrder(child, schema?.properties?.[key])]),
  )
}

// A typed reading as the page shows it: without the raw part, in the order of the form.
export function formReading(typed: Record<string, any>, schema: ConfigSchema | null): Record<string, any> {
  const { raw: _raw, ...settings } = typed
  return inFormOrder(settings, schema ? { type: 'object', properties: schema.properties } : undefined) as Record<string, any>
}

export function sectionTitles(schema: ConfigSchema | null): Record<string, string> {
  return Object.fromEntries(
    Object.entries(schema?.properties ?? {}).flatMap(([key, section]) => (section.title ? [[key, section.title]] : [])),
  )
}

// The name of the line a changed setting has in the form: "relay.relays.0.name" is
// "Relay Configuration › Relays › 1 › Name".
export function settingName(path: string, schema: ConfigSchema | null): string {
  const [section, ...rest] = path.split('.')
  const title = sectionTitles(schema)[section] ?? formatLabel(section)
  return [title, ...rest.map((key) => (/^\d+$/.test(key) ? String(Number(key) + 1) : formatLabel(key)))].join(' › ')
}
