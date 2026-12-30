import type { ComparisonLine, KeptComparison, LineState } from '@/api/configNew'
import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import {
  formatLabel, formatValue, getAt, isItem, isSettings, itemKey, listIds, sameValue, subtreeApplicable,
  type ConfigBody, type ConfigPath,
} from '@/utils/config-form'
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
  // Where "Reset" removes a saved value from: the row of a value the body holds here.
  reset?: ConfigPath
  // The row only holds the box of a list whose lines follow it, and has no state of its own.
  holder?: boolean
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
export function channelOf(path: string): string {
  const keys = path.split('.')
  const at = keys.findIndex(isPosition)
  return at < 1 ? '' : keys.slice(0, at + 1).join('.')
}

// A list of channels (relays, inputs, lights): its items carry the id by which the server merges them.
const isChannelList = (node: SchemaProperty | undefined) => !!node?.items?.properties?.id

// "relay.relays.3.name" as the path a box writes: the number after a list of channels is a channel's id.
export function formPath(key: string, schema: ConfigSchema | null): ConfigPath {
  let node: SchemaProperty | undefined = schemaRoot(schema) ?? undefined
  return key.split('.').map((part) => {
    if (isChannelList(node) && isPosition(part)) {
      node = node?.items
      return itemKey(Number(part))
    }
    node = node?.properties?.[part]
    return part
  })
}

// The server names a line in a list by its place, which a save or a failed read moves. A line of a list
// of channels is renamed to the channel's id. A list in which a place has no id, or two places have one
// id, keeps its places and is `placed`: no row of it can be known for a channel's.
function byChannel(lines: ComparisonLine[], schema: ConfigSchema | null, bodies: ConfigBody[]) {
  const places = new Map<string, Map<string, number | undefined>>()
  const listOf = (path: string) => {
    const at = channelOf(path)
    const dot = at.lastIndexOf('.')
    const list = at.slice(0, dot)
    return at && isChannelList(schemaAt(list, schema)) ? { list, place: at.slice(dot + 1) } : undefined
  }
  for (const line of lines) {
    const at = listOf(line.path)
    if (!at) continue
    const ids = places.get(at.list) ?? new Map<string, number | undefined>()
    places.set(at.list, ids.set(at.place, line.item ?? ids.get(at.place)))
  }
  const placed = new Set<string>()
  for (const [list, ids] of places) {
    const values = [...ids.values()]
    if (values.includes(undefined) || new Set(values).size !== values.length) placed.add(list)
  }
  // A body whose list cannot be addressed by id would get a new item from a box, not a changed one.
  const channels: string[] = []
  const walk = (node: SchemaProperty | undefined, path: string[]) => {
    for (const [key, child] of Object.entries(node?.properties ?? {})) walk(child, [...path, key])
    if (!isChannelList(node)) return
    for (const body of bodies) {
      const list = getAt(body, path)
      if (!Array.isArray(list)) continue
      const ids = listIds(list)
      // A negative id is no channel's, and no row could be named by it.
      if (ids?.every((id) => id >= 0)) channels.push(...ids.map((id) => `${path.join('.')}.${id}`))
      else placed.add(path.join('.'))
    }
  }
  walk(schemaRoot(schema) ?? undefined, [])
  const renamed = lines.map((line) => {
    const at = listOf(line.path)
    if (!at || placed.has(at.list)) return line
    const rest = line.path.slice(`${at.list}.${at.place}`.length)
    return { ...line, path: `${at.list}.${places.get(at.list)!.get(at.place)}${rest}` }
  })
  // In a placed list the number in a path is a place, so no channel id adds a row there.
  return { lines: renamed, placed, channels: channels.filter((at) => !placed.has(at.slice(0, at.lastIndexOf('.')))) }
}

// What the server says which channel stands at a path; its number need not be its place.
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

// The places a body holds a value at, as the table writes paths: a list of channels by the channel's
// number, any other list as one value.
function leavesOf(value: unknown, node: SchemaProperty | undefined, path: string, placed: Set<string>): string[] {
  // A list saved or typed as something else is one value too: its parts may be addresses.
  if (isSettings(value) && !node?.items) {
    return Object.entries(value).flatMap(([key, child]) =>
      leavesOf(child, node?.properties?.[key], path ? `${path}.${key}` : key, placed))
  }
  if (Array.isArray(value) && isChannelList(node) && !placed.has(path)) {
    return (listIds(value) ?? []).flatMap((id, at) => {
      const { id: _id, ...settings } = value[at] as Record<string, unknown>
      return leavesOf(settings, node!.items, `${path}.${id}`, placed)
    })
  }
  return path ? [path] : []
}

