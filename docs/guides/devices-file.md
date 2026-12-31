# Devices and templates as a file

The devices file holds all devices with their settings, and all templates, in one JSON or YAML
file. It is readable text, unlike a database backup. To put data back after a loss, use a
[database backup](export-import-system.md#restoring-a-backup-sqlite).

## Download the file

```bash
curl -X POST http://localhost:8080/api/v1/devices-file \
  -H "Authorization: Bearer <admin key>" \
  -H "Content-Type: application/json" \
  -d '{"format": "yaml", "include_passwords": false}' \
  -o devices.yaml
```

`format` is `yaml` or `json`; both hold the same. The server makes the file for this answer and
keeps no copy of it.

## Passwords

Without `include_passwords`, every saved password is written as `[REDACTED]`: the login of a
device, every value under a password, key, secret or token name, each action address, and the login
in front of an address, such as `[REDACTED]@192.0.2.5`: under `server`, in a URL, and in a template
variable. In a URL a login without a password goes too, because it can be a token. An object under a
secret name is one `[REDACTED]`, because its own names can be secrets.

Where a text cannot be told from a login, it is left out. A template variable such as
`lab:west/upstairs@home` reads `[REDACTED]@home`, and `http://broker:8443/a@example.com` reads
`http://[REDACTED]@example.com`, because the part before the `@` can be a password.

With `"include_passwords": true`, the passwords are readable in the file. Keep it as you keep a
password.

With `security.admin_auth: none` the server asks for no key, so anybody who reaches it can download
the file, passwords included.

## What the file holds

```yaml
format: shelly-manager-devices
version: 1
devices:
  - mac: AABBCC000001
    name: Kitchen plug
    description: Behind the kettle
    address: 192.0.2.21
    hostname: shellyplug-s-000001
    type: Smart Plug
    model: SHPLG-S
    generation: 1
    login:
      enabled: true
      user: admin
      password: '[REDACTED]'
    templates:
      - Home network
      - Plugs
    settings:
      mqtt:
        id: kitchen-plug
templates:
  - name: Home network
    description: Wi-Fi and MQTT at home
    scope: global
    settings:
      mqtt:
        enable: true
        pass: '[REDACTED]'
        server: 192.0.2.5
        user: home
      wifi:
        enable: true
        password: '[REDACTED]'
        ssid: ExampleNet
  - name: Plugs
    scope: device_type
    device_type: SHPLG-S
    generation: 1
    settings:
      mqtt:
        keep_alive: 60
```

- A device names its templates, in the order they apply.
- `settings` of a device: what it sets itself, on top of its templates. For a device with no
  template and nothing set of its own, it holds all saved settings of the device.
- `hostname` is the host name of the last reading of the device.
- An empty field of a device or a template is left out. Inside `settings` and `variables`, empty
  values stay as they are.

## What the file leaves out

- Schedules, checks, their results, notifications, history, provisioning agents and discovered
  devices.
- What Shelly Manager reads from a device: its firmware, its status and when it was last seen.
- Whether settings wait to be sent to a device.
- The computed settings of a device that has templates or settings of its own: the file holds
  those, so a stored result that differs from them is not in it.
- The tags of a device, and which template is the base template.

If a stored record cannot be read, no file is made and the answer names the device or template.
