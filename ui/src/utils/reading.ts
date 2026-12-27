import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import { formatLabel } from '@/utils/config-form'
import { MASK } from '@/utils/templateFromImport'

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
  return inFormOrder(settings, schemaRoot(schema)) as Record<string, any>
}

// A change of a secret: the server sends the mask for its value, on either side.
export const isHidden = (change: { expected?: unknown; actual?: unknown }) =>
  change.expected === MASK || change.actual === MASK

const isPosition =(key: string) => /^\d+$/.test(key)

// The schema one key below node: a position in a list is the list's item, any other key a property.
export const schemaChild = (node: SchemaProperty | undefined, key: string): SchemaProperty | undefined =>
  isPosition(key) ? node?.items : node?.properties?.[key]

export const schemaRoot = (schema: ConfigSchema | null): SchemaProperty | undefined =>
  schema ? { type: 'object', properties: schema.properties } : undefined

export const schemaAt = (path: string, schema: ConfigSchema | null): SchemaProperty | undefined =>
  path.split('.').reduce(schemaChild, schemaRoot(schema))

// The form names a list item by its id and, where it has one, its name.
function itemName(item: any, position: string): string {
  const id = typeof item?.id === 'number' ? item.id : Number(position)
  return typeof item?.name === 'string' && item.name !== '' ? `Item ${id}: ${item.name}` : `Item ${id}`
}

// The name of the line a changed setting has in the form: "relay.relays.0.name" is
// "Relay Configuration › Relays › Item 0: Lamp › Name". reading holds the items the positions point at;
// before is the changed value of the reading before, which names an item that is gone.
export function settingName(path: string, schema: ConfigSchema | null, reading: unknown, before: unknown): string {
  let node = schemaRoot(schema)
  let value: any = reading
  return path
    .split('.')
    .map((key, index, keys) => {
      node = schemaChild(node, key)
      value = value?.[key]
      if (!isPosition(key)) return node?.title || formatLabel(key)
      return itemName(value ?? (index === keys.length - 1 ? before : undefined), key)
    })
    .join(' › ')
}
