// What the settings of a device say.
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
