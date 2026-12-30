# Export and Import

Shelly Manager routes exports and imports through the runtime sync-plugin
registry. The frontend reads the same registry and plugin schemas rather than
maintaining a separate list of formats or mock previews.

## Export

`GET /api/v1/export/plugins` lists registered plugins. Its `capabilities` array
is the plugin's supported format list. The plugin detail endpoint exposes the
structured runtime capability object, while
`GET /api/v1/export/plugins/{name}/schema` returns the recursive configuration
schema. Each listed plugin has a `status` with `available` and `enabled`, both
`true`, because plugins are compiled in. Plugin configuration is not stored: it
travels with each export or import request.

Use `POST /api/v1/export/preview` to validate and preview any registered
plugin/format pair:

```json
{
  "plugin_name": "sma",
  "format": "sma",
  "config": {},
  "filters": {},
  "output": {"type": "response"},
  "options": {
    "dry_run": true,
    "validate_only": true,
    "include_metadata": true
  }
}
```

Validation order is stable: plugin lookup, supported format, plugin
configuration, then engine-owned path validation and normalization. Preview
loads actual database data and invokes the selected plugin.

Preview is how to test a plugin: there is no separate test route. For the
OPNsense plugin it does not contact the OPNsense host, so it does not check the
API key and secret. An export does, and fails with the connection error when
they are wrong.

The OPNsense plugin has one format, `firewall_aliases`, and refuses any other. It writes no DHCP reservation; for
reservations, see [the router](router.md).

File-producing plugins validate paths without creating directories during
configuration validation. Execution repeats path/security checks and creates
the destination only when needed. SMA publishes atomically through a
same-directory temporary file.

Generic result routes accept lowercase UUIDs only:

```text
GET /api/v1/export/{lowercase-uuid}
GET /api/v1/export/{lowercase-uuid}/download
```

Export scheduling is not available. The previous API and UI were removed
because stored definitions had no execution engine. Drift, notification, and
device/relay schedules are separate features and remain unchanged.

## Import preview

Use `POST /api/v1/import/preview`. The handler always forces dry-run and
validate-only behavior. Browser data import currently exposes only a registered
SMA plugin advertising format `sma`; it sends:

```json
{
  "plugin_name": "sma",
  "format": "sma",
  "source": {"type": "data", "data": "<base64>"},
  "config": {},
  "options": {"dry_run": true, "validate_only": true}
}
```

The browser accepts `.sma` or `.json` data up to 7 MiB before base64 encoding.
SMA then applies its 100 MiB normalized-data limit. An SMA import without a
preview option restores devices, templates and discovered devices in one
transaction. Preview and validation do not persist.

A backup is not imported through these routes: both routes answer `501` for the
backup plugin. `POST /api/v1/import/restore-preview` with `{"backup_id": "..."}` only
checks that the stored backup file is present and can be opened.

### Uploading a backup file

**Upload a backup file** on the Backup page, or `POST /api/v1/import/backup-file` (admin key,
`multipart/form-data`, field `file`), adds a `.sqlite`, `.sqlite.gz` or `.sqlite.zip` backup to the
list of backups. Nothing is restored: restore the new entry as any other.

- The file is at most 32 MiB as sent and unpacks to at most 1 GiB. It takes at most 5 minutes to
  come in, each server takes one upload at a time, and until it is done a put back waits or answers
  that something is still running.
- Before it is stored, the server opens a copy as a put back does. It refuses a file that is damaged,
  is from a newer version, holds anything but tables and indexes, or is not a whole backup of version
  0.7.0-beta.0 or later. A whole backup of an empty installation passes, and restoring it leaves it
  empty.
- With SQLite the file goes into the backup directory and stays until you delete the entry. A restore
  replaces the list with the one in the restored file, so the entry is gone afterwards while the file
  stays. With PostgreSQL and MySQL the file is stored in the database, under the same limits as other
  stored exports: 30 days, the newest 50.
- A proxy in front of the server must allow a request of 33 MiB. ingress-nginx allows 1 MiB unless
  the Ingress sets `nginx.ingress.kubernetes.io/proxy-body-size`.
- With SQLite, where the database is a plain file, a larger file can still be restored on the server
  itself, with `shelly-manager restore <file>` and the server stopped.

### Restoring a backup (SQLite)

A backup is restored in two steps, because the server never replaces its database
while it runs: services hold the database handle they took at start, and nothing holds
their writers back.

Where the configured database path is a symbolic link, neither this route nor the command below
restores: set the path of the real file in the configuration first. The command below also refuses
a path with a linked directory followed by `..`, where the cleaned path names another directory.

1. `POST /api/v1/import/restore` with `{"backup_id": "..."}` checks the stored backup and
   stages a copy. The server unpacks a `.sqlite.gz` or `.sqlite.zip` backup into
   `<database file>.restore/`, beside the database, checks the SQLite header, runs
   `PRAGMA integrity_check` and looks for the `devices` table. It answers `202` and changes
   nothing else. `"dry_run": true` runs the checks and stages nothing.
2. Stop the server, then start it. In Kubernetes, restart the Deployment: with SQLite it uses
   the `Recreate` strategy, so the old pod stops before the new one starts. A Deployment with a
   rolling update starts the new pod while the old one still has the file open, and a restore
   must never be applied under a running server; scale such a Deployment to 0 and back to 1.
   Only `shelly-manager server` applies a
   staged restore; other commands, such as `list`, leave it for the next server start.
   Before the database is opened, the start keeps one copy of the live file as
   `<database file>.pre-restore` (and its `-wal` and `-journal` files as `.pre-restore-wal` and
   `.pre-restore-journal`), removes the stale `-wal`, `-journal` and `-shm` files, moves the staged file into place, then connects and migrates.

