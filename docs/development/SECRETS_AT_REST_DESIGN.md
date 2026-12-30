# Passwords, keys and tokens encrypted in the database

Status: design for ginsys/shelly-manager#1220. Nothing of it is built yet; that issue carries the build.

The database encrypts the values that the API already hides, one value at a time, with one key that is not in the
database. Records, settings and templates stay readable without the key, so a lost key loses passwords and other
secrets, and nothing else in them.

## The rule: a managed installation needs a key

A managed installation (`security.managed_deployment`: the systemd service, the server Compose file and the
Kubernetes ResourceSet set it) does not start without a key, also when it runs without an admin key. Another
installation starts and warns. Reason: a managed installation is then surely encrypted, with a key kept where its
operator put it, which is the rule the admin key follows.

## What a person meets

`<id>` is the first 8 characters of a fingerprint of a key. It is safe to show.

| Case | What happens |
|---|---|
| New installation | The operator makes a key once (`openssl rand -base64 32`), sets `SHELLY_SECURITY_ENCRYPTION_KEY` or `..._FILE` and keeps a copy outside the server. Passwords are stored encrypted from the first write. |
| Upgrade with a key | All servers are stopped and upgraded. The first start encrypts what is stored. Log: `Stored passwords are now encrypted with key <id>. Keep a copy of that key: without it the passwords cannot be read.` |
| No key | A managed installation does not start: `No encryption key. Set SHELLY_SECURITY_ENCRYPTION_KEY or SHELLY_SECURITY_ENCRYPTION_KEY_FILE to a new key (openssl rand -base64 32) and keep a copy of it outside this server.` Another installation starts; the log and the Dashboard say `Passwords are stored readable: no encryption key is set.` An encrypted database never starts without its key. |
| Wrong key | No start, nothing changed: `This database was encrypted with key <id1>, and the key that is set is <id2>. Nothing was changed. Set the right key. To replace the key, also give the old one in SHELLY_SECURITY_ENCRYPTION_KEY_OLD. If the old key is lost, set SHELLY_SECURITY_ENCRYPTION_KEY_OLD=lost:<id1>: the stored passwords are then removed.` |
| Replaced key | Stop all servers, set the new key and `..._OLD` (or `..._OLD_FILE`), start one. Log: `Passwords encrypted again with key <id2>. Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD.` Backups from before still ask for the old key. |
| Lost key | Set a new key and `..._OLD=lost:<id1>`. The server removes what it cannot open, marks each place, says `The passwords stored with key <id1> are removed. Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD and start again.` and stops, so that the setting cannot stay behind. Devices, settings and templates are there. Hidden action addresses are gone too, stored export files made with that key cannot be opened, and unfinished set-up tasks are failed. |
| After a loss | The Dashboard card **Passwords to enter again** lists each place (`Device Kitchen plug: login password`, `Template Plug default: Wi-Fi password`, `Channel Ops: address`) until a new value is saved. Anything that would send a lost password is refused: `This password was lost with the old key. Type it again.` |
| Restore, same key | Nothing new to do. |
| Restore, other key | The check on the Backups page says `This backup's passwords are encrypted with another key (<id1>).`, with a field **Old key** and the buttons **Restore** and **Restore without the passwords**. The old key goes in the body of that request, is used in memory, and is neither stored nor logged. Without the old key only the passwords are missing. The restore command takes `..._OLD` or an option that drops the passwords. |
| Backup from before encryption | Restores as before; its passwords are encrypted before they reach the live database. |

## Upgrade note for the Kubernetes ResourceSet

The server is stopped during this. Most of the time is the restart itself; the time the encryption takes on a
small installation is not measured yet.

1. Make a backup. Make the key (`openssl rand -base64 32`), put it in a Secret, keep a copy elsewhere.
2. Set `stopped: true` and wait until no server pod is left.
3. In one change set the new tag and `encryptionKeySecret`; wait until the ResourceSet is ready.
4. Set `stopped: false`.
5. Look for `Stored passwords are now encrypted with key <id>` in the server's log.

## How values are encrypted

- **What.** What the API masks, found by the same rules: the value under a secret key name (this includes action
  addresses); in lists of differences the value whose `path` names a secret; `url`, `webhook_url` and `headers`
  of a notification channel; also the action addresses as a device reports them (`urls`), and any address with
  `user:password@`. Text that should be JSON and is not is encrypted whole. Empty values and `********` stay.
- **How.** AES-256-GCM from the Go standard library, a random 12-byte nonce per value. No new module.
- **One stored value** is the JSON string `"enc:v1:<base64 of nonce and ciphertext>"` in place of the value. The
  plaintext is the value's own JSON bytes. Only that part of the text changes, so reading gives back byte for
  byte what was written. A removed value is `"enc:lost"`.
- **One place.** A new package `database/seal`: a gorm field serializer on every JSON column and the listed text
  columns, and one registered gorm callback for map and single-column writes, which gorm does without the
  serializer. A callback also runs where model hooks do not, as in the login save.
