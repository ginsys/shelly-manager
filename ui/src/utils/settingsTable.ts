import type { ComparisonLine, KeptComparison, LineState } from '@/api/configNew'
import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import { formatLabel, formatValue, isItem, itemKey, subtreeApplicable, type ConfigPath } from '@/utils/config-form'
import { schemaAt, schemaRoot } from '@/utils/reading'

// The group of the values that are no setting of the model.
export const ALSO_REPORTED = 'also-reported'

export interface TableRow {
  path: string
  name: string
  // The name without the parts between the group and the setting, for a closed group's line.
  short: string
  description?: string
  state: LineState
  line?: ComparisonLine
  // Where a line's box writes, and the schema of that box. Absent where the line stays text.
  form?: ConfigPath
  schema?: SchemaProperty
}

export interface TableGroup {
  key: string
  title: string
  rows: TableRow[]
}

export const valueText = (value: unknown): string => {
  if (value === undefined || value === null) return '—'
  if (Array.isArray(value)) return value.length === 0 ? '(empty)' : value.map(valueText).join(', ')
  if (typeof value === 'object') {
    return Object.entries(value).map(([key, child]) => `${formatLabel(key)}: ${valueText(child)}`).join(', ')
  }
  return formatValue(value)
}

const isPosition = (key: string) => /^\d+$/.test(key)

// "relay.relays.1" for a path inside a channel, '' outside a list.
function channelOf(path: string): string {
  const keys = path.split('.')
  const at = keys.findIndex(isPosition)
  return at < 1 ? '' : keys.slice(0, at + 1).join('.')
}

// What the server says which channel stands at a place; its number need not be its position.
type Channels = Map<string, ComparisonLine>

// "Relay 0: lamp" for the channel that path stands in, '' outside a list.
function channelName(path: string, channels: Channels): string {
  const at = channelOf(path)
  if (!at) return ''
  const keys = at.split('.')
  const kind = formatLabel(keys[keys.length - 2]).replace(/s$/, '')
  const line = channels.get(at)
  const id = line?.item ?? Number(keys[keys.length - 1])
  return line?.name ? `${kind} ${id}: ${line.name}` : `${kind} ${id}`
}

function rowName(path: string, schema: ConfigSchema | null, channels: Channels): Pick<TableRow, 'name' | 'short'> {
  const keys = path.split('.')
  const channel = channelName(path, channels)
  // Below a channel the name starts at the channel; else below the section, which the group names.
  const from = channel ? keys.findIndex(isPosition) + 1 : Math.min(1, keys.length - 1)
  const names = keys.slice(from).map((key, i) => schemaAt(keys.slice(0, from + i + 1).join('.'), schema)?.title || formatLabel(key))
  const join = (parts: string[]) => parts.filter(Boolean).join(' › ')
  return { name: join([channel, ...names]), short: join([channel, ...names.slice(-1)]) }
}

// Every setting the schema names. A list of channels gives the settings of the channels that the
// comparison knows, and none it does not.
function schemaPaths(node: SchemaProperty | undefined, path: string, positions: Map<string, Set<string>>): string[] {
  if (node?.properties) {
    return Object.entries(node.properties).flatMap(([key, child]) =>
      schemaPaths(child, path ? `${path}.${key}` : key, positions))
  }
  if (node?.items?.properties) {
    return [...(positions.get(path) ?? [])].flatMap((at) => schemaPaths(node.items, `${path}.${at}`, positions))
  }
  return path ? [path] : []
}

// The place of one line in the settings a person edits: an item of a list by its id. A line has no box
// for a channel the device lacks, a setting apply cannot write, a list, or a secret the
// schema does not call a password, whose box would show it.
function boxOf(path: string, schema: ConfigSchema | null, channels: Channels, line: ComparisonLine | undefined): Pick<TableRow, 'form' | 'schema'> {
  if (line?.why === 'not_on_device') return {}
  let node: SchemaProperty | undefined = schemaRoot(schema) ?? undefined
  const form: ConfigPath = []
  const keys = path.split('.')
  for (const [at, key] of keys.entries()) {
    if (isPosition(key)) {
      const id = channels.get(keys.slice(0, at + 1).join('.'))?.item
      if (!node?.items?.properties?.id || id === undefined) return {}
      form.push(itemKey(id))
      node = node.items
    } else {
      node = node?.properties?.[key]
      form.push(key)
    }
  }
  if (!node || node.properties || node.type === 'array' || !subtreeApplicable(node)) return {}
  if (line?.secret && node.format !== 'password') return {}
  // The id of an item names it.
  if (isItem(form[form.length - 2] ?? '') && form[form.length - 1] === 'id') return {}
  return { form, schema: node }
}