// Every setting the schema names. A list of channels gives the settings of the channels that the
// comparison knows, and none it does not. Any other list of settings (actions) is a row itself too.
function schemaPaths(node: SchemaProperty | undefined, path: string, positions: Map<string, Set<string>>): string[] {
  if (node?.properties) {
    return Object.entries(node.properties).flatMap(([key, child]) =>
      schemaPaths(child, path ? `${path}.${key}` : key, positions))
  }
  if (node?.items?.properties) {
    const rows = [...(positions.get(path) ?? [])].sort((a, b) => Number(a) - Number(b))
      .flatMap((at) => schemaPaths(node.items, `${path}.${at}`, positions))
    return isChannelList(node) ? rows : [path, ...rows]
  }
  return path ? [path] : []
}

// The place of one line in the settings a person edits. A line has no box for a section the device
// lacks, a setting apply cannot write, a list of channels, a channel's id, a list of channels whose rows
// are known by place only, or a secret the schema does not call a password, whose box would show it.
function boxOf(
  path: string, schema: ConfigSchema | null, line: ComparisonLine | undefined, placed: Set<string>,
): Pick<TableRow, 'form' | 'schema'> {
  if (line?.why === 'not_on_device') return {}
  const form = formPath(path, schema)
  let node: SchemaProperty | undefined = schemaRoot(schema) ?? undefined
  for (const [at, key] of form.entries()) {
    if (isItem(key) && (placed.has(path.split('.').slice(0, at).join('.')) || form[at + 1] === 'id')) return {}
    node = isItem(key) ? node?.items : node?.properties?.[key]
  }
  if (!node || node.properties || isChannelList(node) || !subtreeApplicable(node)) return {}
  if (line?.secret && node.format !== 'password') return {}
  return { form, schema: node }
}

