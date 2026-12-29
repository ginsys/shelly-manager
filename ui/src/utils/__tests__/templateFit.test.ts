import { describe, it, expect } from 'vitest'
import type { TemplateFit, TemplateFitSetting } from '@/api/templates'
import { fitNotes } from '../templateFit'

// ginsys/shelly-manager#1105: the line at a refused template says what a person can do about it.
const fit = (more: Partial<TemplateFit>): TemplateFit =>
  ({ assigned: false, other_model: false, unknown_generation: false, blocked: [], already_refused: [], ...more })
const setting = (path: string, name: string, more: Partial<TemplateFitSetting> = {}): TemplateFitSetting =>
  ({ path, name, in_template: true, ...more })

const LOGIN = 'The login is half filled in: turn it on with a user name and a password, or leave the login out.'
const timezone = setting('system', 'System Settings', { settings: ['System Settings › Device Settings › Timezone'] })
const enable = setting('auth.enable', 'Authentication › Enable Authentication', { in_template: false })

describe('the note on older firmware', () => {
  it('names one setting, or several, and says that a send leaves them out', () => {
    expect(fitNotes(fit({ older_firmware: ['Eco mode'] })))
      .toEqual(['Its firmware does not have: Eco mode. A send leaves it out.'])
    expect(fitNotes(fit({ older_firmware: ['Eco mode', 'CoIoT'] })))
      .toEqual(['Its firmware does not have: Eco mode, CoIoT. A send leaves them out.'])
  })
})

describe('the line at a refused template', () => {
  it('names the setting with its place and says to remove it', () => {
    expect(fitNotes(fit({ blocked: [timezone] })))
      .toEqual(['This device cannot take: Timezone (System Settings › Device Settings). Remove it from the template.'])
  })

  it('names each setting and says to remove them', () => {
    const two = setting('system', 'System Settings', {
      settings: ['System Settings › Debug › Level', 'System Settings › Device Settings › Timezone'],
    })
    expect(fitNotes(fit({ blocked: [two] }))).toEqual([
      'This device cannot take: Level (System Settings › Debug), Timezone (System Settings › Device Settings). Remove them from the template.',
    ])
  })

  it.each([
    ['a half login', [enable]],
    ['a login turned on without a password', [setting('auth.pass', 'Authentication › Password', { in_template: false })]],
    ['both halves at once', [enable, setting('auth.user', 'Authentication › Username', { in_template: false })]],
  ])('says what to do about %s', (_, blocked) => {
    expect(fitNotes(fit({ blocked }))).toEqual([LOGIN])
  })

  it('says both things of a half login and another setting', () => {
    expect(fitNotes(fit({ blocked: [enable, timezone] }))).toEqual([
      LOGIN,
      'This device cannot take: Timezone (System Settings › Device Settings). Remove it from the template.',
    ])
  })

  it('names a setting the template holds that apply refuses as it is', () => {
    expect(fitNotes(fit({ blocked: [setting('auth.user', 'Authentication › Username')] })))
      .toEqual(['This device cannot take: Username (Authentication). Remove it from the template.'])
  })

  it('does not say to remove a setting the template does not hold', () => {
    expect(fitNotes(fit({ blocked: [setting('mqtt.port', 'MQTT Settings › Port', { in_template: false })] })))
      .toEqual(['This device cannot take with this template: Port (MQTT Settings).'])
  })

  it.each([
    ['one setting', ['mqtt.port'], 'Port (MQTT Settings). It comes'],
    ['two settings', ['mqtt.port', 'mqtt.server'], 'Port (MQTT Settings), Server (MQTT Settings). They come'],
  ])('says where %s another layer holds comes from', (_, paths, start) => {
    const names: Record<string, string> = { 'mqtt.port': 'MQTT Settings › Port', 'mqtt.server': 'MQTT Settings › Server' }
    const blocked = paths.map(path => setting(path, names[path], { in_template: false, elsewhere: true }))

    expect(fitNotes(fit({ blocked })))
      .toEqual([`This device cannot take with this template: ${start} from another template or from the device's own settings.`])
  })

  it('has no line that calls a part of this program Apply', () => {
    const all = fitNotes(fit({
      unknown_generation: true,
      blocked: [timezone],
      already_refused: [setting('wifi.ap.pass', 'Wi-Fi AP password', { in_template: false })],
    }))
    expect(all).toContain('Its stored settings give no device generation that Shelly Manager can send settings to.')
    expect(all).toContain('This device already cannot take, also without this template: Wi-Fi AP password.')
    expect(all.join(' ')).not.toContain('Apply')
  })

  it('keeps saying which model a template is made for', () => {
    const already = [setting('wifi.ap.pass', 'Wi-Fi AP password', { in_template: false })]
    expect(fitNotes(fit({ other_model: true, already_refused: already }), 'SHSW-25')).toEqual([
      'This template is made for SHSW-25.',
      'This device already cannot take: Wi-Fi AP password.',
    ])
  })
})
