# Export/Import API

This document describes the Export/Import endpoints, request/response schemas and examples. All responses use the standardized wrapper:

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

## Export

- List plugins: `GET /api/v1/export/plugins`
- Plugin info: `GET /api/v1/export/plugins/{name}`
- Plugin schema: `GET /api/v1/export/plugins/{name}/schema`
- Generic export: `POST /api/v1/export`
- Preview export: `POST /api/v1/export/preview`
- Get result: `GET /api/v1/export/{id}` (and `GET /api/v1/export/backup/{id}`). The answer comes
  from the history record, so every server on the database gives the same one: it has no
  `checksum`, `warnings` or `metadata` (those are in the answer to the export only), only the
  first error, and the time the record was saved as `created_at`. An id with no record answers
  `404`.
- Download: `GET /api/v1/export/{id}/download` (see Stored exports)
- Delete: `DELETE /api/v1/export/backup/{id}` removes the record and the stored content and answers
  `204`, for an export of any plugin. It also removes the export's file if this server has it
  inside the export directory; a directory is left. A file that cannot be removed answers `500` and
  keeps the record. An unknown id answers `404`.
- History: `GET /api/v1/export/history` (pagination: `page`, `page_size`; filters: `plugin`, `success`)
- History item: `GET /api/v1/export/history/{export_id}`
- Statistics: `GET /api/v1/export/statistics`. They count the history records that are there now, so
  an export that was deleted or cleaned up is no longer counted.
- Backup export: `POST /api/v1/export/backup`. `format` can be left out, and `sqlite` is used then. With PostgreSQL or MySQL the server copies the database into a SQLite file, keeps it in the database and ignores `output_path`. That copy holds all data except the stored export files and their entries in the export history.
- Backup download: `GET /api/v1/export/backup/{id}/download`
- GitOps export: `POST /api/v1/export/gitops`. `config.output_path` is a directory below the export directory (see Safe Downloads; default `gitops`; the export directory itself is refused) and must be a new or empty directory, or one an earlier GitOps export wrote. Such a directory holds a `.shelly-manager-gitops` marker file, or the `export-summary.yaml` file that earlier versions wrote, as a regular file; an export replaces every file in it, so files you add there are removed by the next export. A `.git` at the top of the directory is the exception: the export leaves it in place, so you can keep the directory in git (run `git init` after the first export). Any other non-empty directory answers `400` and is left untouched. Group and device type names become one directory name each: lower case, with `/`, `\`, spaces and a few other characters replaced. `config.include_common` and `config.include_templates` default to `true` when left out, in the export and in the preview; send `false` to leave the common file or the templates out. A value that is not a boolean answers `400`.
- GitOps download: `GET /api/v1/export/gitops/{id}/download` answers the zip stored with the export (see Stored exports). For an export without stored content it streams a zip of the export directory on this server (`application/zip`, file name `<directory name>.zip`, files by their relative paths, built as it is sent). It zips only a directory that still holds the `.shelly-manager-gitops` marker file as a regular file, and answers `403` for any other; the marker and a top-level `.git` are left out of the archive, stored or streamed. A symlink inside the tree is skipped, never followed, and a path outside the export base directory answers `403`. Files someone added to the directory after the export are in the archive too. A failure before the first byte answers `500`. A failure after it (a file that vanishes or becomes unreadable, or the request deadline passing mid-transfer) cuts the connection without the end of the stream, so the client sees a failed transfer and never a complete-looking archive.
- GitOps list, result and preview use the generic routes: `GET /api/v1/export/history?plugin=gitops`, `GET /api/v1/export/{id}` and `POST /api/v1/export/preview` with `plugin_name: "gitops"`. The history item's `file_size` is the total size of the exported files.
- GitOps delete: `DELETE /api/v1/export/gitops/{id}` removes the history record and the stored content and answers `204`. It never removes the exported files. An id that is not a GitOps export answers `404`.
- Export scheduling is not available. The former scheduling routes were
  removed because no scheduler executed the stored definitions.

### Stored exports

An export of the SMA, JSON, YAML or GitOps plugin is kept in the database, so every server on the
database can serve and delete it. A file is kept as it is, the GitOps directory as a zip.

- Without `config.output_path`, an SMA, JSON or YAML export leaves no file on the server, and the
  answer has an empty `output_path`. To keep a file there as well, for example to import it later
  by its path, set `output_path`. A GitOps export always writes its directory (default `gitops`).
- One export may be up to 32 MiB (33554432 bytes). Above that, an export that has a file on the
  server (an `output_path`, or the GitOps directory) succeeds, is not stored, and says so in
  `warnings`: only that server can serve it. The web page does not show the warning. An SMA, JSON
  or YAML export without `output_path` answers `400` with the size and the limit.
- Download an export that is not stored from the server that made it. Another server answers with
  whatever is at the recorded path on its own disk.
- MySQL and MariaDB refuse a statement above `max_allowed_packet`. Its default is 64 MiB on MySQL 8,
  16 MiB on MariaDB and 4 MiB on MySQL 5.7. Raise it to at least 34 MiB where it is lower, or an
  export above it fails.
- After each stored export the server removes stored exports that are older than 30 days or beyond
  the newest 50: the record and the content, never a file. Records without stored content stay.
- An export made before the database kept the content, or above the limit, is served from its file,
  and only by the server that has it. A file that is not there answers `404`.
- A backup (the `backup` plugin) is stored in the database only with PostgreSQL or MySQL (see
  Backup export, above). With SQLite it is a file on the server.

A stored export holds what the export wrote, saved secrets included if it was made with
`"exclude_sensitive": false`. It is served on the admin routes only. A SQLite backup, or a backup
of the database itself, made afterwards holds it; the copy made with PostgreSQL or MySQL does not.

### Request schema (Generic Export)

```
POST /api/v1/export
{
  "plugin_name": "backup|gitops|<plugin>",
  "format": "sma|yaml|sqlite|...",   // the backup plugin takes "sqlite" only
  "config": { ... },
  "filters": { ... },
  "output": { "type": "file|webhook", "destination": "/path/to/file" },
  "options": { "dry_run": false, "validate_only": false }
}
```

### Saved secrets in exports

The generic export, its preview and the GitOps export replace every saved
secret with the marker `[REDACTED]`: the values under a secret-named key (a
name that contains `pass`, `pwd`, `psk`, `secret` or `token`, or ends in `key`,
and `pin_code`)
in the device settings, the device configurations, the templates and the
template variables. This holds for the JSON, YAML, GitOps and SMA plugins. A
secret under a key that holds a list or an object is replaced throughout. An
empty value stays empty, except in the SMA export, whose own wider key rule
replaces a matching field whatever it holds. Set `"exclude_sensitive": false`
in `config` to ask for a full export with the secrets in clear.

Only the SMA import reads the marker, as "keep the stored value". The JSON,
YAML and GitOps plugins have no import, so a file they wrote cannot be
restored.

The `backup` plugin is not covered: it writes a database snapshot, which holds
every secret by design, so protect that file as you protect the database. The
manager has no route that writes a stored import/export record to a device: the
only device write is the apply, `POST /api/v1/devices/{id}/config/new/apply`,
which sends the desired configuration.

### Preview export

```
POST /api/v1/export/preview
{
  ... same body as export ...
}

