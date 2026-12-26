import { describe, it, expect } from 'vitest'
import type { ConfigSchema } from '@/api/typedConfig'
import {
  MASK,
  PER_DEVICE_NOTE,
  buildTemplateBody,
  defaultTicked,
  importSections,
} from '../templateFromImport'

// The schema of the device, as GET /config/schema?device_id=... answers: the sections a template for
// this model accepts, and the keys inside each.
const schema = {
  type: 'object',
  properties: {
    wifi: {
      type: 'object',
      properties: {
        enable: { type: 'boolean' },
        ssid: { type: 'string' },
        password: { type: 'string' },
        ipv4mode: { type: 'string' },
        static_ip: { type: 'object', properties: { ip: { type: 'string' } } },
        ap: { type: 'object', properties: { enable: { type: 'boolean' }, key: { type: 'string' } } },
      },
    },
    mqtt: {
      type: 'object',
      properties: {
        enable: { type: 'boolean' },
        server: { type: 'string' },
        user: { type: 'string' },
        pass: { type: 'string' },
        id: { type: 'string' },
      },
    },
    auth: {
      type: 'object',
      properties: { enable: { type: 'boolean' }, user: { type: 'string' }, pass: { type: 'string' } },
    },
    network: {
      type: 'object',
      properties: {
        eth: { type: 'object', properties: { enable: { type: 'boolean' }, ipv4mode: { type: 'string' }, ip: { type: 'object', properties: { ip: { type: 'string' } } } } },
        wifi: {
          type: 'object',
          properties: {
            sta: {
              type: 'object',
              properties: { ssid: { type: 'string' }, pass: { type: 'string' }, ipv4mode: { type: 'string' }, ip: { type: 'object', properties: { ip: { type: 'string' } } } },
            },
          },
        },
      },
    },
    system: {
      type: 'object',
      properties: {
        device: {
          type: 'object',
          properties: {
            name: { type: 'string' },
            mac: { type: 'string' },
            hostname: { type: 'string' },
            eco_mode: { type: 'boolean' },
          },
        },
        tz: { type: 'string' },
      },
    },
    coiot: {
      type: 'object',
      properties: { enable: { type: 'boolean' }, update_period: { type: 'integer' }, peer: { type: 'string' } },
    },
    relay: {
      type: 'object',
      properties: {
        relays: {
          type: 'array',
          items: { type: 'object', properties: { name: { type: 'string' }, default_state: { type: 'string' } } },
        },
      },
    },
  },
} as unknown as ConfigSchema

// The typed form of an import, as GET /devices/{id}/config/typed answers it, secrets masked.
function typedImport(): Record<string, any> {
  return {
    wifi: {
      enable: true,
      ssid: 'Home',
      password: MASK,
      static_ip: { ip: '192.0.2.9' },
      ap: { enable: false, key: MASK },
    },
    mqtt: { enable: true, server: 'broker:1883', user: 'iot', pass: MASK },
    auth: { enable: true, user: 'admin', pass: MASK },
    network: { wifi: { sta: { pass: MASK } } },
    system: { device: { name: 'plug-1', mac: 'AA:BB:CC:DD:EE:01', hostname: 'shelly1', eco_mode: true }, tz: 'Europe/Brussels' },
    coiot: { enabled: true, server: 'coiot:5683', port: 5683, period: 15 },
    color: { mode: 'white' },
    raw: { unknown: MASK },
    relay: { relays: [{ name: 'Light', default_state: 'off', secret_token: MASK }] },
  }
}

function hasMask(value: unknown): boolean {
  if (typeof value === 'string') return value === MASK
  if (Array.isArray(value)) return value.some(hasMask)
  if (value && typeof value === 'object') return Object.values(value).some(hasMask)
  return false
}

describe('importSections', () => {
  it('offers only sections the device schema names, and none that is empty after the projection', () => {
    const offered = importSections(typedImport(), schema)

    expect(offered).toEqual(expect.arrayContaining(['wifi', 'mqtt', 'auth', 'system', 'relay']))
    // color and raw are not in the schema; coiot is, but its typed keys (enabled, server, port, period)
    // are not the template's (enable, update_period, peer), so nothing of it survives. network holds
    // only a masked secret.
    expect(offered).not.toContain('color')
    expect(offered).not.toContain('raw')
    expect(offered).not.toContain('coiot')
    expect(offered).not.toContain('network')
  })
})

