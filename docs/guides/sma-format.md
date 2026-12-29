# Shelly Management Archive (SMA) 2026.1

SMA is Shelly Manager's deterministic, integrity-protected exchange format.
`format_version: "2026.1"` is the only supported wire version. There is no
legacy-version migration or compatibility mode.

Generated `.sma` files are gzip-compressed JSON. Imports magic-detect gzip and
also accept raw JSON as a transport representation. In both cases the
normalized JSON is limited to 100 MiB. The HTTP API has its own 10 MiB request
limit, and the browser preview rejects source data over 7 MiB before base64
encoding.

## Root document

The root is closed and requires all of these non-null members:

```json
{
  "format_version": "2026.1",
  "metadata": {},
  "devices": [],
  "templates": [],
  "discovered_devices": [],
  "network_settings": {
    "wifi_networks": [],
    "ntp_servers": []
  },
  "plugin_configurations": [],
  "system_settings": {
    "log_level": "info",
    "api_settings": {},
    "database_settings": {}
  }
}
```

An archive must contain at least one device, template, or discovered device
after filters are applied. Discovered-only archives are valid. Required nil
slices and maps are generated as `[]` and `{}`; a `null` required collection is
invalid. Optional objects are omitted rather than serialized as `null`.

Every modeled object is closed. The only open maps are device `settings`,
device-configuration `config`, template `config` and `variables`,
plugin-configuration `config`, and system `api_settings` and
`database_settings`.

## Metadata and integrity

`metadata` contains:

- a lowercase UUID `export_id`;
- a canonical UTC `created_at`;
- non-empty `created_by`;
- `export_type`, either `manual` or `api`;
- required `system_info` and `integrity` objects.

API exports use `created_by: "api"` and `export_type: "api"`. Internal exports
default to `shelly-manager` and `manual`; browser generation defaults to
`shelly-manager-ui`. Authentication headers and keys never become archive
provenance.

System database providers are normalized to `sqlite`, `postgresql`, or
`mysql`; unknown providers are rejected. `total_size_bytes` and
`compression_ratio` are currently exactly zero.

Integrity is mandatory:

- `checksum` is `sha256:` plus 64 lowercase hexadecimal characters;
- `record_count` equals devices + templates + discovered devices;
- `file_count` is exactly `1`.

The checksum is SHA-256 of RFC 8785 canonical JSON with `checksum` temporarily
set to the empty string. It never covers gzip bytes. Numeric input must be
finite and interoperable as JavaScript binary64; integer-valued numbers must be
within the JavaScript safe-integer range.

## Time and structure rules

Timestamps are real UTC calendar instants matching
`YYYY-MM-DDTHH:mm:ss[.1-9 digits]Z`. Canonical strings are retained exactly.
Go values are normalized with UTC `RFC3339Nano`; JavaScript `Date` values use
`toISOString()`.

Import uses strict JSON parsing: valid UTF-8, no duplicate object names, no lone
surrogates, valid JSON number syntax, one root value, and maximum container
depth 64. Unknown fields are rejected.

Devices, templates, discovered devices, Wi-Fi entries, MQTT configuration,
plugin configuration, and system settings follow the fields exposed by the
`2026.1` schema. IDs, generations, priorities, and configuration references are
non-negative safe integers. Signal is a signed safe integer. MQTT port is
1–65535 and QoS is 0–2.

## Device configurations

Stored standalone device configurations are joined into their device before
preview and generation. Duplicate devices, duplicate or orphan
configurations, nested device-ID mismatches, and conflicting nested/standalone
copies are operational data failures. Equivalent nil and empty `config` maps
both normalize to `{}` and do not conflict. Configurations are not a top-level
archive field and are not counted separately.

The `sync_status` of a configuration is import and restore state: `synced`
when the stored configuration matched the device when it was written (an
import from it, or an apply to it), `pending` when it waits to go there. It is
never drift. A scheduled drift run stores what it reads
as an import does, and no drift check stores a drift state, so an archive says nothing about drift. A row written before
ginsys/shelly-manager#606 can still carry `drift` or `error`, and the engine
exports it as it is; neither value means drift now. The parser accepts any
string and reads no meaning from it.

## Generation and import

Generation materializes one validated generic tree, computes its integrity
value, serializes it, and always writes gzip. File exports use a same-directory
temporary file, close gzip successfully, sync and close the file, then rename
atomically. A failure removes the temporary file and never publishes a partial
destination.

SMA creation accepts `output_path`, `compression_level`,
`include_discovered`, and `exclude_sensitive` as plugin configuration. The
two boolean fields must be booleans and both default to `true` when omitted, so
server-side exports include discovered devices and redact sensitive keys even
when a caller does not materialize schema defaults. The
required network, plugin-configuration, and system sections currently use
their documented empty defaults; no inclusion toggles are advertised for data
sources that the engine does not yet provide.

Import normalizes raw/gzip input, completes strict lexical and depth checks,
validates the closed schema and counts, then verifies the RFC 8785 checksum.
Dry-run and validate-only imports return a preview and write nothing.

A real import restores devices, templates and discovered devices in one
database transaction: either every record is written or none is, and a failure
returns an error that says no changes were made. Records are matched like this:

- A device is matched by MAC address, however the archive writes it (colons,
  dashes, dots or none). Its stored desired configuration travels
  with it. A restored configuration is marked not applied, because it has not
  reached the device.
- A template is matched by name.
- A discovered device is matched by MAC address and agent ID. It is listed for
  24 hours after the import.