If the restored file cannot be opened or migrated, the start puts the `.pre-restore` copy
back (it is moved, so it is used up) and runs on it. Any failed apply keeps the old database and records the reason:
`GET /api/v1/import/restore` shows the staged restore and the result of the last start.
`DELETE /api/v1/import/restore` cancels a staged restore.

To put a database copy back by hand, to undo a restore with `.pre-restore` or to use another copy
that has its own `-wal` or `-journal`:

1. Stop the server.
2. Check that the copy is there and is not inside `<database file>.restore`. If it is, copy it
   elsewhere first.
3. Move the database file, its `-wal`, `-journal` and `-shm` files and the
   `<database file>.restore` directory into a new directory. Left in place, the old `-wal` and
   `-journal` would be used with your copy, and a staged restore would replace it at the next start.
4. Copy your copy to the database file's name, and its `-wal` and `-journal`, where they exist, to
   the matching names. For `.pre-restore` these are `.pre-restore-wal` and `.pre-restore-journal`.
5. Start the server. Delete the new directory once it runs well.

Space: staging needs room for the unpacked backup, and the apply needs room for one copy
of the live database and its `-wal` and `-journal`, all beside the database file. The check refuses a
backup that does not fit, with the numbers. The `.pre-restore` copy stays until the next
restore replaces it, or a rollback uses it. PostgreSQL and MySQL answer `501`: restore is for SQLite only.

Not detected at restore: a backup made by a newer version. The next start decides. Where
the database in the backup records that it needs a newer server, the server does not start
and says so; after a staged restore it tries to put the previous database back and to start
on that. Otherwise the start goes on, runs the upgrade steps the backup has no record of, and leaves
columns it does not know alone. Release v0.7.0-beta.0 and earlier do not check this. A
backup holds every write committed before it was made.

A killed apply is safe to repeat: the next start, or the next run of the command below, goes on
with it and does not make the `.pre-restore` copy a second time.

Not covered: a kill while the start puts the previous database back after a failed restore can
leave that database without its `-wal`, and a kill after the restore is recorded and before the
restored file was opened leaves no rollback at the next start. Both need a kill and a bad restore
together. Restore the copy by hand as described above. Also, after a killed run, a further restore
that fails or is killed too can forget that `.pre-restore` is the original: copy it elsewhere first.

### Restoring with the server stopped (SQLite)

`shelly-manager restore <backup file>` checks and applies a backup at once, where the database
file is. Use it when the server does not start.

1. Stop the server. **Stop a server of a release without this command yourself: the command does
   not see it.**
2. Run it as the server's user, with the server's configuration (`--config` or the `SHELLY_*`
   variables, and the same working directory when the database path is relative):
   `shelly-manager restore shelly-backup-<date>-<time>-<id>.sqlite.gz`. Stored backups are in the
   export directory.
3. Start the server.

It loads the configuration file and uses only the database and log settings, so for example a
missing key file does not stop it. It runs
the checks of the staged restore, keeps the present file as `.pre-restore`, and does not open or
upgrade the restored database, so it also replaces a damaged file or one from a newer version.
It exits non-zero and leaves the database as it was when a server or command has the database
open, when the backup fails a check, and for PostgreSQL and MySQL. It also refuses a backup with
a non-empty `-wal` or `-journal` beside it, because it reads one file only: to go back to such a
copy, such as `.pre-restore`, stop the server and copy it by hand as described above. Run it again after a killed
run. Where the database file already holds exactly this backup and no `-wal` or `-journal` file
lies beside it, the command says so and leaves the `.pre-restore` copy alone. A successful run
drops a restore that was staged on the web page.

The command knows that a server runs from a lock on `<database file>.lock`, which the
shelly-manager programs hold while they have the database open by a plain path, not by a `file:`
address. For a linked path the lock lies beside the file the link points to; start the server again
after it made the database through a link. A server does not start while a restore holds that lock. A mount whose locks stay local
(for example NFS with `local_lock`) does not show a server on another machine. Where the lock
cannot be taken for another reason, the server warns and runs, and the command refuses while that
lasts. Stop such a server yourself: it stays unseen when the lock works again.

## Errors

Stable engine error identities are classified with `errors.Is`:

- invalid plugin configuration, missing operational plugin, unsupported
  format, invalid import data, invalid export data, or invalid export path:
  HTTP 400;
- missing plugin detail/schema route: HTTP 404;
- unsupported import persistence: HTTP 501;
- stored-data inconsistency or execution failure: HTTP 500.

For SMA, an archive emptied by filtering is invalid export data (400).
Duplicate devices, orphan/duplicate/conflicting configurations, and nested
configuration ID mismatches are internal-data failures (500).

## History and audit identity

Successful and recorded failed operations are stored in export/import history.
The requester identity is the trimmed `X-User-ID` header, then trimmed
`X-User`, or `api`. Authorization headers, API keys, and remote addresses are
never used as audit identities.

Archive provenance is independent of this audit identity. API-created SMA
archives use `created_by: "api"` and `export_type: "api"`.

See [SMA 2026.1](sma-format.md) for its wire schema and integrity rules.