- **When.** Only on a database that has a key row. Then the writer encrypts every value at a secret place,
  whatever it starts with, and the reader opens only strings that the key authenticates.
- **Never sent.** Every point that takes a password for use refuses `enc:lost` or a still-encrypted value before
  it computes anything from it: login lookup, apply, the login write, task hand-out to the agent, delivery of a
  notification.
- **Right key.** A new one-row table `encryption_key` holds the `<id>`, an encrypted fixed word and a "cleanup
  owed" mark. A server start opens the word before it writes anything. Opening a backup file does not check the
  live key: the restore reads the backup's own row.
- **One pass, four uses:** first encryption, key replacement, lost key, restore. It reads the raw column text in
  one transaction, from one key (or none) to another, all or nothing. It also runs the cleanup of old delivery
  errors that quote an address, and fails if that cleanup fails.
- **Nobody else writes.** The pass runs where an upgrade step runs, before the server puts itself on the server
  list, and waits while the list holds a running server (PostgreSQL, MySQL); servers that start together queue
  on the upgrade lock. On SQLite it needs the exclusive file lock. Each server reads the key row again once it
  is listed.
- **Database comparisons.** On an encrypted column the database only asks whether a set-up choice is empty.
  Empty stays empty.

## The key

- 32 random bytes in base64, read like the admin key: `SHELLY_SECURITY_ENCRYPTION_KEY` or `_FILE`. It is masked
  on the configuration page. The restore command and other tools that open the database need it; agents do not.
- **Templates cannot read the server's own settings.** A configuration template that reads a name starting with
  `SHELLY_`, `_FILE` forms included, is refused and nothing is stored: `The template reads SHELLY_<name>, a
  setting of this server. A template cannot read it.` The rule goes by name, so keep other secrets out of the
  server's environment.
- **Kubernetes:** a Secret. The ResourceSet install and the restore Job get an input for its name; the plain
  manifests take it with `optional: true`. Compose and systemd use `_FILE`.
- **Older servers.** An older server reads, writes and sends nothing encrypted: the upgrade step states that it
  `needs` this version, so the new server waits while an older one runs, and changes nothing. With a rolling
  update the new pod therefore waits and gives up while the old one keeps serving. So the upgrade notes say:
  stop, upgrade, start. A server older than the server list or the file lock is not seen: stop every server.

## Database upgrade and way back

- A new numbered step creates `encryption_key`, adds one column to `export_contents`, widens the encrypted
  `TEXT` columns on MySQL to `MEDIUMTEXT` (base64 adds a third), and needs itself. It encrypts nothing; the pass
  does, at a start that has a key and finds no key row. When interrupted, the transaction rolls back and the next
  start repeats it.
- After a pass on SQLite the server runs `VACUUM`; the "cleanup owed" mark stays until that succeeded.
- **Way back:** an older version refuses this database. Going back means restoring a backup from before the
  upgrade into the older version, so make one. The server makes no readable copy.
- **Backups** copy columns as stored, so they hold encrypted values.
- **Restore.** On SQLite the whole file replaces the live one, key row included, so one preparation step sits
  inside `restore.Stage`; the page, the command and the restore Job all pass through it. PostgreSQL and MySQL run
  it on the unpacked copy.
- **Stored export files** are encrypted whole, except a backup that this server wrote itself, which is encrypted
  inside. The new column says which, and only the server's own backup code sets it. Files stored before the
  upgrade are encrypted whole, so without the key they are gone with everything in them.

## What stays readable

- The server's memory, and what it hands out on request: an export with `exclude_sensitive: false`, a task's
  password to its agent.
- A copy of the database together with the key.
- Old text until it is overwritten: PostgreSQL free space, MySQL redo and binary logs, filesystem snapshots, the
  SQLite `-wal` file and the `.pre-restore` copy that a restore keeps.
- Backup and export files on disk from before the upgrade, and an old backup uploaded to a SQLite installation:
  the file is kept as it was given.
- Tokens inside other addresses (path or query), Wi-Fi names, login names, addresses and free text.
- The server's own secrets (database, mail, router): they are not in the database.
- Somebody who can write to the database can move one encrypted value to another row.

## Places that can hold a password, key or token

Paths are below `internal/`.

