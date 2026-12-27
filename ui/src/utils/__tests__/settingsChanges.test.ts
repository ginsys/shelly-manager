import { describe, it, expect } from 'vitest'
import { settingsChanges } from '../settingsChanges'
import { joinsNetwork } from '../settingsTable'
import type { ConfigSchema } from '@/api/typedConfig'

const schema = {
  type: 'object',
  properties: {
    wifi: { type: 'object', properties: { password: { type: 'string', format: 'password' } } },
    actions: { type: 'array', items: { type: 'object', properties: { url: { type: 'string' } } } },
    relay: {
      type: 'object',
      properties: {
        relays: { type: 'array', items: { type: 'object', properties: { id: { type: 'integer' }, name: { type: 'string' } } } },
      },
    },
  },
} as unknown as ConfigSchema

const texts = (held: object, edited: object, known: ConfigSchema | null = schema) =>
  settingsChanges(held as never, edited as never, {}, known).map((change) => `${change.name}: ${change.text}`)

describe('settingsChanges', () => {
  it('compares a channel list item by item', () => {
    const held = { relay: { relays: [{ id: 1, name: 'Fan' }] } }
    const edited = { relay: { relays: [{ id: 0, name: 'Lamp' }, { id: 1, name: 'Fan' }] } }
    expect(texts(held, edited)).toEqual(['Relay 0 › Name: not set → Lamp'])
  })

  // An address of an action may hold a token, and a key the schema leaves out may be a secret.
  it('shows no value it cannot tell from a secret', () => {
    const said = [
      ...texts({ actions: [{ url: 'http://192.0.2.1/?t=abc' }] }, { actions: [{ url: 'http://192.0.2.1/?t=def' }] }),
      ...texts({ wifi: { ap: { key: 'abc' } } }, { wifi: { ap: { key: 'def' } } }),
      ...texts({ wifi: { password: 'abc' } }, { wifi: { password: 'def' } }, null),
    ]
    expect(said).toEqual(['Actions: changed', 'Wifi › Ap › Key: changed', 'Wifi › Password: changed'])
  })

  it('names a list whose channels changed places', () => {
    const [one, two] = [{ id: 0, name: 'Fan' }, { id: 1, name: 'Lamp' }]
    expect(texts({ relay: { relays: [one, two] } }, { relay: { relays: [two, one] } })).toEqual(['Relay › Relays: changed'])
  })

  it('says of a password emptied in the JSON view that it is not set', () => {
    expect(texts({ wifi: { password: '********' } }, { wifi: { password: '' } })).toEqual(['Wifi › Password: not set'])
  })

  it('takes a key that looks like a channel number as a key', () => {
    expect(texts({}, { '#test': 1 })).toEqual(['#test: changed'])
  })

  it('names a channel added with nothing but its number', () => {
    expect(texts({}, { relay: { relays: [{ id: 1 }] } })).toEqual(['Relay › Relays: changed'])
  })

  it('does not call eight asterisks a new password', () => {
    expect(texts({}, { wifi: { password: '********' } })).toEqual(['Wifi › Password: ******** is not stored: it stands for a saved password'])
  })

  it('knows which settings the device joins the network with', () => {
    const joins = (path: string) => joinsNetwork({ path })
    expect(['wifi.enable', 'wifi.ssid', 'wifi.password', 'wifi.ipv4mode', 'wifi.static_ip.gw'].map(joins)).toEqual([true, true, true, true, true])
    expect(['wifi.ap.ssid', 'wifi.roam_threshold', 'wifi.recovery_reboot', 'mqtt.enable'].map(joins)).toEqual([false, false, false, false])
  })
})