200 OK
{
  "success": true,
  "data": {
    "preview": {
      "success": true,
      "record_count": 123,
      "estimated_size": 45678,
      "warnings": []
    },
    "summary": {
      "record_count": 123,
      "estimated_size": 45678
    }
  },
  "timestamp": "...",
  "request_id": "..."
}
```

### Result structure (Export)

`duration` is a number of nanoseconds, in the import result as well.

```
{
  "success": true,
  "data": {
    "export_id": "exp_...",
    "plugin_name": "...",
    "format": "...",
    "output_path": "/abs/path/file.ext",
    "record_count": 100,
    "file_size": 4096,
    "checksum": "sha256:...",
    "duration": 123000000,
    "warnings": []
  },
  "timestamp": "..."
}
```

### Query parameters (history)

- `page` (int): 1-based page. Invalid or `<=0` defaults to `1`. Non-integer values default to `1`.
- `page_size` (int): page size. Values `>100` default to `20`. `0` or omitted returns a single page with all items for endpoints that support it.
- `plugin` (string): case-sensitive plugin name filter. Unknown names return an empty list.
- `success` (bool): accepts `true/false`, `1/0`, `yes/no` (case-insensitive). Invalid values are treated as no filter (or may be interpreted as false depending on endpoint implementation; see tests for current behavior).

## Import

- Generic import: `POST /api/v1/import`
- Preview import: `POST /api/v1/import/preview`
- Get result: `GET /api/v1/import/{id}`. The answer comes from the history record: it has no
  `changes`, `warnings` or `metadata` (those are in the answer to the import only), only the first
  error, and the time the record was saved as `created_at`. An id with no record answers `404`.
- Check a stored backup: `POST /api/v1/import/restore-preview` with `{"backup_id": "<export id>"}`.
  With PostgreSQL or MySQL it opens the copy that the database keeps and compares it, see below.
  With SQLite it works on a file. It takes no path: the file is the one the export history records for that id, and it must
  be a regular file named like a backup inside the export directory. The answer says whether
  the file is present and can be opened, with its size and record count. It checks nothing
  of the file's contents and restores nothing. An empty file, or one the server cannot open,
  answers `200` with `valid: false` and a general message in `errors` (never a path). An
  unknown id, or an id of another plugin, answers `404`; a failed export, or a file that is
  missing, outside the export directory or not a regular backup file, answers `422`; a body
  with any other field answers `400`.
- Restore a stored SQLite backup: `POST /api/v1/import/restore` with
  `{"backup_id": "<export id>", "dry_run": false}`. Like the check above it takes no path, and
  `dry_run` is read from this body field only. The server unpacks a `.sqlite.gz` or `.sqlite.zip`
  backup into a staging directory beside the database, checks the SQLite header, runs
  `PRAGMA integrity_check` and looks for the `devices` table, then answers `202` "applies at the
  next start". It never replaces the live database while the server runs; the operator restarts
  the server (in Kubernetes, restart the pod). A dry run runs the same checks, stages nothing
  and answers `200`. A backup that fails a check, or that needs more free space than the
  database's directory has, answers `422` with the reason (never a path); a body with any other
  field answers `400`. Staging a second backup replaces the first.
  `GET /api/v1/import/restore` answers `{pending, last_result}`: the staged backup, and what
  the last start did with one (`applied`, or `failed` with the reason). `DELETE
  /api/v1/import/restore` cancels a staged restore (`204`, or `404` when none is staged).
  `POST /api/v1/import` and `/import/preview` refuse every source for the backup plugin with
  `501`.
- Restore with PostgreSQL or MySQL: the same `POST` puts the stored backup back at once, while the
  server runs. It first keeps a new backup of what is there, then replaces every table in one
  transaction, except the export history with its stored files, the setup of new devices with what
  its scans found, the keys that open the live connection, and the server's own records, and answers `200` with `backup_id`, `applies`
  "now" and the new backup's name as `kept_as`. With `dry_run` it only opens the file. It refuses with a sentence in the error: a file that is damaged or from a newer version
  (`422`), another server on the database, a server that is not listed there itself, a running setup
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
- GitOps import: `POST /api/v1/import/gitops`
- GitOps preview: `POST /api/v1/import/gitops/preview`
- An SMA import refuses a device address that it may not store. The rules, and how to restore such
  an archive, are in [Device addresses](../guides/sma-format.md#device-addresses).
- History: `GET /api/v1/import/history` (pagination: `page`, `page_size`; filters: `plugin`, `success`)
- History item: `GET /api/v1/import/history/{import_id}`
- Statistics: `GET /api/v1/import/statistics`

### Request schema (Generic Import)

```
POST /api/v1/import
{
  "plugin_name": "gitops|<plugin>",   // "backup" is refused with 501: see "Check a stored backup"
  "format": "sma|yaml|...",
  "source": { "type": "file|url|data", "path": "/path" },
  "config": { ... },
  "options": {
    "dry_run": false,
    "validate_only": false,
    "force_overwrite": false,
    "backup_before": false
  }
}
```

### Preview import

The API enforces dry run + validate-only for preview routes.

```
POST /api/v1/import/preview
{
  ... same body as import ...
}

