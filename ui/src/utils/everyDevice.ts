// What the template list and a template's page say of the server's answer to "does every device take
// all the settings?" (the every_device field of a template).
import type { ConfigTemplate, EveryDevice, EveryDeviceLeftOut, EveryDeviceRefusal } from '@/api/templates'
import { placed } from '@/utils/templateFit'

// The column Devices of the list. No number is not the same as no device.
export function devicesText(count?: number): string {
  if (count === undefined) return 'not known'
  if (count === 0) return 'none'
  return count === 1 ? '1 device' : `${count} devices`
}

// The column Fits of the list. A template without a setting says so before its model.
export function fitsText(template: ConfigTemplate): string {
  if (template.no_settings) return 'No settings yet'
  if (template.model_name) return `Only ${template.model_name}`
  return everyDeviceMark(template.every_device) || 'not known'
}

export function everyDeviceMark(every?: EveryDevice): string {
  if (!every) return ''
  if (every.check_failed) return 'Could not be checked'
  return every.fits ? 'Fits every device' : 'Does not fit every device'
}

const SHARED = {
  address: 'two devices cannot share a fixed address. Use DHCP.',
  client_id: 'two devices cannot share it. Leave it out.',
}

// "a", "a and b", "a, b and c".
const listed = (parts: string[]) =>
  parts.length < 2 ? parts.join('') : `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`

export const everyDeviceLeftOutLine = (left: EveryDeviceLeftOut): string =>
  `${placed(left.name)}: not on ${listed(left.models)}; a send leaves it out there.`

export function everyDeviceLine(refusal: EveryDeviceRefusal): string {
  const who = refusal.all_first_gen ? ['every first generation device'] : [...(refusal.models ?? [])]
  if (refusal.second_gen) {
    who.push(`${refusal.second_gen} second generation ${refusal.second_gen === 'every' ? 'device' : 'devices'}`)
  }

  const said: string[] = []
  if (who.length > 0) said.push(`refused by ${listed(who)}.`)
  if (refusal.shared) {
    const why = SHARED[refusal.shared]
    said.push(said.length > 0 ? why.charAt(0).toUpperCase() + why.slice(1) : why)
  }
  return `${placed(refusal.name)}: ${said.join(' ')}`
}