| Place | What, and form | Written by (main) | Read by (main) | Database compares it |
|---|---|---|---|---|
| `devices.settings` | device login; JSON | `database/manager.go`, `service/service.go`, `sync/import_store.go` | `service/service.go`, `configuration/device_auth.go`, `sync/engine.go` | no |
| `devices.overrides` | Wi-Fi, broker and login passwords; JSON | `configuration/repository.go` | `configuration/repository.go` | no |
| `devices.desired_config` | same; JSON | `configuration/repository.go`, `sync/import_store.go` | the same, `api/handlers_config_device.go` | no |
| `config_templates.config` | same; JSON | `configuration/repository.go`, `sync/import_store.go` | `configuration/service.go`, `api/session_handlers.go` | no |
| `config_templates.variables` | values under secret names; JSON | `sync/import_store.go` | `sync/engine.go` | no |
| `device_configs.config` | what a device reported; JSON | `configuration/service.go`, `sync/import_store.go` | `configuration/service.go` | no |
| `config_histories.old_config`, `new_config`, `changes` | readings and differences; JSON | `configuration/service.go` | history API | no |
| `desired_config_history.old_desired`, `new_desired` | masked when written; addresses with a login remain | `configuration/desired_history.go` | `api/handlers_config_rollback.go` | no |
| `drift_detection_runs.results` | differences; masked, older rows maybe not | `configuration/scheduler.go` | `configuration/drift_run.go`, `configuration/schedule_runs.go` | no |
| `drift_reports.devices`, `recommendations` | differences | `configuration/reporter.go` | `configuration/reporter.go` | no |
| `provisioning_tasks.config` | Wi-Fi and login password until the task ends; JSON | `database/session_store.go`, `api/provisioner_handlers.go` | `database/provisioner_store.go` | no |
| `provisioning_session_devices.choice` | typed Wi-Fi and login password; JSON | `database/session_choice.go` | `database/session_choice.go` | empty or not |
| `provisioner_agents.metadata` | whatever the agent sends; JSON | `api/provisioner_handlers.go` | agent list | no |
| `notification_channels.config` | webhook address, secret, headers; JSON | `notification/service.go` | delivery, `notification/config_secrets.go` | no |
| `notification_rules.device_filter` | stored as sent; JSON | `notification/handlers.go` | `notification/service.go` | no |
| `notification_histories.error` | old rows quote an address: removed by the pass, not encrypted | delivery | history page | `LIKE`, cleanup only |
| `export_contents.content` | stored export files; bytes | `sync/export_store.go`, `sync/export_upload.go` | `sync/export_store.go` | no |
| all other JSON columns | no secret expected; same rules | | | no |
| `resolution_requests`, `resolution_histories` values | no code writes these tables | none | none | no |

**Hold none:** `provisioner_agents.token_hash` and `websocket_keys.hash` (hashes), the agent's public key and
challenge, `discovered_devices`, `provisioning_sessions` (only whether a login is set), the history texts of
notifications, exports and imports, and the search, schedule, tag, upgrade and server tables. **Left out:** the
GitOps and SMA exports, which ginsys/shelly-manager#1217 and ginsys/shelly-manager#1218 remove.

**Kept complete** by a test over the tables of `database/upgrade.go` and `configuration.Models()`: each text,
byte, JSON and map column is encrypted or listed with a reason, and every JSON column is encrypted. A second test
reads the source for reads that go around these fields.

## Build steps

Each is one pull request. The encryption of steps 1 to 4 acts only on a database with a key row, which only
step 5 creates. The template rule of step 1 applies at once.

| # | Step | Tests that fail first |
|---|---|---|
| 1 | `database/seal`: format, rules, serializer on the listed columns, the column handling of the database copy (`database/copy.go`), templates refuse `SHELLY_` names. | A template that reads a `SHELLY_` name is refused and stores nothing; reading gives back byte for byte; the column test. |
| 2 | Key reading, key row, start check, the pass with replace, lost and the lost mark, exclusion of other servers, the refusal to send. | A wrong key changes no byte; an interrupted pass changes none; after a kill that follows the commit the cleanup still happens; a lost password is never sent. |
| 3 | Restore: the preparation step, the check at upload and preview, the **Old key** field and buttons, the command and the Job. | A compressed backup of another key restores through the page and the command, with and without the old key. |
| 4 | Dashboard card and the refusal texts. | The list shrinks when a password is saved. |
| 5 | Switch on: the upgrade step, writing with the callback, the first pass, `VACUUM`, the key rule, install files, guides. | A known word written to every place is in no column; the login save stores none; upgrade, interrupted upgrade and two starting servers on SQLite, PostgreSQL and MySQL; a server of the release before, started on the encrypted database, refuses and changes no row. |

To settle in the build: how the serializer keeps PostgreSQL strings; releasing and taking again the SQLite lock,
and its message; the option of the restore command; the words of the UI for a lost address; the exact paths of the
action addresses a device reports; how the test of step 5 gets the server of the release before.

## Also decided

- One key for everything, stored export files included.
- The server writes no key to a file and the configuration page takes none.
- The key is replaced by two settings at a start, not by a new command. Old backups are not rewritten.
- Hidden action addresses stay hidden in the database, so a lost key loses them.
- A token in another address stays readable, and the guide says so.
- The ResourceSet keeps its rolling update; the upgrade notes say to stop first.

Related: ginsys/shelly-manager#1216 (passwords in exported files) can use the package and key for single values,
ginsys/shelly-manager#1219 (backup without passwords) removes exactly the values these rules find, and
ginsys/shelly-manager#1201 (settings on the Admin page) may show whether a key is set and its `<id>`, never the
key. A later outside key service only has to hand over 32 bytes. Who may log in is not part of this design.
