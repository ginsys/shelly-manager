// What a page says of one template on one device (GET /config/template-fit). The list of templates of a
// device and the list of devices of a template say it with these words.
import type { TemplateFit, TemplateFitSetting } from '@/api/templates'

// "System Settings › Device Settings › Timezone" reads as "Timezone (System Settings › Device Settings)".
export function placed(name: string): string {
  const titles = name.split(' › ')
  const setting = titles.pop()!
  return titles.length > 0 ? `${setting} (${titles.join(' › ')})` : setting
}

// The settings of each refusal: those the template holds under a section, or the refused one itself.
const settingsOf = (refused: TemplateFitSetting[]) =>
  refused.flatMap(refusal => refusal.settings ?? [refusal.name]).map(placed)

// A login that lacks a half: apply names the switch, or a half the template does not hold.
const halfLogin = (refusal: TemplateFitSetting) =>
  refusal.path === 'auth.enable' || (refusal.path.startsWith('auth.') && !refusal.in_template)

export const cannotTake = (fit: TemplateFit) =>
  fit.other_model || fit.unknown_generation || fit.blocked.length > 0

export function fitNotes(fit: TemplateFit, deviceType?: string): string[] {
  const notes: string[] = []
  if (fit.check_failed) notes.push(`Could not be checked: ${fit.check_failed}.`)
  if (fit.other_model) notes.push(`This template is made for ${deviceType}.`)
  if (fit.unknown_generation) {
    notes.push('Its stored settings give no device generation that Shelly Manager can send settings to.')
  }
  const rest = fit.blocked.filter(refusal => !halfLogin(refusal))
  if (rest.length < fit.blocked.length) {
    notes.push('The login is half filled in: turn it on with a user name and a password, or leave the login out.')
  }
  const own = settingsOf(rest.filter(refusal => refusal.in_template))
  if (own.length > 0) {
    notes.push(`This device cannot take: ${own.join(', ')}. Remove ${own.length > 1 ? 'them' : 'it'} from the template.`)
  }
  // Another template or an override brings these, so removing from this template would not help.
  const brought = settingsOf(rest.filter(refusal => !refusal.in_template))
  if (brought.length > 0) {
    // Said only where the server found each of them in another layer.
    const from = rest.every(refusal => refusal.in_template || refusal.elsewhere)
      ? ` ${brought.length > 1 ? 'They come' : 'It comes'} from another template or from the device's own settings.`
      : ''
    notes.push(`This device cannot take with this template: ${brought.join(', ')}.${from}`)
  }
  const lacked = fit.not_on_model ?? []
  if (lacked.length > 0) {
    notes.push(`Not on this model: ${lacked.join(', ')}. A send leaves ${lacked.length > 1 ? 'them' : 'it'} out.`)
  }
  const older = fit.older_firmware ?? []
  if (older.length > 0) {
    notes.push(`Its firmware does not have: ${older.join(', ')}. A send leaves ${older.length > 1 ? 'them' : 'it'} out.`)
  }
  if (fit.already_refused.length > 0) {
    // A template of another model that is not assigned was not put to the check.
    const also = fit.other_model && !fit.assigned ? '' : ', also without this template'
    notes.push(`This device already cannot take${also}: ${settingsOf(fit.already_refused).join(', ')}.`)
  }
  return notes
}
