# Devices and templates as a file

The devices file holds all devices with their settings, and all templates, in one JSON or YAML
file. It is readable text, unlike a database backup. To put data back after a loss, use a
[database backup](export-import-system.md#restoring-a-backup-sqlite).

## On the page

**Backup Management** in the web UI has the part **Devices and templates as a file**.

- **Download file** saves the file, in YAML or JSON. **Include passwords** is off until you tick it.
- **Choose a file to import** checks the file at once and writes nothing. The page shows the new
  records, those that are here and differ, each with a **Replace** box, the devices whose waiting
  Send would end, and the places that still need a password.
- **Import** writes what its label names. Afterwards the page names the devices to press Send again
  for.

The page sends the file only as UTF-8 text. After a mistake, or after an import with no answer,
choose the file again. Also choose it again after a backup was put back on this page.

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
device, every value under a password, key, secret or token name, and each action address. An object
under a secret name is one `[REDACTED]`, because its own names can be secrets.

A password or address that the server has lost, or that is still encrypted, is `[REDACTED]` also
with `include_passwords`: a value belongs there and is not in the file.

A login in front of an address is `[REDACTED]`, such as `[REDACTED]@192.0.2.5`. A text with an `@`
that is no plain address is left out whole, because the part before the `@` can be a password.

A secret in the query of an address stays in the file: `http://192.0.2.5/hook?token=abc123` is
written as it is. Look for such addresses before you give the file to somebody.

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

## Import a file

Check the file first. `check` answers what an import would do and writes nothing:

```bash
jq -n --rawfile file devices.yaml '{file: $file}' |
  curl -X POST http://localhost:8080/api/v1/devices-file/check \
    -H "Authorization: Bearer <admin key>" \
    -H "Content-Type: application/json" -d @-
```

`/api/v1/devices-file/import` takes the same body and writes the file, all of it or nothing.
Nothing is sent to a device: changed settings wait until you send them. Where a device waits for
its wake with **Send when it wakes** and the import changes its settings, the import ends that send;
the device is still read when it wakes. Press Send again for the devices that `send_again` names.

- A device is found by its MAC address, or without one by its address. A template is found by its
  name.
- New devices and templates are added. One that is here and differs stays as it is, unless the
  body names it: `replace_devices` takes MAC addresses (or addresses), `replace_templates` takes
  names. A name there that fits two records of the file, or none, stops the import.
- A replaced record holds what the file holds: a field or a password that is not in the file is
  empty afterwards. An address or a generation that is not in the file stays.
- The host name of a device that is here stays. The scope of a template cannot change.
- A device with a login needs a `generation`, in the file or saved here.
- In a record that the import writes, settings that the pages refuse to save stop the import; a
  device without a `model` is checked against its `type`. So do the saved settings of a device that
  the import changes or that follows a replaced template, where the server cannot read them.

Import while nobody else saves: what another person saves at the same moment, on a second server of
the same database, can be missed.

The answer lists the new records (`new_devices`, `new_templates`), the different ones with their
fields and the passwords that go away (`different`), how many are equal (`same_devices`,
`same_templates`), the devices that follow a replaced template (`followers`), the devices whose
waiting send ended (`send_again`) and the places that still need a password (`need_password`).
`unreadable_templates` names templates saved here whose settings cannot be read: the devices that
use them do not get those settings. In `new_devices`, `followers`, `send_again` and
`need_password` a device is its name, then its MAC address or address in brackets, such as
`Kitchen plug (AABBCC000001)`; without a name of its own, the address alone. A follower that has
no MAC address and no address has `device` and its number in that place.

`[REDACTED]` is reserved for this: in a file it never stands for itself. It keeps the password that
is saved here. Where none is saved, the place stays empty and
`need_password` names it. Two kinds of place ask that the rest matches what is saved:

- A login in front of an address comes back only where the rest of the address is the same.
- A password in an entry of a list comes back where one saved entry reads the same without
  passwords. A variable is also found by its name. An action also comes back where the action at
  the same place reads the same and there are as many actions.

A list of addresses with one that cannot be filled is left out whole.

A saved password also stays behind where the server, user name or network name beside it reads
differently in the file, and also the port, the certificate (`ssl_ca`) or the server name check
(`enable_sni`) of a server; `need_password` says which of them changed. The `default_value` of a
variable also stays behind where the name of the variable changes; in a list of variables, an entry
under a new name keeps no password. Only the fields beside it count. A server that stands in a
template and its password on a device are not compared, so check such passwords after you change
the server of a template. The same holds the other way round: a
device with a server of its own takes the password of its template where it has none, so look at
such devices before you press Send.

A device whose login is enabled and has no password here is asked with the setup login of the
server's configuration (`provisioning`), where one is set; a login that works is saved for the
device.

The file is JSON or YAML, at most 10 MB with the request around it. YAML anchors and aliases are
not read. A file with a mistake changes nothing; the answer names the place, such as
`device AABBCC000001, field generation`.

## What the file leaves out

- Schedules, checks, their results, notifications, history, provisioning agents and discovered
  devices.
- What Shelly Manager reads from a device: its firmware, its status and when it was last seen.
- Whether settings wait to be sent to a device.
- The computed settings of a device that has templates or settings of its own: the file holds
  those, so a stored result that differs from them is not in it.
- The tags of a device, and which template is the base template.

If a stored record cannot be read, no file is made and the answer names the device or template.
