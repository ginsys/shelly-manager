import type { TemplateFit, TemplateFitSetting } from '@/api/templates'

// The words for what the check of one template on one device says, the same on the template page and on
// the device page.

const names = (settings: TemplateFitSetting[]) => settings.map(s => s.name).join(', ')

export const cannotTake = (fit: TemplateFit) => fit.other_model || fit.unknown_generation || fit.blocked.length > 0

export function fitNotes(fit: TemplateFit, deviceType?: string): string[] {
  const lines: string[] = []
  if (fit.check_failed) lines.push(`Could not be checked: ${fit.check_failed}`)
  if (fit.other_model) lines.push(`This template is made for ${deviceType}`)
  if (fit.unknown_generation) lines.push('Its stored settings give no generation that Apply works with')
  if (fit.blocked.length > 0) lines.push(`Apply refuses with this template: ${names(fit.blocked)}`)
  if (fit.already_refused.length > 0) {
    // A template of another model is not checked against a device that does not use it.
    const also = fit.other_model && !fit.assigned ? '' : ', also without this template'
    lines.push(`Apply refuses this device already${also}: ${names(fit.already_refused)}`)
  }
  return lines
}
