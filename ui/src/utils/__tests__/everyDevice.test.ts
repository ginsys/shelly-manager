import { describe, expect, it } from 'vitest'
import { everyDeviceLine, everyDeviceMark } from '../everyDevice'

const keepAlive = { path: 'mqtt.keep_alive', name: 'MQTT Settings › Keep Alive' }

describe('everyDeviceMark', () => {
  it('says whether the template fits, and nothing without an answer', () => {
    expect(everyDeviceMark({ fits: true, refused: [] })).toBe('Fits every device')
    expect(everyDeviceMark({ fits: false, refused: [keepAlive] })).toBe('Does not fit every device')
    expect(everyDeviceMark({ fits: false, refused: [], check_failed: 'the template cannot be read' }))
      .toBe('Could not be checked')
    expect(everyDeviceMark(undefined)).toBe('')
  })
})

describe('everyDeviceLine', () => {
  it('names the setting and the devices that refuse it', () => {
    expect(everyDeviceLine({ ...keepAlive, second_gen: 'every' }))
      .toBe('Keep Alive (MQTT Settings): refused by every second generation device.')
    expect(everyDeviceLine({ ...keepAlive, models: ['Shelly 1'] }))
      .toBe('Keep Alive (MQTT Settings): refused by Shelly 1.')
    expect(everyDeviceLine({ ...keepAlive, models: ['Shelly i3', 'Shelly Dimmer'], second_gen: 'some' }))
      .toBe('Keep Alive (MQTT Settings): refused by Shelly i3, Shelly Dimmer and some second generation devices.')
    expect(everyDeviceLine({ ...keepAlive, models: ['Shelly 1', 'Shelly 1PM'], all_first_gen: true }))
      .toBe('Keep Alive (MQTT Settings): refused by every first generation device.')
  })

  it('says what two devices cannot share', () => {
    expect(everyDeviceLine({ path: 'wifi.static_ip.ip', name: 'WiFi Settings › Static IP › IP', shared: 'address' }))
      .toBe('IP (WiFi Settings › Static IP): two devices cannot share a fixed address. Use DHCP.')
    expect(everyDeviceLine({ path: 'mqtt.id', name: 'MQTT Settings › Client ID', shared: 'client_id' }))
      .toBe('Client ID (MQTT Settings): two devices cannot share it. Leave it out.')
    expect(everyDeviceLine({
      path: 'network.eth.ipv4mode', name: 'Network › Ethernet › IPv4 mode',
      all_first_gen: true, second_gen: 'some', shared: 'address',
    })).toBe('IPv4 mode (Network › Ethernet): refused by every first generation device and some second generation devices. Two devices cannot share a fixed address. Use DHCP.')
  })
})