A template row carries its `scope` (`global`, `group` or `device_type`) next to
its `device_type`. The key is optional, and an export always writes it. A new
template is created with the archived scope. An archive without `scope` (one
written before the key existed) gets the scope an import always gave: `global`
when the device type is empty or `all`, otherwise `device_type`. A `group`
template has no group reference of its own, because devices join a group
through their tags, so the archive restores its scope and device type and no
group membership. A reader that knows only the older key list refuses an
archive that has `scope`.

A record that already exists is left unchanged and counted in
`records_skipped`. With `force_overwrite` it is replaced instead, with two
exceptions. A template keeps its stored scope, whatever the archive carries.
If the archived device type cannot satisfy that scope (a `device_type`
template archived with no device type), the import fails and writes nothing. A device whose archive entry has no configuration keeps the
configuration it has now. Devices that swapped IP addresses since the export
are restored: the import frees the address of every device it overwrites before
it writes the archived addresses. An archived address that another device still
holds, one outside the archive or one whose entry has no address, fails the
import and writes nothing (see "Device addresses" below). When `force_overwrite`
replaces a template, every device that uses it gets its desired configuration
recomputed from the new template, and where that changes it the device is marked
pending, as saving the template does. Its stored configuration row follows the same value. A device the archive restored with its own desired configuration keeps
exactly that configuration. If any recompute fails, the import fails and writes
nothing. The result lists every change and a warning for anything that was not
done.

A restored configuration is also kept as the device's own settings, so that a
template the device has or gets does not replace it: the device's own settings
win. A value that a template of the device already gives is not made its own and
follows that template; a list, such as the relay channels, is compared as a
whole. Where the imported settings hold a password, it and the settings that say
where it is sent (such as the MQTT server, port and user, or the name of a Wi-Fi
network) are kept or given back together: where one of them differs from the
templates, all of them are made the device's own. A plain `false`, `0` or `""`
counts as not set in some
settings, so there a template's value wins over it. A setting that a template has
and the archive does not is absent right after the import, and the next time the
saved settings are computed (a template is saved or assigned, or the device's own
settings are saved) the template's value is back. A forced import whose
configuration is `{}` empties the own settings. A configuration that this version
cannot read whole, with a name it does not know or a value of the wrong type, is
restored but not made own settings: the next computation uses only the templates
and the own settings the device had before. A stored reading, which an export
holds for a device without saved settings, is such a configuration.

### Device addresses

A real import stores a new or changed device address only when the device routes
would accept it: an IPv4 address, a host name or a bracketed IPv6 address, each
with an optional `:port`. An address that is already stored and that the archive
does not change is not checked. An empty address is the one exception to this
rule: it means that no address is known, and the import creates a new device
with it, which the device routes would refuse. Only one device can have a given
address. Several can have none. With `force_overwrite`, an entry with an
empty address keeps the stored one. A record that is skipped is not checked. One
refused device fails the whole import and writes nothing. The error names the device by
its MAC address and never repeats the address. Preview and validate-only imports
do not check addresses.

If an archive holds a bad address of a device that is no longer in the database:

1. Add the device with `POST /api/v1/devices`. Use the MAC address exactly as the
   error prints it, an address that no other device has, in the database or in
   the archive, and no `settings`. The server asks that address for the device
   generation and stores 1 when nothing answers.
2. Import the archive again without `force_overwrite`. The device you added is
   skipped, so it keeps none of its archived settings and configuration. Every
   other record that exists already is skipped too.

The error names one device at a time, so repeat step 1 for each. While the
archive holds such an address, a `force_overwrite` import of it stays refused.

The error can also say that another device already uses the address, or has none
either. What to do depends on the archive:

- One entry of the archive has that address, so a stored device holds it. Give
  that device a different address (`PUT /api/v1/devices/{id}`) and import again.
- Two or more entries have that address. Import without `force_overwrite`. If
  the error stays and the device it names as the holder is in the database,
  change the address of that device with `PUT`. If it is not, add the first
  device the error names, as in step 1. Then import again without
  `force_overwrite`, and repeat this while the error stays.

### Redacted values, and what is not restored

An export redacts sensitive values by default and writes `[REDACTED]` in their
place. The import never stores that text. A replaced record keeps the value it
has now, found where the export found it: the device's desired configuration,
or the older stored configuration row when that is empty. Inside a list, the
value at the same position is kept, so a list reordered since the export can
pair the wrong values. A bare `[REDACTED]` list entry with no stored text value
at its position is removed from the list. A new record is written without the key. The result
warns with the number of redacted values.

An archive's device record holds no description and no host name: a replaced record keeps its own, and a new record
starts without them. A stored reading in the archive can hold the host name that the device answered.

The import does not restore the network settings, plugin configurations or
system settings of the archive, and `backup_before` is not supported. Both
produce a warning, so a partial restore is never reported as a complete one.

## API example

```json
{
  "plugin_name": "sma",
  "format": "sma",
  "source": {
    "type": "data",
    "data": "<base64 encoded .sma or JSON bytes>"
  },
  "config": {},
  "options": {
    "dry_run": true,
    "validate_only": true
  }
}
```

Validation and preview refuse the archives that an apply refuses for an empty or
blank identity: a device or discovered device without a MAC address, or a template
without a name. They also refuse a template whose `scope` is not `global`,
`group` or `device_type`, or is `device_type` with no device type.

Send this body to `POST /api/v1/import/preview`. The browser exposes data-based
import preview only for a registered plugin named `sma` that advertises the
`sma` format.