200 OK
{
  "success": true,
  "data": {
    "preview": {
      "success": true,
      "import_id": "imp_...",
      "records_imported": 0,
      "records_skipped": 0,
      "changes": [ { "type": "create|update|delete", "resource": "device|config|template", ... } ],
      "warnings": []
    },
    "summary": {
      "will_create": 2,
      "will_update": 3,
      "will_delete": 0
    }
  },
  "timestamp": "..."
}
```

### Result structure (Import)

```
{
  "success": true,
  "data": {
    "success": true,
    "import_id": "imp_...",
    "plugin_name": "...",
    "format": "...",
    "records_imported": 10,
    "records_skipped": 1,
    "duration": 250000000,
    "changes": [ ... ],
    "warnings": []
  }
}
```

### Query parameters (history)

Same semantics as Export history: `page`, `page_size`, `plugin` (case-sensitive), and `success` value parsing.

## Error responses

Common error codes include `VALIDATION_FAILED`, `INTERNAL_SERVER_ERROR`, and `NOT_FOUND`. Details are provided in `error.details` when safe.

## Security and RBAC

- Admin-only endpoints: All export/import operations, downloads, previews, results, schedules, history and statistics require admin authorization when an admin API key is configured.
- Provide either header `Authorization: Bearer <ADMIN_KEY>` or `X-API-Key: <ADMIN_KEY>`.
- If no admin key is configured, endpoints remain open (development mode). Configure `security.admin_api_key` to enable protection.

## Safe Downloads

- Exports and downloads are confined to one export directory. It is `sync.export_base_dir` if set, else `export.output_directory`, else `./data/exports`. The server creates it at start-up.
- A relative `output_path` (or output destination) is joined under the export directory; empty means the directory itself. An absolute path must already be inside it. A path that leaves it, by `..`, an absolute path elsewhere or a symbolic link, is refused with `400` and a message naming the export directory.
- A download is served only for a file inside the export directory; otherwise the API returns `403 FORBIDDEN`. An export recorded earlier outside it can no longer be downloaded. The one exception is a backup with no export directory configured: it is served from `./data/backups`, where the backup plugin writes it.
- The check is made before the write. The SMA, GitOps, JSON, YAML and backup exports then write through the opened export directory, which refuses any link that leads out of it, and also a link whose target is an absolute path, even one that points inside.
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

Note: JSON/YAML/SMA live under “Content Exports” and use the generic export endpoints. The Backup endpoint is for provider-level snapshots only.
