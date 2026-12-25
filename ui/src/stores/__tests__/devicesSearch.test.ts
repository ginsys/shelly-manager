import { describe, it, expect, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useDevicesStore } from '../devices'
import type { Device } from '../../api/types'

// The database keeps a MAC without separators, and a person types it with them
// (ginsys/shelly-manager#1025).
describe('the device list search', () => {
  beforeEach(() => setActivePinia(createPinia()))

  function found(search: string): string[] {
    const store = useDevicesStore()
    store.items = [
      { id: 1, name: 'Plug', ip: '192.0.2.25', mac: '68C63A001025', type: 'Smart Plug' },
      { id: 2, name: 'Relay', ip: '192.0.2.26', mac: 'AA:BB:CC:DD:EE:02', type: 'SHSW-1' },
    ] as Device[]
    store.search = search
    return store.filteredItems.map(d => d.name as string)
  }

  it.each(['68:C6:3A', '68-c6-3a-00-10-25', '68 C6 3A 00 10 25', '68c63a'])('finds a stored MAC by %s', search => {
    expect(found(search)).toEqual(['Plug'])
  })

  it('finds a MAC that is stored with colons without them', () => {
    expect(found('aabbccddee02')).toEqual(['Relay'])
  })

  // The other row holds both characters as text. The plug holds neither, and nothing is left to
  // compare without them.
  it.each([':', '-'])('does not find every MAC by %s alone', search => {
    expect(found(search)).toEqual(['Relay'])
  })

  it.each(['no:such', '192:0'])('does not take %s as a MAC', search => {
    expect(found(search)).toEqual([])
  })
})