// The groups of the table: one per section of the configuration, in the order of the schema.
export function tableGroups(
  schema: ConfigSchema | null,
  comparison: KeptComparison | null,
  extra: Record<string, unknown> | null = null,
): TableGroup[] {
  const lines = new Map((comparison?.lines ?? []).map((line) => [line.path, line]))
  const positions = new Map<string, Set<string>>()
  for (const path of lines.keys()) {
    const keys = path.split('.')
    keys.forEach((key, at) => {
      if (!isPosition(key)) return
      const list = keys.slice(0, at).join('.')
      positions.set(list, (positions.get(list) ?? new Set()).add(key))
    })
  }
  // Without a comparison, or with one that failed, a setting without a line may well be set here.
  const unlisted: LineState = comparison && !comparison.reason ? 'not_set' : 'not_checked'

  const groups = new Map<string, TableGroup>()
  const group = (key: string, title: string) => {
    let found = groups.get(key)
    if (!found) groups.set(key, (found = { key, title, rows: [] }))
    return found
  }
  const titleOf = (key: string) => schemaRoot(schema)?.properties?.[key]?.title || formatLabel(key)
  for (const key of Object.keys(schema?.properties ?? {})) group(key, titleOf(key))
  const also: TableRow[] = []
  const channels: Channels = new Map()
  for (const line of lines.values()) {
    if (line.item !== undefined) channels.set(channelOf(line.path), line)
  }

  const channelGone = [...lines.values()].filter((line) => line.why === 'not_on_device').map((line) => line.path)
  // A Shelly 2.5 keeps the model-wide power limit per channel; where those lines say it is set, the
  // model-wide setting must not read "Not set".
  const limitPerChannel = [...lines.values()].some((line) =>
    /^relay\.relays\.\d+\.max_power$/.test(line.path) && line.state !== 'not_set')
  const paths = new Set([...schemaPaths(schemaRoot(schema), '', positions), ...lines.keys()])
  for (const path of paths) {
    const line = lines.get(path)
    // A channel or section that the device does not have is one line, not one per setting.
    if (!line && channelGone.some((gone) => path.startsWith(`${gone}.`))) continue
    // The server leaves out the line that only labels a channel, so no line does not mean "Not set".
    if (!line && channelOf(path) && /\.(id|name|index)$/.test(path)) continue
    if (!line && limitPerChannel && path === 'power_metering.max_power') continue
    const node = schemaAt(path, schema)
    // A section or a channel list itself is no setting, unless the server says something about it.
    if (!line && (node?.properties || node?.items?.properties)) continue
    const whole = line?.why === 'not_on_device' && /(^[^.]+|\.\d+)$/.test(path)
      ? channelName(path, channels) || titleOf(path)
      : ''
    const row: TableRow = {
      path,
      ...(whole ? { name: whole, short: whole } : rowName(path, schema, channels)),
      description: node?.description,
      state: line?.state ?? unlisted,
      line,
    }
    if (schema && !node && line?.state === 'not_set') also.push(row)
    else group(path.split('.')[0], titleOf(path.split('.')[0])).rows.push({ ...row, ...boxOf(path, schema, channels, line) })
  }
  // Until a reading has been compared, what only it holds has no verdict.
  const reported: LineState = comparison?.read_at ? unlisted : 'not_checked'
  for (const [key, value] of Object.entries(extra ?? {})) {
    also.push({ path: key, name: key, short: key, state: reported, line: { path: key, state: 'not_set', device: value } })
  }
  const result = [...groups.values()].filter((g) => g.rows.length > 0)
  if (also.length > 0) result.push({ key: ALSO_REPORTED, title: 'What the device also reports', rows: also })
  return result
}

export const isSetHere = (row: TableRow): boolean => row.line !== undefined && row.line.state !== 'not_set'

// A list of action addresses is secret too and no password. `why` does not tell the two apart where
// nothing was compared, so the path does.
export const isPassword = (line: ComparisonLine | undefined): boolean =>
  !!line?.secret && !line.why && !line.path.startsWith('actions.')

// The state of a closed group, in words.
export function groupState(rows: TableRow[]): string {
  const count = (state: LineState) => rows.filter((row) => row.state === state).length
  const differs = count('differs')
  if (differs > 0) return `${differs} ${differs === 1 ? 'differs' : 'differ'}`
  if (count('not_read') > 0) return 'Not read yet'
  const unchecked = rows.filter((row) => row.state === 'not_checked')
  const passwords = unchecked.every((row) => isPassword(row.line))
  const left = unchecked.length === 0 ? ''
    : passwords ? (unchecked.length === 1 ? 'password not checked' : `${unchecked.length} passwords not checked`)
      : `${unchecked.length} not checked`
  if (count('same') > 0) return left ? `Same · ${left}` : 'Same'
  return left ? formatState(left) : '—'
}

const formatState = (words: string) => words.charAt(0).toUpperCase() + words.slice(1)

export const STATE_WORDS: Record<LineState, string> = {
  same: 'Same',
  differs: 'Differs',
  not_set: 'Not set here',
  not_checked: 'Not checked',
  not_read: 'Not read yet',
}
