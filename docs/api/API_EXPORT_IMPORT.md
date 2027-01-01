# Backup and devices file API

This document describes the backup, restore and devices file endpoints, request/response schemas and examples. All responses use the standardized wrapper:

```
{
  "success": true|false,
  "data": { ... },
  "error": { "code": "...", "message": "...", "details": ... },
  "meta": { ... },
  "timestamp": "RFC3339",
  "request_id": "..."
}
```

## Devices file

`POST /api/v1/devices-file` (admin key) with `{"format": "yaml", "include_passwords": false}`
answers with all devices and templates as one file, not wrapped in the response envelope. `format`
is `yaml` or `json`; another one answers `400`. The answer is an attachment with
`Cache-Control: no-store`, and nothing is stored on the server: no history record, no content and
no file. A stored record that cannot be read answers `500` and names the device or template. See
[the devices file](../guides/devices-file.md) for what it holds.

`POST /api/v1/devices-file/check` and `POST /api/v1/devices-file/import` (admin key) take
`{"file": "<the text of the file>", "replace_devices": [], "replace_templates": []}` and answer
with what the import does: `new_devices`, `new_templates`, `different`, `same_devices`,
`same_templates`, `followers`, `send_again`, `need_password` and `unreadable_templates`. `check` writes nothing. A file that cannot be
imported answers `400` with the place of the mistake, and another field in the body answers `400`.
See [import a file](../guides/devices-file.md#import-a-file).

## Backups

- Make a backup: `POST /api/v1/export/backup`. `format` can be left out, and `sqlite` is used then. With PostgreSQL or MySQL the server copies the database into a SQLite file, keeps it in the database and ignores `output_path`. That copy holds all data except the stored export files and their entries in the export history.
- Make a backup without passwords: add `"include_passwords": false` beside `format`. Left out, the
  file holds them. A `config` that holds this name is refused with 400. See
  [without passwords](#without-passwords).
- List: `GET /api/v1/export/backups` (`page`, `page_size`). `without_passwords` is `true` for a file
  that holds none; a file that is gone or cannot be read says `false`.
- Details: `GET /api/v1/export/backup/{id}`. The answer comes from the history record, so every
  server on the database gives the same one: it has no `checksum`, `warnings` or `metadata` (those
  are in the answer to the backup only), only the first error, and the time the record was saved as
  `created_at`. An id with no record answers `404`.
- Download: `GET /api/v1/export/backup/{id}/download` (see Stored exports)
- Delete: `DELETE /api/v1/export/backup/{id}` removes the record and the stored content and answers
  `204`. It also removes the file if this server has it inside the export directory; a directory is
  left. A file that cannot be removed answers `500` and keeps the record. An unknown id answers
  `404`.

### Without passwords

The server copies the database into a private SQLite file, on SQLite too, takes the passwords out of
that copy and makes the backup from it. The database stays as it is.

- Left out: the passwords, keys and tokens of devices, templates, Wi-Fi networks, brokers and
  notification channels, also in the history of changes. Texts with an `@`, such as e-mail
  addresses, are left out too.
- Also left out, as from the copy of a PostgreSQL or MySQL database: what is stored inside the
  database as an export file, with its history entry. With SQLite that is only what an earlier
  version stored there; the list of made and uploaded backups stays.
- Kept: the hashes by which the server knows its agents' tokens and the keys of the live connection,
  an agent's public key, and short-lived claims of the setup of new devices. None is a password.
- A password typed into free text, or into the path or query of an address, stays.
- A restore keeps the passwords saved where it restores, and names in `need_password` what stays
  without one, see [a backup without passwords](../guides/export-import-system.md#a-backup-without-passwords).
  Restore such a file only with this version or a newer one.

### Stored exports

With PostgreSQL or MySQL a backup is kept in the database, so every server on the database can serve
and delete it. With SQLite it is a file on the server.

- One stored file may be up to 32 MiB (33554432 bytes).
- MySQL and MariaDB refuse a statement above `max_allowed_packet`. Its default is 64 MiB on MySQL 8,
  16 MiB on MariaDB and 4 MiB on MySQL 5.7. Raise it to at least 34 MiB where it is lower, or a
  backup above it fails.
- After each stored backup the server removes stored exports that are older than 30 days or beyond
  the newest 50: the record and the content, never a file. Records without stored content stay.

Earlier versions also made JSON, YAML, OPNsense firewall alias, GitOps and SMA exports. The server
lists none of them and makes no new one. One whose id you have is still served by the download route
above and removed by the delete route: from the database if its content is stored there, else from its
file on the server that made it (a former GitOps export only from the database). Deleting removes no
file of a former GitOps or SMA export. Such a file holds what the export wrote, saved secrets included
if it was made with `"exclude_sensitive": false`.

A `backup` snapshot holds every secret unless it was made without passwords, so protect that file as
you protect the database.
The only device write is the apply, `POST /api/v1/devices/{id}/config/new/apply`, which sends the
desired configuration.

### Result of a backup

`duration` is a number of nanoseconds.

```
{
  "success": true,
  "data": {
    "export_id": "...",
    "plugin_name": "backup",
    "format": "sqlite",
    "output_path": "/abs/path/file.sqlite.gz",
    "record_count": 100,
    "file_size": 4096,
    "checksum": "sha256:...",
    "duration": 123000000,
    "warnings": []
  },
  "timestamp": "..."
}
```

## Restore

- Check a stored backup: `POST /api/v1/import/restore-preview` with `{"backup_id": "<export id>"}`.
  With PostgreSQL or MySQL it opens the copy that the database keeps and compares it, see below.
  With SQLite it works on a file. It takes no path: the file is the one the export history records for that id, and it must
  be a regular file named like a backup inside the export directory. The answer says whether
  the file is present and can be opened, with its size and record count. It checks nothing
  of the contents of a file with passwords, except with the key table: then it unpacks and opens the file
  and reads which key it has; the restore can still refuse it. It restores nothing. A file without passwords it opens as
  a restore does: it answers `need_password`, or `valid: false` with the reason. An empty file, or one the server cannot open,
  answers `200` with `valid: false` and a general message in `errors` (never a path). An
  unknown id, or an id of another plugin, answers `404`; a failed export, or a file that is
  missing, outside the export directory or not a regular backup file, answers `422`; a body
  with any other field answers `400`.
- Restore a stored SQLite backup: `POST /api/v1/import/restore` with
  `{"backup_id": "<export id>", "dry_run": false}`. Like the check above it takes no path, and
  `dry_run` is read from this body field only. The server unpacks a `.sqlite.gz` or `.sqlite.zip`
  backup into a staging directory beside the database, checks the SQLite header, runs
  `PRAGMA integrity_check` and looks for the `devices` table (for the keys see below), then answers `202` "applies at the
  next start". It never replaces the live database while the server runs; the operator restarts
  the server (in Kubernetes, restart the pod). A dry run runs the same checks, stages nothing
  and answers `200`. Both answers hold `need_password`, one line per device, template or channel
  that stays without a password. A backup that fails a check, or that needs more free space than the
  database's directory has (or, to rewrite its passwords, the server's temporary directory), answers
  `422` with the reason (never a path); a body with any other field answers `400`. Staging a second
  backup replaces the first.
  `GET /api/v1/import/restore` answers `{pending, last_result}`: the staged backup, and what
  the last start did with one (`applied`, or `failed` with the reason). `DELETE
  /api/v1/import/restore` cancels a staged restore (`204`, or `404` when none is staged).
- Passwords and keys. This counts only on a database with the key table; on any other, a backup is
  restored as it is. Restored passwords are under the key of this server:
  - a readable backup is encrypted, and one of this server's key is taken as it is;
  - the upload and the preview answer `other_key`, the id of the backup's key, where it is another;
  - such a backup needs `"old_key"` in the restore request, the other server's key as it was set
    there, or `"without_passwords": true`, which marks what was encrypted as lost. The old key is
    used in memory only: it is not stored and not logged;
  - the answer is `422` with the reason for a wrong or missing old key, for a server without a key,
    and for a readable or other-key backup from a newer version. Nothing is changed then.
- Restore with PostgreSQL or MySQL: the same `POST` puts the stored backup back at once, while the
  server runs. It first keeps a new backup of what is there, then replaces every table in one
  transaction, except the export history with its stored files, the setup of new devices with what
  its scans found, the keys that open the live connection, and the server's own records, and answers `200` with `backup_id`, `applies`
  "now", the new backup's name as `kept_as` and `need_password`. With `dry_run` it changes nothing and answers
  `need_password`. It refuses with a sentence in the error: a file that is damaged or from a newer version (`422`), another server on the database, a server that is not listed there itself, a running setup
  of new devices or one whose devices are still being configured, work that does not end within 10
  seconds, a second restore (`409`), a copy that
  cannot be made (`500`), or a row the database does not take (`422`, and the new backup is removed
  again). Any other error while the tables are replaced answers `500`: it is then not known whether
  the backup was put back, the answer names the new backup, which stays, and `last_result` has
  status `unknown`. Older stored exports are removed only after a restore that succeeded, and that
  cleanup keeps the backup that was put back. The file is opened and checked first. After that,
  while the tables are replaced, other requests answer `503`, `DELETE` on this route included; the
  health checks, the version, `GET` and `POST` on this route and the metrics WebSocket still answer,
  and a second restore answers `409`.
  `GET` answers `applies` "now", `running`, `pending` null and `last_result`; the server that did
  the restore holds `last_result` until it stops. At other times `DELETE` answers `501`. The check above also
  answers `content`: the devices and templates in the file, and how the devices differ from those
  there now. A SQLite database without a file (in memory, or named by a URI) answers `501` on the
  restore routes.
## Error responses

Common error codes include `VALIDATION_FAILED`, `INTERNAL_SERVER_ERROR`, and `NOT_FOUND`. Details are provided in `error.details` when safe.

## Security and RBAC

- Admin-only endpoints: every endpoint on this page requires admin authorization when an admin API key is configured.
- Provide either header `Authorization: Bearer <ADMIN_KEY>` or `X-API-Key: <ADMIN_KEY>`.
- If no admin key is configured, endpoints remain open (development mode). Configure `security.admin_api_key` to enable protection.

## Safe Downloads

- Exports and downloads are confined to one export directory. It is `sync.export_base_dir` if set, else `export.output_directory`, else `./data/exports`. The server creates it at start-up.
- A relative `output_path` is joined under the export directory; empty means the directory itself. An absolute path must already be inside it. A path that leaves it, by `..`, an absolute path elsewhere or a symbolic link, is refused with `400` and a message naming the export directory.
- A download is served only for a file inside the export directory; otherwise the API returns `403 FORBIDDEN`. A file recorded earlier outside it can no longer be downloaded. The one exception is a backup with no export directory configured: it is served from `./data/backups`, where the backup plugin writes it.
- The check is made before the write. The backup then writes through the opened export directory, which refuses any link that leads out of it, and also a link whose target is an absolute path, even one that points inside.

### Backup export (Provider snapshot)

The Backup plugin takes a database snapshot via the active DB provider.

- SQLite behavior:
  - `config.compression = false` → output file `*.sqlite`
  - `config.compression = true`  → output file `*.sqlite.gz`
  - No `.tar.gz` container; single-file outputs only.
  - The snapshot is one consistent copy of every committed write, including writes that are
    still in the `-wal` file (SQLite `VACUUM INTO`).
  - While it runs, the backup needs free space for one full, uncompressed copy of the database in
    a temporary `.backup-*` directory beside the live database file (so on the database's disk,
    not in the backup directory), even when compression is on. The directory is removed
    afterwards. A crash can leave it behind; delete it by hand. The directory is the one of the
    file the DSN names: a `file:` prefix and a `?` query are not part of the path.
  - The database has one connection, so every other query waits until the snapshot is written.
    For a small database that is seconds.
- Backup directory (SQLite only; with PostgreSQL or MySQL the backup is kept in the database): a backup is written only inside one directory. That is the export directory (`sync.export_base_dir`, else `export.output_directory`) when one of them is set, and `./data/backups` (relative to the working directory) when neither is. `config.output_path` is optional; empty means that directory. A relative `output_path` joins under the export directory when one is set, and is relative to the working directory when it is not. An `output_path` that is not inside the backup directory answers `400` with the directory in the reason, and the requested path is not created. The check follows symbolic links before the write: a path whose deepest existing part leads out of the backup directory through a link is refused. The backup directory itself is created if it is missing, before the path is checked, so a refused request can still leave an empty backup directory. The backup file is written through the opened backup directory, which refuses a link swapped in between the check and the write. The result's `output_path` is an absolute path. A backup is downloaded from that same directory, and the restore routes open backups only there. With PostgreSQL or MySQL the server writes the copy to a temporary folder in the export directory before it stores it, so that directory must be writable there too. To keep backups elsewhere, set `sync.export_base_dir`.

Request example (SQLite):

```
POST /api/v1/export/backup
{
  "name": "Pre-maintenance snapshot",
  "description": "DB snapshot before changes",
  "format": "sqlite",
  "config": {
    "output_path": "./data/backups",
    "compression": true
  }
}
```

For all devices and templates in one readable file, see [the devices file](../guides/devices-file.md).
