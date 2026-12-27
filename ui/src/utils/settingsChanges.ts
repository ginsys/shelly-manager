import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import {
  formatLabel, formatValue, getAt, isItem, itemKey, listIds, sameValue, SAVED_SECRET_MASK, type ConfigBody, type ConfigPath,
} from '@/utils/config-form'
import { schemaRoot } from '@/utils/reading'
import { formPath, isChannelLimit } from '@/utils/settingsTable'

export interface SettingsChange {
  path: string
  name: string
  // What it changes from and to, in words that never hold a password.
  text: string
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

const emptyToNothing = (value: unknown) => (isObject(value) && Object.keys(value).length === 0 ? undefined : value)

// The leaf places at which two bodies differ: a list of channels item by id, any other list whole.
function places(before: unknown, after: unknown, node: SchemaProperty | undefined, path: ConfigPath): [ConfigPath, SchemaProperty | undefined][] {
  const both = [before, after]
  // A list typed as an object is named whole: its keys may hold an address.
  if (!node?.items && both.some(isObject) && both.every((v) => v === undefined || isObject(v))) {
    const keys = new Set(both.flatMap((v) => Object.keys((v ?? {}) as object)))
    // The id of an item names it.
    if (isItem(path[path.length - 1] ?? '')) keys.delete('id')
    return [...keys].flatMap((key) => places(
      (before as Record<string, unknown> | undefined)?.[key],
      (after as Record<string, unknown> | undefined)?.[key],
      node?.properties?.[key], [...path, key]))
  }
  const ids = node?.items?.properties?.id && both.every((v) => v === undefined || (Array.isArray(v) && listIds(v) !== null))
    ? [...new Set(both.flatMap((v) => (Array.isArray(v) ? listIds(v)! : [])))]
    : []
  if (ids.length > 0) {
    const item = (list: unknown, id: number) => (list as any[] | undefined)?.[listIds(list as any[])!.indexOf(id)]
    const [was, is] = both.map((v) => (Array.isArray(v) ? listIds(v)! : []))
    // Channels that changed places are a change too: the list is saved in its order.
    const moved = was.filter((id) => is.includes(id)).join() !== is.filter((id) => was.includes(id)).join()
    let unnamed = false
    const inside = ids.sort((a, b) => a - b).flatMap((id) => {
      const found = places(item(before, id), item(after, id), node!.items, [...path, itemKey(id)])
      if (found.length === 0 && was.includes(id) !== is.includes(id)) unnamed = true
      return found
    })
    return moved || unnamed ? [[path, undefined], ...inside] : inside
  }
  return sameValue(emptyToNothing(before), emptyToNothing(after)) ? [] : [[path, node]]
}

// "Relay 0 › Name" for a channel, "Wi-Fi › Password" else.
function nameOf(path: ConfigPath, schema: ConfigSchema | null): string {
  let node: SchemaProperty | undefined = schemaRoot(schema) ?? undefined
  const names: string[] = []
  for (const [at, key] of path.entries()) {
    if (isItem(key) && at > 0) {
      node = node?.items
      names.splice(0, names.length, `${formatLabel(path[at - 1]).replace(/s$/, '')} ${key.slice(1)}`)
    } else {
      node = node?.properties?.[key]
      names.push(node?.title || formatLabel(key))
    }
  }
  // The whole body replaced, in the JSON view.
  return names.join(' › ') || 'All overrides'
}

// "Relay 3 › Name" for the key of an error, "relay.relays.3.name".
export const settingName = (key: string, schema: ConfigSchema | null): string => nameOf(formPath(key, schema), schema)

// What a save would change, old and new. A value the body does not set is the template's.
export function settingsChanges(
  held: ConfigBody,
  edited: ConfigBody,
  inherited: ConfigBody | null | undefined,
  schema: ConfigSchema | null,
  // The limit for all channels as saved, and as these changes leave it.
  limit: { before?: number; after?: number } = {},
): SettingsChange[] {
  return places(held, edited, schemaRoot(schema) ?? undefined, []).map(([path, node]) => {
    const old = getAt(held, path) ?? getAt(inherited, path)
    const own = getAt(edited, path)
    const value = own ?? getAt(inherited, path)
    // Only a plain value of a setting the schema knows, and knows not to be a password, is shown.
    const scalar = (v: unknown) => v === undefined || ['string', 'number', 'boolean'].includes(typeof v)
    // A list box holds its text while that does not parse, and the text of the actions holds addresses.
    const shown = !!node && node.format !== 'password' && node.type !== 'array' && scalar(old) && scalar(value) &&
      old !== SAVED_SECRET_MASK
    const said = (v: unknown, all?: number) => {
      if (v !== undefined && v !== '') return formatValue(v)
      return all !== undefined && isChannelLimit(path.map((key) => key.replace('#', '')).join('.')) ? `${all} (all channels)` : 'not set'
    }
    // Newly set here and equal to the template's: only whose value it is changes.
    const taken = getAt(held, path) === undefined && own !== undefined && sameValue(own, getAt(inherited, path))
    const text = node?.format === 'password'
      ? own === SAVED_SECRET_MASK ? `${SAVED_SECRET_MASK} is not stored: it stands for a saved password` : own !== undefined ? (own ? 'new password' : 'not set') : value === undefined ? 'not set' : "the template's password"
      : !shown ? 'changed' : taken ? `${said(value)}, set on this device` : `${said(old, limit.before)} → ${said(value, limit.after)}`
    return { path: path.join('.'), name: nameOf(path, schema), text }
  })
}