// The groups of the table: one per section of the configuration, in the order of the schema.
export function tableGroups(
  schema: ConfigSchema | null,
  comparison: KeptComparison | null,
  extra: Record<string, unknown> | null = null,
  // The saved, edited and inherited bodies, and the lines whose box holds no complete number: a channel
  // one of them names has its rows although the comparison lists none.
  bodies: ConfigBody[] = [],
  unfinished: string[] = [],
  // The saved and inherited ones of them.
  holding: ConfigBody[] = [],
): TableGroup[] {
  const known = byChannel(comparison?.lines ?? [], schema, bodies)
  const lines = new Map(known.lines.map((line) => [line.path, line]))
  const positions = new Map<string, Set<string>>()
  for (const path of [...lines.keys(), ...known.channels, ...unfinished]) {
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
  const [saved, edited] = bodies
  // What the person saved or typed gets a row, also where neither the schema nor the server names it.
  const held = new Set([saved, edited].flatMap((body) => leavesOf(body, schemaRoot(schema) ?? undefined, '', known.placed)))
  const paths = new Set([...schemaPaths(schemaRoot(schema), '', positions), ...lines.keys(), ...held])
  const unsaved = (path: string) => !sameValue(getAt(saved, formPath(path, schema)), getAt(edited, formPath(path, schema)))
  for (const path of paths) {
    const line = lines.get(path)
    // A channel or section that the device does not have is one line, not one per setting.
    // What is typed here and not saved keeps its line.
    const own = held.has(path)
    const absent = !unfinished.includes(path) && channelGone.some((at) => path.startsWith(`${at}.`))
    const gone = absent && !unsaved(path)
    // A saved value stays in sight there too.
    if (!line && !own && gone) continue
    // Nor does a reset that waits for Save give a box there.
    const boxless = gone || (absent && getAt(edited, formPath(path, schema)) === undefined)
    // The server leaves out the line that only labels a channel, so no line does not mean "Not set".
    const channel = channelOf(path)
    const byId = !!channel && isChannelList(schemaAt(channel.slice(0, channel.lastIndexOf('.')), schema))
    if (!line && channel && (byId ? /\.id$/ : /\.(id|name|index)$/).test(path)) continue
    if (!line && !own && limitPerChannel && path === 'power_metering.max_power') continue
    const node = schemaAt(path, schema)
    // A section or a channel list itself is no setting, unless the server says something about it.
    if (!line && !own && (node?.properties || isChannelList(node))) continue
    const holder = !line && !!node?.items?.properties && !isChannelList(node) &&
      [...lines.keys()].some((other) => other.startsWith(`${path}.`))
    const whole = line?.why === 'not_on_device' && /(^[^.]+|\.\d+)$/.test(path)
      ? channelName(path, channels) || titleOf(path)
      : ''
    // What is saved or inherited here is set, also where the server lists no line or only the device's value. In a
    // placed list the number is a place, so no saved value can be looked up by it.
    const kept = !(channel && known.placed.has(channel.slice(0, channel.lastIndexOf('.')))) &&
      holding.some((body) => getAt(body, formPath(path, schema)) !== undefined)
    const row: TableRow = {
      path,
      ...(whole ? { name: whole, short: whole } : rowName(path, schema, channels)),
      description: node?.description,
      state: holder ? 'not_set' : kept && (!line || line.state === 'not_set') ? 'not_checked' : (line?.state ?? unlisted),
      line,
      ...(own ? { reset: formPath(path, schema) } : {}),
      ...(holder ? { holder } : {}),
    }
    if (schema && !node && line?.state === 'not_set') also.push(row)
    else group(path.split('.')[0], titleOf(path.split('.')[0])).rows.push({ ...row, ...(boxless ? {} : boxOf(path, schema, line, known.placed)) })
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

// The settings that differ, each under its group's name and its own.
export const differingRows = (schema: ConfigSchema | null, comparison: KeptComparison | null): TableRow[] =>
  tableGroups(schema, comparison).flatMap((group) => group.rows.filter((row) => row.state === 'differs')
    .map((row) => ({ ...row, name: `${group.title} › ${row.name}` })))

// What a line of the table says is set here, and what it says of the device.
// A secret holds no value. The result of a run says of each side whether it has one: the mask, or
// an empty text. The other pages give neither side.
const secretText = (value: unknown): string => (value ? 'Set' : valueText(undefined))

export function setText(row: TableRow): string {
  if (!row.line?.secret) return valueText(row.line?.set)
  return row.line.set == null && row.line.device == null ? 'Set' : secretText(row.line.set)
}

// unread: the device has no reading.
export function deviceText(row: TableRow, unread = false): string {
  if (isPassword(row.line)) return 'The device never shows it'
  if (row.line?.secret && row.line.device != null) return secretText(row.line.device)
  if (row.line?.why === 'not_on_device') return 'Not on the device'
  if (row.line?.why === 'not_in_reading') return 'Not in the reading'
  if (row.line?.why === 'not_on_model') return 'Not on this model'
  if (isNotSent(row)) return 'Not on this device'
  if (unread) return 'Not read yet'
  return valueText(row.line?.device)
}

// The limit that apply puts on each channel without one of its own: the model-wide one, on a Shelly 2.5
// in relay mode (comparableChannelMaxPower), where the server compares no model-wide value.
export function allChannelsLimit(
  schema: ConfigSchema | null, comparison: KeptComparison | null, body: ConfigBody, inherited: ConfigBody | null,
): number | undefined {
  if (schema?.['x-device-type'] !== 'SHSW-25' || !schemaAt('power_metering.max_power', schema)) return undefined
  const lines = comparison?.lines ?? []
  if (lines.some((line) => line.path === 'power_metering.max_power' && line.state !== 'not_set')) return undefined
  const read = (path: string[]) => getAt(body, path) ?? getAt(inherited, path)
  const mode = read(['system', 'device', 'mode']) ?? lines.find((line) => line.path === 'system.device.mode')?.device
  const limit = read(['power_metering', 'max_power'])
  return mode === 'relay' && typeof limit === 'number' ? limit : undefined
}

export const isChannelLimit = (path: string) => /^relay\.relays\.\d+\.max_power$/.test(path)

// The risk of a send that changes how a device joins the network.
export const CUT_OFF = 'A wrong name, password or address cuts the device off from Shelly Manager.'

// A change of one of these can cut the device off from Shelly Manager.
export const joinsNetwork = (change: { path: string }): boolean =>
  /^wifi\.(enable|ssid|password|ipv4mode|static_ip(\..+)?)$/.test(change.path)

// What a send writes beside the open changes, as far as the comparison tells: the settings that differ on the
// device, by group and name, whether one of them is how the device joins the network, and whether some could
// not be compared. changed: the paths of the open changes, with channels by their number. set: the bodies a
// send writes, so a setting the server lists no line for is not left out.
export function goesAlong(schema: ConfigSchema | null, comparison: KeptComparison | null, changed: string[], set: ConfigBody[] = []) {
  const rows = tableGroups(schema, comparison, null, set, [], set)
    .flatMap((group) => group.rows.filter((row) => !isNotSent(row))
      .map((row) => ({ path: row.path, state: row.state, name: `${group.title} › ${row.name}` })))
    .filter((row) => !changed.some((path) => row.path === path || row.path.startsWith(`${path}.`)))
  const differs = rows.filter((row) => row.state === 'differs')
  return {
    names: differs.map((row) => row.name),
    joins: differs.some(joinsNetwork),
    unchecked: rows.some((row) => row.state === 'not_checked'),
  }
}

export const isSetHere = (row: TableRow): boolean => row.line !== undefined && row.line.state !== 'not_set'

// Set here and left out of a send: the device does not report it, or its model does not have it.
export const isNotSent = (row: TableRow): boolean =>
  row.line?.why === 'not_reported' || row.line?.why === 'not_on_model'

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
  const unchecked = rows.filter((row) => row.state === 'not_checked' && !isNotSent(row))
  const passwords = unchecked.every((row) => isPassword(row.line))
  const notSent = rows.filter(isNotSent).length
  const left = [
    unchecked.length === 0 ? ''
      : passwords ? (unchecked.length === 1 ? 'password not checked' : `${unchecked.length} passwords not checked`)
        : `${unchecked.length} not checked`,
    notSent ? `${notSent} not sent` : '',
  ].filter(Boolean).join(' · ')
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
