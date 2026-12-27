// What the settings of a device say, and how the Overview writes them.
import { isHidden } from '@/utils/reading'

const secretName = /pass|psk|secret|token|key/i

const holdsValues = (value: unknown) =>
  value !== null && typeof value === 'object' &&
  !(Array.isArray(value) && value.every((item) => item === null || typeof item !== 'object'))

// Whether a difference is written with its two values: not for a secret, not for a whole section.
export function writtenAs(change: { path: string; expected?: unknown; actual?: unknown }): 'values' | 'secret' | 'section' {
  const name = change.path.slice(change.path.lastIndexOf('.') + 1)
  const redacted = change.expected === '[redacted]' || change.actual === '[redacted]'
  if (secretName.test(name) || isHidden(change) || redacted) return 'secret'
  return holdsValues(change.expected) || holdsValues(change.actual) ? 'section' : 'values'
}

// The settings text of a record is there and cannot be read, so it says nothing of a login.
export const unreadable = (settings: string | undefined) => !!settings && parse(settings) === null

function parse(settings: string | undefined): any {
  try {
    const doc = settings ? JSON.parse(settings) : null
    return doc && typeof doc === 'object' ? doc : null
  } catch {
    // Settings that are not JSON (the routes return the mask whole) hold nothing readable.
    return null
  }
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

// The manager reads the flat keys. It falls back to the nested pair older versions wrote only when
// both flat values are empty and the pair is complete (configuration.LegacyDeviceAuth), so this
// picks one pair and never mixes the two.
export function readLogin(settings: string | undefined): { username: string; password: string } {
  const doc = parse(settings)
  if (!doc) return { username: '', password: '' }
  const flat = { username: text(doc.auth_user), password: text(doc.auth_pass) }
  if (flat.username !== '' || flat.password !== '') return flat
  const nested = doc.auth && typeof doc.auth === 'object' ? doc.auth : {}
  const legacy = { username: text(nested.username), password: text(nested.password) }
  return legacy.username !== '' && legacy.password !== '' ? legacy : { username: '', password: '' }
}

// The generation of the device in words, or nothing where the record does not say it.
export function generationName(settings: string | undefined): string {
  const names: Record<number, string> = { 1: 'first', 2: 'second', 3: 'third', 4: 'fourth' }
  const name = names[Number(parse(settings)?.gen)]
  return name ? `${name} generation` : ''
}
