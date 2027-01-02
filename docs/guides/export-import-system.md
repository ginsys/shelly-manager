# Export and Import

Shelly Manager makes two kinds of file. A **backup** holds all data and is put back with a restore.
With PostgreSQL and MySQL it leaves out the export files stored in the database and their history
entries.
[The devices file](devices-file.md) holds all devices and templates in a readable form, and
[can be imported](devices-file.md#import-a-file). Both are on the web UI's
[Backups page](ui-guide.md#backups).

## Restore

To put data back, restore a database backup. `POST /api/v1/import/restore-preview` with
`{"backup_id": "..."}` checks the stored backup and restores nothing: with SQLite that the file is
present and can be opened, with PostgreSQL or MySQL also what it holds and how its devices differ
from those there now.

### A backup without passwords

A backup made with **Include passwords** off (`"include_passwords": false`) holds no password, key or
token. Restore it only with this version or a newer one. A restore keeps what is saved where you
restore it:

- the passwords of a device with the same MAC address, or, for a device without one, the same
  address;
- the passwords of a template or notification channel of the same name;
- only where the server, user name and network beside a password read as saved, with the port and the
  certificate settings of a server; this is a check, not a guarantee, that a password stays with its
  server;
- if a server, user name, network, variable or the use of a template changed since the backup,
  passwords in templates are not kept and are named. The same goes for a password in a device's
  configuration that stands without a server or network of its own. A device's own login and the
  addresses of actions are still kept. A user name with an `@` is not in the file, so a change of it is
  not seen.

A notification channel of the same name gets the saved value of each such part that the backup's
channel has, also where that value was another when the backup was made: a webhook's address,
secret and headers; a Slack channel's webhook address, but not where its user name differs (a change
from one user name with an `@` to another is not seen); an email channel's recipients, only where
there are as many as in the backup. A list of texts, such as recipients, of which only some entries
could be filled stays without all of them. What is not kept is named.

These checks are made for a file that Shelly Manager wrote and nobody changed. A changed file can
name other servers, so restore only a file you trust.

What stays without a password is named before you say yes, and again in the answer (`need_password`),
for example `Device kitchen (AA0000000001): login password`. Nothing is sent with a missing password:
type it again first; the Devices page lists those you can type again under
[Passwords to enter again](ui-guide.md#passwords-to-enter-again). The history of changes stays without passwords.

With SQLite the passwords are read when the restore is staged, so one that you change before the next
start is overwritten. With PostgreSQL or MySQL they are read while the server takes no other requests,
before the copy of what is there is made. That copy holds the passwords, and so does the `.pre-restore`
copy. A file without passwords that holds something a backup never holds, such as a trigger, is refused.

### A backup of another key

Where the database holds encrypted passwords, a restore puts the restored ones under this
server's key. For a backup whose passwords are encrypted with another key, the Backups page says so
after the check, with a field **Old key** (the key the server had when the backup was made) and the
buttons **Restore** and **Restore without the passwords**. Without the old key, what was encrypted
with it is lost: passwords, hidden action addresses, texts with an `@` and stored export files.
On SQLite, where the restore is applied at the next start, unfinished set-up tasks also fail; where
the server puts the backup back at once, no set-up task fails for a lost key. In the API the same is
`old_key` or `without_passwords` in the request: see [the API page](../api/API_EXPORT_IMPORT.md).

### Uploading a backup file

**Upload a backup file** on the Backups page, or `POST /api/v1/import/backup-file` (admin key,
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
`DELETE /api/v1/import/restore` cancels a staged restore. One failed start is not undone: where
neither the server's key nor the old one opens the restored database or the previous one, the start
ends with the reason, the restored file stays, and the previous one is at
`<database file>.pre-restore`.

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
restore replaces it, or a rollback uses it. Where the restore has to rewrite the passwords (a readable
backup on a server with a key, or one of [another key](#a-backup-of-another-key), with the old key or
without), the check also asks for three times the size of the unpacked backup free beside the
database, and twice that size in the temporary directory. Staging is for SQLite only: with PostgreSQL
or MySQL `POST /api/v1/import/restore` puts the backup back at once.

A backup made by a newer version is refused at restore only where the restore has to rewrite its
passwords. Otherwise the next start decides. Where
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
file is. Use it when the server does not start. To go back to an earlier version after an upgrade, that version's
command does it: see [Roll back](upgrade-and-rollback.md#roll-back).

1. Stop the server. **Stop a server of a release without this command yourself: the command does
   not see it.**
2. Run it as the server's user, with the server's configuration (`--config` or the `SHELLY_*`
   variables, and the same working directory when the database path is relative):
   `shelly-manager restore shelly-backup-<date>-<time>-<id>.sqlite.gz`. Stored backups are in the
   export directory.
3. Start the server.

It loads the configuration file and uses only the database, log and encryption key settings, so
for example a missing admin key file does not stop it. An encryption key file that it has to read and
cannot does. It runs the checks of the staged restore, keeps the present file as `.pre-restore`,
and does not open or upgrade the restored database (except as said below), so it also replaces a
damaged file or one from a newer version.
For a backup without passwords it takes them from the present file, and names what needs one. Where
that file cannot be read, such a backup is refused, because its passwords would be lost: move the
file away to restore without them.

Where the database holds encrypted passwords, the restored ones are encrypted with the key of
`security.encryption_key`, and without that key the command refuses. For a
backup of another key, set that key as `security.encryption_key_old`, or run the command with
`--without-passwords`: what was encrypted is then lost. Give one of the two: with an old key set,
the command refuses that option. A present database that cannot be read counts as none, and the
command says so. Where the restore has to rewrite the passwords, the command opens and upgrades a copy
of the backup first, and refuses one from a newer version.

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

How `POST /api/v1/export/backup` answers when it cannot make the backup:

- a body that cannot be read, invalid backup settings, an unsupported format,
  a path outside the backup directory, or a file too large to keep: HTTP 400;
- a database of a newer version than the server: HTTP 409;
- any other failure: HTTP 500.

## History and audit identity

Successful and recorded failed backups are stored in the export history.
The requester identity is the trimmed `X-User-ID` header, then trimmed
`X-User`, or `api`. Authorization headers, API keys, and remote addresses are
never used as audit identities.
