import type { ConfigSchema, SchemaProperty } from '@/api/typedConfig'
import perDevicePaths from './perDevicePaths.json'
import secretPaths from './secretPaths.json'

// The string the server sends in place of a saved secret (internal/redact Placeholder). It is the
// only thing this file knows about secrets: the server decides what is one, and a template body must
// never hold this string, or applying the template would write it to a device.
export const MASK = '********'

// What is one device's own, so a template shared by a model or by every device must not carry it.
// Always left out, and the dialog says so. An address mode goes with its address: "static" with no
// address would misconfigure the device. The list is one file that a Go test holds equal to the server's
// own list (the common-settings route strips the same paths), and `*` stands for any list index, so a
// channel keeps its id and loses its name.
const PER_DEVICE_PATHS: string[] = perDevicePaths
export const PER_DEVICE_NOTE =
  'per-device name, hostname, MAC, MQTT client id and topic prefix, access-point name, channel names, coordinates and static address'

// The slots the server treats as secrets. A value there is never copied, whatever it is: an empty one
// would clear the password of every device the template is applied to. The list is one file that a Go
// test holds equal to the server's own list, so a slot the server adds fails that test until it is here.
const SECRET_PATHS: string[] = secretPaths

// Sections that start unticked: they hold the Wi-Fi network and the login of one site.
const UNTICKED_SECTIONS = ['wifi', 'network', 'auth']

export function defaultTicked(section: string): boolean {
  return !UNTICKED_SECTIONS.includes(section)
}

interface Walk {
  omittedSecrets: string[]
  leftOut: string[]
  notOffered: string[]
  cannotWrite: string[]
  // Whether the schema's marks say what apply writes: for a model apply does not support, every
  // setting is marked false.
  judge: boolean
}

function newWalk(schema: ConfigSchema): Walk {
  const judge = schema['x-apply-supported'] !== false
  return { omittedSecrets: [], leftOut: [], notOffered: [], cannotWrite: [], judge }
}

// Copies the part of value that the schema names, at every depth, and nothing else: a key the schema
// lacks is dropped (the server refuses a template key it does not know), a masked value is dropped
// and recorded, a per-device path is dropped and recorded, and so is a value outside the schema's
// enum (a device can hold one that apply refuses). A setting marked false, which apply cannot write
// or can write only in part, is dropped and recorded; a list id stays. A key missing from a section of the schema
// is recorded with the values the form does not offer. It answers undefined when nothing is left, so an
// empty object or list never reaches the body.
function project(value: unknown, schema: SchemaProperty | undefined, path: string, walk: Walk): unknown {
  const generic = path.replace(/\.\d+(?=\.|$)/g, '.*')
  if (PER_DEVICE_PATHS.includes(generic)) {
    walk.leftOut.push(generic)
    return undefined
  }
  if (value === MASK || (SECRET_PATHS.includes(generic) && value !== undefined && value !== null)) {
    walk.omittedSecrets.push(path)
    return undefined
  }
  if (value === null || value === undefined) return undefined
  if (!schema) {
    // The form has no field for it, which does not say that apply cannot write it. A whole section
    // that the model lacks is not named.
    if (walk.judge && path.includes('.')) walk.notOffered.push(path)
    return undefined
  }
  if (walk.judge && schema['x-applicable'] === false && !generic.endsWith('.id')) {
    walk.cannotWrite.push(path)
    return undefined
  }

  if (Array.isArray(value)) {
    if (!schema.items) return undefined
    const items = value
      .map((item, i) => project(item, schema.items, `${path}.${i}`, walk))
      .filter((item) => item !== undefined)
    return items.length > 0 ? items : undefined
  }
  if (typeof value === 'object') {
    if (!schema.properties) return undefined
    const out: Record<string, unknown> = {}
    for (const [key, child] of Object.entries(value as Record<string, unknown>)) {
      const kept = project(child, schema.properties[key], `${path}.${key}`, walk)
      if (kept !== undefined) out[key] = kept
    }
    return Object.keys(out).length > 0 ? out : undefined
  }
  if (schema.enum && !schema.enum.includes(value)) {
    walk.notOffered.push(path)
    return undefined
  }
  return value
}

// The sections of the typed import that a template for this device can hold: named in the device's
// schema, and not empty once secrets, per-device values and keys the schema lacks are gone.
export function importSections(typed: Record<string, any>, schema: ConfigSchema): string[] {
  const scratch = newWalk(schema)
  return Object.keys(typed).filter((key) => project(typed[key], schema.properties[key], key, scratch) !== undefined)
}

export interface TemplateBody {
  config: Record<string, any>
  // Schema paths of the secrets the body leaves out, of the per-device values it leaves out, of the
  // values the form does not offer, and of the settings apply cannot write or can write only in part.
  omittedSecrets: string[]
  leftOut: string[]
  notOffered: string[]
  cannotWrite: string[]
}

// Builds the config of a new template from the sections the user ticked. The import is not changed.
export function buildTemplateBody(typed: Record<string, any>, schema: ConfigSchema, ticked: string[]): TemplateBody {
  const walk = newWalk(schema)
  const config: Record<string, any> = {}
  for (const key of Object.keys(typed)) {
    if (!ticked.includes(key)) {
      // A section with nothing left has no box to tick, so its values that are not offered, or that
      // are marked false, are named here.
      const section = newWalk(schema)
      if (project(typed[key], schema.properties[key], key, section) === undefined) {
        walk.notOffered.push(...section.notOffered)
        walk.cannotWrite.push(...section.cannotWrite)
      }
      continue
    }
    const kept = project(typed[key], schema.properties[key], key, walk)
    if (kept !== undefined) config[key] = kept
  }
  return {
    config,
    omittedSecrets: [...new Set(walk.omittedSecrets)],
    leftOut: [...new Set(walk.leftOut)],
    notOffered: [...new Set(walk.notOffered)],
    cannotWrite: [...new Set(walk.cannotWrite)],
  }
}
