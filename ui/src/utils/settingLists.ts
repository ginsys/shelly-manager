import type { SettingDevice, SettingDifference, SettingLists } from '@/api/commonSettings'
import type { ConfigSchema } from '@/api/typedConfig'
import { formatValue } from '@/utils/config-form'
import { schemaChild, schemaRoot } from '@/utils/reading'

// The words of the lists on the common-settings page.

const NAMES_SHOWN = 5
const VALUES_SHOWN = 3

export const NOT_IN_TEMPLATE_REASONS: Record<string, string> = {
  channel_count: 'the devices have different numbers of channels',
  other_channel: 'another channel has nothing in common',
}

function valueWord(value: unknown): string {
  if (typeof value === 'boolean') return value ? 'on' : 'off'
  if (Array.isArray(value)) return value.length === 0 ? 'none' : value.join(', ')
  return formatValue(value)
}

// A word of ours starts a sentence with a capital; a device's own value stays as it is.
function sentenceWord(value: unknown): string {
  const word = valueWord(value)
  const ours = typeof value === 'boolean' || (Array.isArray(value) && value.length === 0)
  return ours ? word.charAt(0).toUpperCase() + word.slice(1) : word
}

function deviceNames(devices: SettingDevice[]): string {
  const named = devices.slice(0, NAMES_SHOWN).map((d) => d.deviceName || `Device ${d.deviceId}`)
  const more = devices.length - named.length
  return named.join(', ') + (more > 0 ? ` and ${more} more` : '')
}

// What follows a setting's name: who holds which value, who holds none, and which types have it.
export function differenceText({ values, missing, only }: SettingDifference): string {
  const [first, second] = values
  const held = values.reduce((sum, v) => sum + v.devices.length, 0)
  const sentences: string[] = []
  if (!second) {
    sentences.push(`${valueWord(first.value)} on ${held} of ${held} that ${held === 1 ? 'holds' : 'hold'} it.`)
  } else {
    // Where no value is used more than another, none is the exception: each is named with its devices.
    const tie = first.devices.length === second.devices.length
    const shown = values.slice(0, VALUES_SHOWN)
    shown.forEach(({ value, devices }, i) => {
      if (tie) sentences.push(`${valueWord(value)}: ${deviceNames(devices)}.`)
      else if (i === 0) sentences.push(`${valueWord(value)} for ${devices.length} of ${held}.`)
      else sentences.push(`${sentenceWord(value)}: ${deviceNames(devices)}.`)
    })
    const more = values.length - shown.length
    if (more > 0) sentences.push(`And ${more} other ${more === 1 ? 'value' : 'values'}.`)
  }
  if (missing.length > 0) sentences.push(`Not in the import of: ${deviceNames(missing)}.`)
  if (only.length > 0) sentences.push(`Only these types have this setting: ${only.join(', ')}.`)
  return sentences.join(' ')
}

// The entries in the order the form has their settings, a list's items by number.
export function inFormOrder<T extends { path: string }>(entries: T[], schema: ConfigSchema | null): T[] {
  const ranks = (path: string) => {
    let node = schemaRoot(schema)
    return path.split('.').map((key) => {
      const known = Object.keys(node?.properties ?? {})
      node = schemaChild(node, key)
      if (/^\d+$/.test(key)) return Number(key)
      return known.includes(key) ? known.indexOf(key) : known.length
    })
  }
  const compare = (a: number[], b: number[]) => {
    const at = a.findIndex((rank, i) => rank !== b[i])
    return at < 0 ? a.length - b.length : a[at] - (b[at] ?? -1)
  }
  return entries
    .map((entry) => ({ entry, rank: ranks(entry.path) }))
    .sort((a, b) => compare(a.rank, b.rank) || a.entry.path.localeCompare(b.entry.path))
    .map(({ entry }) => entry)
}

// How many listed settings each section has: what a template from the common settings leaves out.
export function leftOutPerSection(lists: SettingLists): Record<string, number> {
  const counts = new Map<string, number>()
  for (const { path } of [...lists.differences, ...lists.onlySome, ...lists.notInTemplate]) {
    const section = path.split('.')[0]
    counts.set(section, (counts.get(section) ?? 0) + 1)
  }
  return Object.fromEntries(counts)
}