describe('defaultTicked', () => {
  it('starts wifi, network and auth unticked and every other section ticked', () => {
    expect(defaultTicked('wifi')).toBe(false)
    expect(defaultTicked('network')).toBe(false)
    expect(defaultTicked('auth')).toBe(false)
    expect(defaultTicked('mqtt')).toBe(true)
    expect(defaultTicked('system')).toBe(true)
    expect(defaultTicked('relay')).toBe(true)
  })
})

describe('buildTemplateBody', () => {
  // The schema lists the input modes apply accepts for the model; a device can hold one it does not.
  const inputs = {
    type: 'object',
    properties: {
      input: {
        type: 'object',
        properties: {
          inputs: {
            type: 'array',
            items: { type: 'object', properties: { mode: { type: 'string', enum: ['momentary', 'toggle'] }, inverted: { type: 'boolean' } } },
          },
        },
      },
    },
  } as unknown as ConfigSchema

  it('leaves out a value the schema does not offer and names it', () => {
    const typed = { input: { inputs: [{ mode: 'momentary_on_release', inverted: false }, { mode: 'toggle' }] } }

    const { config, notOffered } = buildTemplateBody(typed, inputs, ['input'])

    expect(config.input.inputs).toEqual([{ inverted: false }, { mode: 'toggle' }])
    expect(notOffered).toEqual(['input.inputs.0.mode'])
  })

  it('names a value it does not offer when nothing of its section is left to tick', () => {
    const typed = { input: { inputs: [{ mode: 'momentary_on_release' }] } }

    expect(importSections(typed, inputs)).toEqual([])
    expect(buildTemplateBody(typed, inputs, []).notOffered).toEqual(['input.inputs.0.mode'])
  })

  // The marks of a device's schema: what apply refuses for its model is marked false, and a setting
  // the model does not have is not there. A list id is marked false too and stays.
  const marked = {
    type: 'object',
    'x-apply-supported': true,
    properties: {
      cloud: {
        type: 'object',
        properties: { enable: { type: 'boolean', 'x-applicable': true }, server: { type: 'string', 'x-applicable': false } },
      },
      input: {
        type: 'object',
        properties: {
          inputs: {
            type: 'array',
            items: {
              type: 'object',
              properties: {
                id: { type: 'integer', 'x-applicable': false },
                type: { type: 'string', 'x-applicable': false },
                inverted: { type: 'boolean', 'x-applicable': true },
              },
            },
          },
          order: { type: 'array', items: { type: 'integer' }, 'x-applicable': false },
        },
      },
    },
  } as unknown as ConfigSchema
  const reading = {
    cloud: { enable: true, server: 'cloud.example', interval: 5 },
    input: { inputs: [{ id: 0, type: 'button', inverted: false }], order: [1, 0] },
    color: { mode: 'white' },
  }

  it('leaves out and names what apply cannot write on the model, and keeps the list ids', () => {
    const { config, cannotWrite, notOffered } = buildTemplateBody(reading, marked, ['cloud', 'input', 'color'])

    expect(config).toEqual({ cloud: { enable: true }, input: { inputs: [{ id: 0, inverted: false }] } })
    expect(cannotWrite).toEqual(['cloud.server', 'input.inputs.0.type', 'input.order'])
    // A key the form lacks is not known to be unwritable (a Gen2 apply writes wifi.ap, which no form
    // holds). color is no section of this model, so there is nothing of it to name.
    expect(notOffered).toEqual(['cloud.interval'])
  })

  it('names what the form lacks when nothing of its section is left to tick', () => {
    const only = { cloud: { interval: 5 } }

    expect(buildTemplateBody(only, marked, []).notOffered).toEqual(['cloud.interval'])
  })

  it('names it too when nothing of its section is left to tick', () => {
    const only = { cloud: { server: 'cloud.example' } }

    expect(importSections(only, marked)).toEqual([])
    expect(buildTemplateBody(only, marked, []).cannotWrite).toEqual(['cloud.server'])
  })

  it('judges nothing by the marks of a model apply does not support, which marks every setting', () => {
    const unsupported = { ...marked, 'x-apply-supported': false } as ConfigSchema

    const { config, cannotWrite } = buildTemplateBody(reading, unsupported, ['cloud'])

    expect(config).toEqual({ cloud: { enable: true, server: 'cloud.example' } })
    expect(cannotWrite).toEqual([])
  })

  it('never holds the placeholder at any depth, with every section ticked', () => {
    const { config } = buildTemplateBody(typedImport(), schema, Object.keys(schema.properties))

    expect(hasMask(config)).toBe(false)
    expect(JSON.stringify(config)).not.toContain(MASK)
    // A secret held under a key the schema names, inside an array item, is dropped too.
    // (a channel's name is the device's own and stays out, see below)
    expect(config.relay.relays[0]).toEqual({ default_state: 'off' })
  })

  it('keeps what is not a secret and lists the secrets it left out', () => {
    const { config, omittedSecrets } = buildTemplateBody(typedImport(), schema, ['mqtt', 'auth', 'wifi'])

    expect(config.mqtt).toEqual({ enable: true, server: 'broker:1883', user: 'iot' })
    expect(config.auth).toEqual({ enable: true, user: 'admin' })
    expect(omittedSecrets).toEqual(expect.arrayContaining(['mqtt.pass', 'auth.pass', 'wifi.password', 'wifi.ap.key']))
  })

  it('leaves out a section that is not ticked', () => {
    const { config } = buildTemplateBody(typedImport(), schema, ['mqtt'])

    expect(Object.keys(config)).toEqual(['mqtt'])
  })

  it('projects the body onto the device schema at every depth: no coiot, no color, no raw', () => {
    const { config } = buildTemplateBody(typedImport(), schema, ['coiot', 'color', 'raw', 'system'])

    expect(config).not.toHaveProperty('coiot')
    expect(config).not.toHaveProperty('color')
    expect(config).not.toHaveProperty('raw')
    // Inside a section the schema names, a key it lacks is dropped too.
    const { config: withExtra } = buildTemplateBody(
      { mqtt: { enable: true, extra_key: 'x', server: 's' } },
      schema,
      ['mqtt'],
    )
    expect(withExtra.mqtt).toEqual({ enable: true, server: 's' })
  })

  it('always leaves out what is one device\'s own: name, hostname, MAC, MQTT client id and every static address', () => {
    const typed = typedImport()
    typed.mqtt.id = 'shellyplug-s-AABBCC'
    typed.wifi.ipv4mode = 'static'
    typed.network = {
      eth: { enable: true, ipv4mode: 'static', ip: { ip: '192.0.2.8' } },
      wifi: { sta: { ssid: 'Home', ipv4mode: 'static', ip: { ip: '192.0.2.9' }, pass: MASK } },
    }
    const { config, leftOut } = buildTemplateBody(typed, schema, ['system', 'wifi', 'mqtt', 'network'])

    expect(config.system.device).toEqual({ eco_mode: true })
    expect(config.system.tz).toBe('Europe/Brussels')
    expect(config.wifi).not.toHaveProperty('static_ip')
    // The mode goes with the address: "static" with no address would misconfigure the device.
    expect(config.wifi).not.toHaveProperty('ipv4mode')
    expect(config.mqtt).not.toHaveProperty('id')
    expect(config.network).toEqual({ eth: { enable: true }, wifi: { sta: { ssid: 'Home' } } })
    expect(leftOut).toEqual(
      expect.arrayContaining([
        'system.device.name',
        'system.device.hostname',
        'system.device.mac',
        'wifi.static_ip',
        'wifi.ipv4mode',
        'mqtt.id',
        'network.eth.ip',
        'network.eth.ipv4mode',
        'network.wifi.sta.ip',
        'network.wifi.sta.ipv4mode',
      ]),
    )
    expect(PER_DEVICE_NOTE).toContain('MAC')
    expect(PER_DEVICE_NOTE).toContain('MQTT client id')
    expect(PER_DEVICE_NOTE).toContain('static address')
  })

  it('also leaves out the device\'s own topic prefix, access-point name and channel names, and keeps the channel ids', () => {
    const typed = {
      mqtt: { enable: true, id: 'shellyplus1-AABBCC', topic_prefix: 'shellyplus1-AABBCC' },
      network: { wifi: { ap: { ssid: 'shellyplus1-AABBCC', enable: true } } },
      relay: {
        relays: [
          { id: 0, name: 'Kitchen', default_state: 'off' },
          { id: 1, name: 'Hall', default_state: 'on' },
        ],
      },
      input: { inputs: [{ id: 0, name: 'Wall switch', type: 'switch' }] },
    }
    const wide = {
      type: 'object',
      properties: {
        mqtt: { type: 'object', properties: { enable: { type: 'boolean' }, id: { type: 'string' }, topic_prefix: { type: 'string' } } },
        network: {
          type: 'object',
          properties: {
            wifi: { type: 'object', properties: { ap: { type: 'object', properties: { ssid: { type: 'string' }, enable: { type: 'boolean' } } } } },
          },
        },
        relay: {
          type: 'object',
          properties: {
            relays: {
              type: 'array',
              items: { type: 'object', properties: { id: { type: 'integer' }, name: { type: 'string' }, default_state: { type: 'string' } } },
            },
          },
        },
        input: {
          type: 'object',
          properties: {
            inputs: {
              type: 'array',
              items: { type: 'object', properties: { id: { type: 'integer' }, name: { type: 'string' }, type: { type: 'string' } } },
            },
          },
        },
      },
    } as unknown as ConfigSchema

    const { config, leftOut } = buildTemplateBody(typed, wide, ['mqtt', 'network', 'relay', 'input'])

    expect(config.mqtt).toEqual({ enable: true })
    expect(config.network).toEqual({ wifi: { ap: { enable: true } } })
    expect(config.relay.relays).toEqual([
      { id: 0, default_state: 'off' },
      { id: 1, default_state: 'on' },
    ])
    expect(config.input.inputs).toEqual([{ id: 0, type: 'switch' }])
    expect(leftOut).toEqual(
      expect.arrayContaining(['mqtt.topic_prefix', 'network.wifi.ap.ssid', 'relay.relays.*.name', 'input.inputs.*.name']),
    )
  })

  it('leaves out the device\'s coordinates, in both places a device keeps them, and keeps the time zone', () => {
    const typed = {
      location: { tz: 'Europe/Brussels', lat: 51.05, lng: 3.72 },
      system: { location: { tz: 'Europe/Brussels', lat: 51.05, lng: 3.72 } },
    }
    const place = {
      type: 'object',
      properties: {
        tz: { type: 'string' },
        lat: { type: 'number' },
        lng: { type: 'number' },
      },
    }
    const withLocation = {
      type: 'object',
      properties: {
        location: place,
        system: { type: 'object', properties: { location: place } },
      },
    } as unknown as ConfigSchema

    const { config, leftOut } = buildTemplateBody(typed, withLocation, ['location', 'system'])

    expect(config.location).toEqual({ tz: 'Europe/Brussels' })
    expect(config.system).toEqual({ location: { tz: 'Europe/Brussels' } })
    expect(JSON.stringify(config)).not.toContain('51.05')
    expect(leftOut).toEqual(
      expect.arrayContaining(['location.lat', 'location.lng', 'system.location.lat', 'system.location.lng']),
    )
    expect(PER_DEVICE_NOTE).toContain('coordinates')
  })

  it('also leaves out the Gen1 access-point name, the Gen2 coordinate pair and the schedule coordinates', () => {
    const typed = {
      wifi: { enable: true, ap: { enable: true, ssid: 'shelly1-AABBCC' } },
      system: { device: { eco_mode: true, lat_lon: [51.05, 3.72] } },
      schedule: { enabled: true, latitude: 51.05, longitude: 3.72, timezone: 'Europe/Brussels' },
    }
    const wide = {
      type: 'object',
      properties: {
        wifi: {
          type: 'object',
          properties: {
            enable: { type: 'boolean' },
            ap: { type: 'object', properties: { enable: { type: 'boolean' }, ssid: { type: 'string' } } },
          },
        },
        system: {
          type: 'object',
          properties: {
            device: {
              type: 'object',
              properties: { eco_mode: { type: 'boolean' }, lat_lon: { type: 'array', items: { type: 'number' } } },
            },
          },
        },
        schedule: {
          type: 'object',
          properties: {
            enabled: { type: 'boolean' },
            latitude: { type: 'number' },
            longitude: { type: 'number' },
            timezone: { type: 'string' },
          },
        },
      },
    } as unknown as ConfigSchema

    const { config, leftOut } = buildTemplateBody(typed, wide, ['wifi', 'system', 'schedule'])

    expect(config.wifi).toEqual({ enable: true, ap: { enable: true } })
    expect(config.system).toEqual({ device: { eco_mode: true } })
    expect(config.schedule).toEqual({ enabled: true, timezone: 'Europe/Brussels' })
    expect(leftOut).toEqual(
      expect.arrayContaining(['wifi.ap.ssid', 'system.device.lat_lon', 'schedule.latitude', 'schedule.longitude']),
    )
  })

  it('leaves out the auth realm, which is the device\'s own id', () => {
    const typed = { auth: { enable: true, user: 'admin', realm: 'shellyplus1-aabbccddeeff' } }
    const withRealm = {
      type: 'object',
      properties: {
        auth: {
          type: 'object',
          properties: { enable: { type: 'boolean' }, user: { type: 'string' }, realm: { type: 'string' } },
        },
      },
    } as unknown as ConfigSchema

    const { config, leftOut } = buildTemplateBody(typed, withRealm, ['auth'])

    expect(config.auth).toEqual({ enable: true, user: 'admin' })
    expect(leftOut).toContain('auth.realm')
  })

  it('leaves out the access-point name of a second-generation import, and no part of its raw part reaches the body', () => {
    // The server reads a Gen2 import into wifi.ap.ssid, and keeps what it has no typed home for, secrets
    // masked, in raw. The device schema names no raw section, so a ticked raw adds nothing.
    const typed = {
      wifi: { enable: true, ssid: 'Home', ap: { enable: true, ssid: 'ShellyPlus1PM-AABBCC' } },
      raw: { wifi: { sta: { pass: MASK } }, modbus: { pass: MASK } },
    }
    const gen2 = {
      type: 'object',
      properties: {
        wifi: {
          type: 'object',
          properties: {
            enable: { type: 'boolean' },
            ssid: { type: 'string' },
            ap: { type: 'object', properties: { enable: { type: 'boolean' }, ssid: { type: 'string' } } },
          },
        },
      },
    } as unknown as ConfigSchema

    const { config, leftOut } = buildTemplateBody(typed, gen2, ['wifi', 'raw'])

    expect(config).toEqual({ wifi: { enable: true, ssid: 'Home', ap: { enable: true } } })
    expect(leftOut).toContain('wifi.ap.ssid')
    expect(JSON.stringify(config)).not.toContain(MASK)
    expect(JSON.stringify(config)).not.toContain('ShellyPlus1PM')
  })

  it('drops a secret slot whatever its value, an empty one included: an empty password would clear the target\'s', () => {
    const typed = {
      mqtt: { enable: true, pass: '' },
      auth: { user: 'admin', pass: '' },
      wifi: { ssid: 'Home', password: '', ap: { enable: true, pass: '', key: '' } },
      network: { wifi: { sta: { ssid: 'Home', pass: '' }, ap: { pass: '' } } },
    }
    const wide = {
      type: 'object',
      properties: {
        mqtt: { type: 'object', properties: { enable: { type: 'boolean' }, pass: { type: 'string' } } },
        auth: { type: 'object', properties: { user: { type: 'string' }, pass: { type: 'string' } } },
        wifi: {
          type: 'object',
          properties: {
            ssid: { type: 'string' },
            password: { type: 'string' },
            ap: { type: 'object', properties: { enable: { type: 'boolean' }, pass: { type: 'string' }, key: { type: 'string' } } },
          },
        },
        network: {
          type: 'object',
          properties: {
            wifi: {
              type: 'object',
              properties: {
                sta: { type: 'object', properties: { ssid: { type: 'string' }, pass: { type: 'string' } } },
                ap: { type: 'object', properties: { pass: { type: 'string' } } },
              },
            },
          },
        },
      },
    } as unknown as ConfigSchema

    const { config, omittedSecrets } = buildTemplateBody(typed, wide, ['mqtt', 'auth', 'wifi', 'network'])

    expect(config.mqtt).toEqual({ enable: true })
    expect(config.auth).toEqual({ user: 'admin' })
    expect(config.wifi).toEqual({ ssid: 'Home', ap: { enable: true } })
    expect(config.network).toEqual({ wifi: { sta: { ssid: 'Home' } } })
    expect(omittedSecrets).toEqual(
      expect.arrayContaining([
        'mqtt.pass',
        'auth.pass',
        'wifi.password',
        'wifi.ap.pass',
        'wifi.ap.key',
        'network.wifi.sta.pass',
        'network.wifi.ap.pass',
      ]),
    )
  })

  it('does not change the import it was given', () => {
    const typed = typedImport()
    const before = JSON.stringify(typed)

    buildTemplateBody(typed, schema, Object.keys(schema.properties))

    expect(JSON.stringify(typed)).toBe(before)
  })
})
