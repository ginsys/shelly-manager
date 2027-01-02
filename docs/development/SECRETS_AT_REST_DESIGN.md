# Passwords, keys and tokens encrypted in the database

Status: design for ginsys/shelly-manager#1220, built.

The database encrypts the values that the API already hides, and a few more places where a password can sit, one
value at a time, with one key that is not in the database. Records, settings and templates stay readable without
the key, so a lost key loses passwords, other secrets and any text with an `@` (so also an e-mail address in a
notification channel). Three things are lost whole: a stored text that should be JSON and is not, a list of
differences of another shape, and a stored export file.

## The rule: a managed installation needs a key

A managed installation (`security.managed_deployment`) does not start without a key, also when it runs without
an admin key. The systemd service, the server Compose file and the Kubernetes ResourceSet set it, and the guide
for Kubernetes without Flux says to set it in the configuration file. Another installation starts and warns.
Reason: a managed installation is then surely encrypted, with a key kept where its operator put it, which is the
rule the admin key follows.

## What a person meets

`<id>` is the first 8 characters of a fingerprint of a key. It is safe to show. The key is the setting
`security.encryption_key`. `..._ENCRYPTION_KEY`, with `_FILE` and `_OLD`, stands for its environment names
(`SHELLY_SECURITY_ENCRYPTION_KEY`), written short here.

| Case | What happens |
|---|---|
| New installation | The operator makes a key once (`openssl rand -base64 32`), sets `..._ENCRYPTION_KEY` or `..._FILE` and keeps a copy outside the server. Passwords are stored encrypted from the first write. |
| Upgrade with a key | All servers are stopped and upgraded. The first start encrypts what is stored. Log: `Stored passwords are now encrypted with key <id>. Keep a copy of that key: without it the passwords cannot be read.` |
| No key | A managed installation does not start: "No encryption key. Set ..._ENCRYPTION_KEY or ..._ENCRYPTION_KEY_FILE. If this server had a key before, set that one. If not, make a new one (openssl rand -base64 32) and keep a copy of it outside this server." Another installation starts; the log and the Devices page say `Passwords are stored readable: no encryption key is set.` An encrypted database never starts without its key. |
| Wrong key | No start, no stored data changed: `This database was encrypted with key <id1>, and the key that is set is <id2>. Nothing was changed. Set the right key. To replace the key, also give the old one in ..._ENCRYPTION_KEY_OLD. If the old key is lost, set ..._ENCRYPTION_KEY_OLD=lost:<id1>: the stored passwords are then removed.` |
| Encrypted database, no key | No start, no stored data changed: `No encryption key. This database was encrypted with key <id1>. Set ..._ENCRYPTION_KEY or ..._ENCRYPTION_KEY_FILE to that key. If it is lost, set a new key: the server then says how to go on.` |
| A value that is no key | No start: `security.encryption_key is not 32 random bytes in base64`: make one with `openssl rand -base64 32`. The same for `_OLD`, which also takes `lost:<id>`. The value is never quoted. |
| Replaced key | Stop all servers, set the new key and `..._OLD` (or `..._OLD_FILE`), start one. Log: `Passwords encrypted again with key <id2>. Remove ..._ENCRYPTION_KEY_OLD.` Backups from before still ask for the old key. |
| Lost key | Set a new key and `..._OLD=lost:<id1>`. The server removes what it cannot open, marks each place, says `The passwords stored with key <id1> are removed. Remove ..._ENCRYPTION_KEY_OLD and start again.` and stops, so that the setting cannot stay behind. Devices, settings and templates are there. Hidden action addresses and texts with an `@` are gone too, stored export files made with that key cannot be opened, and unfinished set-up tasks are failed. |
| After a loss | A notice on the Devices page, **Passwords to enter again**, lists each place (`Device Kitchen plug (AA0000000001): login password`, `Template Plug default: Wi-Fi password`, `Channel Ops: address`) until a new value is saved. The Settings tab, the template page and the channel form show a lost value as not saved, never as a mask. Anything that would send a lost password is refused: `This password is not saved here. Type it again.` |
| Restore, same key | Nothing new to do. |
| Restore, other key | The check on the Backups page says `This backup's passwords are encrypted with another key (<id1>).`, with a field **Old key** and the buttons **Restore** and **Restore without the passwords**. The old key goes in the body of that request, is used in memory, and is neither stored nor logged. Without the old key, what was encrypted with it is missing: passwords, hidden action addresses, texts with an `@`, whole stored export files, a stored text that should be JSON and is not, and a list of differences of another shape. The restore command takes `..._OLD` or an option that drops the passwords. |
| Backup from before encryption | Restores as before. On a server with a key, its passwords are encrypted before they reach the live database. |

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
  of a notification channel; also the action addresses as a device reports them (`urls`), the `default_value` of
  a template variable whose `name` is a secret name, and any text with an `@` (so also an e-mail address in a
  notification channel). Text that should be JSON and is not is encrypted whole, and so is a list of differences of another shape. Empty values and `********` stay, and so do `true` and
  `false`, also under a secret parent in a list of differences, where the API masks them. A difference is known
  by its shape, in any column: an object whose `path` names a secret has its `expected` and `actual` encrypted.
- **How.** AES-256-GCM from the Go standard library, a random 12-byte nonce per value. No new module.
- **One stored value** is the JSON string `"enc:v1:<base64 of nonce and ciphertext>"` in place of the value. The
  plaintext is the value's own JSON bytes. Only that part of the text changes, so reading gives back byte for
  byte what the column's serializer made. A removed value is `"enc:lost"`. Lost action addresses read
  `["enc:lost"]` and lost headers `{"enc:lost":"enc:lost"}`, so that what holds them still reads and a person can
  save over them; a later save leaves these marks as they are.
- **One place.** The package `database/seal`: a gorm field serializer on every JSON column and the listed text
  columns. It wraps the column's own serializer and encrypts inside what that serializer makes, so a column is
  stored as the same type as before, a string on PostgreSQL included. A JSON serializer compacts a value given
  to it formatted, as before. A write of a single column, of a map or of another struct than the model, which
  gorm does without the serializer, is encrypted where the clauses that hold its values are built, so also where
  model hooks do not run, as in the login save. A value there that is no text or bytes, such as an SQL
  expression, fails the write. Raw SQL and the values that an upsert names itself are not reached.
- **When.** Only on a database that has a key row. Then the writer encrypts every value at a secret place,
  whatever it starts with (only `"enc:lost"` stays as it is), and the reader opens only strings that the key
  authenticates. The writer also encrypts any other string that the key would open: a value copied to a plain
  field reads back as the copy, not as the secret. A pass from one key to another opens with the old key before
  it writes with the new one, so that a copy made under the old key stays a copy.
- **Never sent.** A value that reads `enc:lost`, or that is still encrypted (`enc:v1:...`), is used as no
  password, address or recipient. It is refused before it goes into a request: the stored login of a device and of
  the base template, an apply, saving a login, the set-up session, the hand-out of a task to the agent and the
  delivery of a notification. The server may first read what a device is, which takes none of it. The refusal
  names the place, never the value, and changes nothing that is stored: a typed value takes the lost one's place.
  One exception: a set-up session drops what a person typed for one device at every refusal, a lost value
  included, and asks again. Where the server says whether a password is saved, a lost one is none; the devices
  file writes `[REDACTED]` for it.
- **Right key.** A new one-row table `encryption_key` holds the `<id>`, an encrypted fixed word and a "cleanup
  owed" mark. A server start opens the word before it writes any stored data; SQLite may first switch the file's
  journal mode, as at every start. Where the id is right and the word does not open, where the word opens under
  another id with the set key or the old one, or where the table holds more than one row, it does not start:
  `The encryption key row of this database is damaged. Nothing was changed.` Opening a backup file does not check
  the live key: the restore reads the backup's own row.
- **One pass, four uses:** first encryption, key replacement, lost key, restore. It reads the raw column text in
  one transaction, from one key (or none) to another, all or nothing. It also runs the cleanup of old delivery
  errors that quote an address, and fails if that cleanup fails. After a lost key it marks every value that still
  reads as encrypted and that the new key does not open, also a typed text at a plain place that only looks like
  one, and it fails the unfinished tasks and takes their passwords out.
- **Nobody else writes.** At a start the pass runs before that server puts itself on the server list (a restore
  runs it while it prepares the restored data, see Restore). On PostgreSQL and MySQL it is one transaction (read
  committed on PostgreSQL) that first locks the `server_requirement` row, which a server needs in order to join the list, then reads the key row again and then
  the list. Where the list holds a running server, the pass gives the lock up and tries again later. Every start
  reads the key row again once it is on the list, before it reads or writes anything encrypted and before it
  serves; if its key does not match, it takes itself off the list and stops with the wrong-key text. So a server
  is either on the list before the pass reads it, or joins after the commit and sees the new key row, and of two
  passes the second finds the work done. While a server is listed it logs
  `Waiting for a running server to stop before the stored passwords are encrypted`, and after 15 minutes it ends:
  `A server is still running on this database. No stored password was changed. Stop every server, then start this
  one.` A pass writes in MySQL's strict mode, whatever the server is set to: a value that does not fit fails.
  The pass reads each value and the key row back before it commits; where one is not as written it ends with
  `A stored password could not be written. No stored password was changed.` and names the table and column.
  On SQLite the pass needs the exclusive file lock, also for a database named with a `file:` address; what a
  restore refuses for such an address does not change. A server with a key takes it exclusively where no other
  program holds it, and shares it as soon as no pass and no cleanup is due, before the upgrade; where the table is
  missing and a step is still to run, it shares it after the pass. The change of lock is not one step, so a server
  stops where the file was replaced meanwhile. Where a pass is due and another program has the database open:
  `Another program has this database open, so the stored passwords cannot be encrypted. No stored password was
  changed. Stop every other shelly-manager program, then start again. The lock file is <file>.` Where another program holds the
  lock exclusively, no program starts: `a restore or a key change is running on this database: start again when it
  has ended`. With a key, a server that cannot take the lock does not start, and says which file; without a key it
  warns.
- **A server that was away.** With each renewal of its list entry (every 5 seconds) a server reads the key row.
  If its key does not match, it stops with the wrong-key text. It also stops where the row it started with is
  gone (`The encryption key row of this database is gone. This server stops.`), and where a row comes while it
  runs (with the right key: `This database was encrypted while this server ran: start it again.`). From then on
  it writes nothing to the database, takes itself off the list, finishes as at a stop signal and ends with a
  failure status. A send that was under way does not end as applied: the device stays pending, as after a killed server. No renewal and no
  answer changes nothing, as today. What is left: a server that was paused for over a minute and wakes after a key change can write,
  readable or with the old key, until a renewal of its list entry gets an answer, normally within 5 seconds. A
  request that such a server had open during the pass can write after it too, with the old state. Both are one
  more reason to stop every server first.
- **Database comparisons.** With a new random nonce at each write, SQL cannot compare a stored text. Recompute,
  rollback and apply therefore lock the device's row, read it, compare the readable text and then write, in one
  transaction. The comparison is byte exact, on MySQL too; an edit in between gives "changed" and is never
  overwritten, except that recompute and rollback count a row which already holds what they wanted as done. Apply
  counts a matching row as done, also where nothing changes. SQLite has no row lock: there a transaction that
  reads and then writes can be refused when another write came in between, and it is then repeated. The other
  conditions on these columns only ask whether a value is empty or `NULL`.

## The key

- 32 random bytes in base64, read like the admin key: `..._ENCRYPTION_KEY` or `_FILE`. It is masked
  on the configuration page. The restore command and other tools that open the database need it; agents do not.
- **Templates cannot read the server's own settings.** A configuration template that reads a name starting with
  `SHELLY_`, `_FILE` forms included, through `env`, `envOr` or `expandenv`, is refused when it is applied, not
  when it is saved, and nothing is stored: `The template reads SHELLY_<name>, a setting of this server. A
  template cannot read it.` The rule goes by name, so keep other secrets out of the server's environment.
- **Kubernetes:** a Secret with the entry `encryption-key`, and `encryption-key-old` while a key is replaced or
  given up. The ResourceSet install takes its name as `encryptionKeySecret`. The plain manifests and the restore
  Job name it `shelly-manager-encryption` and take both entries with `optional: true`, so that the server itself
  says what is missing. Compose and systemd take the key as one line beside the admin key; `_FILE` stays usable.
- **Older servers.** An older server reads, writes and sends nothing encrypted: the upgrade step states that it
  `needs` this version, so the new server waits while an older one runs, and changes nothing. The ResourceSet
  uses a rolling update on PostgreSQL and MySQL: there the new pod waits and gives up while the old one keeps
  serving. So the upgrade notes say: stop, upgrade, start. A server older than the server list or the file lock
  is not seen, and neither is a server of an earlier release on a `file:` address: stop every server.

## Database upgrade and way back

- A new numbered step creates `encryption_key`, widens on MySQL every encrypted
  column that is narrower to `LONGTEXT` (base64 adds a third), and needs itself. It encrypts nothing; the pass
  does, at a start that has a key and finds no key row. The pass is all or nothing: an interrupted one has changed
  nothing, or, where only the answer to its commit was lost, is done, and the next start goes on from either. MySQL commits each change of a table, so there an interrupted step runs again.
- After a pass on SQLite the server runs `VACUUM` and empties the write-ahead file; the "cleanup owed" mark stays
  until that succeeded, and a later server start tries again. Where the journal mode is neither `WAL` nor `DELETE`,
  pass and cleanup run in `DELETE` and then set the configured mode again: with a journal in memory or none a
  killed pass stays half done, and a journal that is kept holds what was there before. One limit: with
  `locking_mode=EXCLUSIVE` in the database address, the journal holds the old text until the server stops.
- A sealed value that somebody copied to another value of a sealed column is sealed again, so a replaced key
  does not open it. The pass reads values, not member names, and no other column.
- **Way back:** an older version refuses this database, so make a backup before the upgrade. Going back: stop,
  move the upgraded database aside, and apply that backup with the older version's own `restore` command
  (v0.7.0-beta.1 or later). On
  PostgreSQL and MySQL load the dump into an empty database. The key plays no part. The server makes no readable
  copy.
- **Backups** copy columns as stored, so they hold encrypted values, and the key row. A backup without passwords
  holds neither.
- **Restore.** On SQLite the whole file replaces the live one, key row included, so one preparation step sits
  inside `restore.Stage`; the page, the command and the restore Job all pass through it. PostgreSQL and MySQL run
  it on the unpacked copy.
  - The step changes a backup only on a database with the key table. The check on the Backups page and
    the upload say `other_key`; they do not prepare. The restore request takes `old_key` or
    `without_passwords`.
  - A restore without the passwords does not name the places that need one typed again; the notice on the
    Devices page lists them.
  - A saved value that the server's key does not open is no password to keep: the place is named.
  - Where the key is replaced between staging and the next start, a start with the old key in
    `..._OLD` applies the restore. A start with the new key alone refuses and rolls nothing back: the
    restored database is live and the previous one lies beside it.
  - On PostgreSQL and MySQL the private copy is upgraded as it is opened, before its key is checked.
  - The restore command takes the key and the old key from their settings, and `--without-passwords`.
    It reads the present database without writing to it; one that cannot be read counts as none, and
    the command says so. That includes one left with a hot rollback journal, so it is replaced also
    where it was encrypted and no key is set; it is kept as `.pre-restore` with its journal. With no
    database, only a backup that has a key row is changed. A repeated command is known by what it
    was given, because encrypting gives other bytes at every run.
- **Stored export files** are encrypted whole, except a backup that this server wrote itself, which is encrypted
  inside. A file that is encrypted whole says so in its first line, with the id of its key and whether it holds
  passwords. An upload that the database keeps is encrypted as it is stored; SQLite keeps an upload as a file
  beside its backups, as it was given. The pass at the first key encrypts every file that the database holds, the
  server's own backups too, so without the key they are gone with everything in them. With a replaced key it
  encrypts those files again. After a lost key they stay, and a download or restore says which key they need.
- Without a key row, on PostgreSQL and MySQL an uploaded backup stays readable in `export_contents`.

## What stays readable

- The server's memory, and what it hands out on request: a backup made with passwords, a devices file with
  passwords, a task's password to its agent.
- A copy of the database together with the key.
- Old text until it is overwritten: PostgreSQL free space, MySQL redo and binary logs, filesystem snapshots, the
  SQLite `-wal` file and the `.pre-restore` copy that a restore keeps.
- The temporary copy that a killed restore leaves behind, where the backup in it was readable.
- Backup and export files on disk from before the upgrade, and an old backup uploaded to a SQLite installation:
  the file is kept as it was given.
- Tokens inside other addresses (path or query), Wi-Fi names, login names, addresses and free text. Of these, a
  text with an `@` in an encrypted column is encrypted. Error texts from an agent are free text: they stay
  readable, cut to a maximum length (`provisioning_sessions.scan_problem`, `provisioning_session_devices.reason`).
- The server's own secrets (database, mail, router): they are not in the database.
- Somebody who can write to the database can move one encrypted value to another row.

## Places that can hold a password, key or token

Paths are below `internal/`.

| Place | What, and form | Written by (main) | Read by (main) | Database compares it |
|---|---|---|---|---|
| `devices.settings` | device login; JSON | `database/manager.go`, `service/service.go`, `sync/devices_file_import.go` | `service/service.go`, `configuration/device_auth.go`, `sync/engine.go`, `sync/devices_file.go` | no |
| `devices.overrides` | Wi-Fi, broker and login passwords; JSON | `configuration/repository.go`, `sync/devices_file_import.go` | `configuration/repository.go`, `sync/devices_file.go` | no |
| `devices.desired_config` | same; JSON | `configuration/repository.go` | the same, `api/handlers_config_device.go` | no |
| `config_templates.config` | same; JSON | `configuration/repository.go`, `sync/devices_file_import.go` | `configuration/service.go`, `api/session_handlers.go`, `sync/devices_file.go` | `NULL` or not, in a migration |
| `config_templates.variables` | values under secret names; JSON | `sync/devices_file_import.go` | `sync/engine.go`, `sync/devices_file.go` | no |
| `device_configs.config` | what a device reported, or an imported desired configuration; JSON | `configuration/service.go`, `sync/devices_file_import.go` | `configuration/service.go` | no |
| `config_histories.old_config`, `new_config`, `changes` | readings and differences; JSON | `configuration/service.go` | history API | no |
| `desired_config_history.old_desired`, `new_desired` | masked when written; addresses with a login remain | `configuration/desired_history.go` | `api/handlers_config_rollback.go` | no |
| `drift_detection_runs.results` | differences; masked, older rows maybe not | `configuration/scheduler.go` | `configuration/drift_run.go`, `configuration/schedule_runs.go` | null or not |
| `drift_reports.devices`, `recommendations` | differences; recommended actions | `configuration/reporter.go` | `configuration/reporter.go` | no |
| `provisioning_tasks.config` | Wi-Fi and login password until the task ends; JSON | `database/session_store.go`, `api/provisioner_handlers.go` | `database/provisioner_store.go` | no |
| `provisioning_session_devices.choice` | typed Wi-Fi and login password; JSON | `database/session_choice.go` | `database/session_choice.go` | empty or not |
| `provisioner_agents.metadata` | whatever the agent sends; JSON | `api/provisioner_handlers.go` | agent list | no |
| `notification_channels.config` | webhook address, secret, headers; JSON | `notification/service.go` | delivery, `notification/config_secrets.go` | no |
| `notification_rules.device_filter` | stored as sent; JSON | `notification/handlers.go` | `notification/service.go` | no |
| `notification_histories.error` | old rows quote an address: removed by the pass, not encrypted | delivery | history page | `LIKE`, cleanup only |
| `export_contents.content` | stored export files; bytes | `sync/export_store.go`, `sync/export_upload.go` | `sync/export_store.go` | no |
| all other JSON columns | no secret expected; same rules | | | no |
| `resolution_requests`, `resolution_histories` values | no feature writes these tables | a restore copies their rows | a restore | no |

**No field for one:** `provisioner_agents.token_hash` and `websocket_keys.hash` (hashes), the agent's public key
and challenge, `discovered_devices`, `provisioning_sessions` (of a login only whether one is set), the history
texts of notifications, exports and imports, the waits for a device on a battery (of an answer only the one the
API gives, with its passwords masked), and the search, schedule, tag, upgrade and server tables. Free text among
them stays readable, see above. `provisioning_session_devices.claim` is a short-lived token of the server
itself; the database compares it, and it stays readable. **Left out:** the
GitOps and SMA exports, which ginsys/shelly-manager#1217 and ginsys/shelly-manager#1218 remove.

**Kept complete** by a test over the tables of `database/upgrade.go` and `configuration.Models()`: each text,
byte, JSON and map column is encrypted or listed with a reason, and every JSON column is encrypted. A second test
reads the source for reads that go around these fields.

## Build steps

Each is one pull request. Step 1 is right without any encryption and can be merged and tried alone. The
encryption of steps 2 to 5 acts only on a database with a key row, which only step 6 creates. The template rule
of step 2 applies at once.

| # | Step | Tests that fail first |
|---|---|---|
| 1 | Done. Apply, recompute and rollback compare a device's text after a locked read, not in the SQL condition. | Two writers on SQLite: one gets "changed" or is repeated, none is lost; on MySQL a text that differs only in letter case is a change. |
| 2 | `database/seal`: format, rules, serializer on the listed columns; the database copy (`database/copy.go`) keeps the stored text; templates refuse `SHELLY_` names. | A template that reads a `SHELLY_` name is refused and stores nothing; reading gives back byte for byte; the column test. |
| 3a | Done. The refusal to send. | A lost password is never sent. |
| 3b | Key reading, key row, start check. | A start with a wrong key writes no stored data; a file left in write-ahead mode stays byte for byte the same. |
| 3c | Done. The pass with replace, lost and the lost mark, exclusion of other servers. | An interrupted pass changes no byte; after a kill that follows the commit the cleanup still happens; a server with the old key that waits to join the list while the pass works reads the new key row and stops. |
| 4 | Restore: the preparation step, the check at upload and preview, the **Old key** field and buttons, the command and the Job. | A compressed backup of another key restores through the page and the command, with and without the old key. |
| 5 | Done. The notice on the Devices page, the refusal texts, and a lost value shown as not saved on the Settings tab, the template page and the channel page. | The list shrinks when a password is saved. |
| 6 | Done. Switch on: the upgrade step, writing with the callback, the first pass, `VACUUM`, the key rule, install files, guides. | A known word written to every place is in no column; the login save stores none; the tests of apply, recompute, rollback, session and import pass with a key set; upgrade, interrupted upgrade and two starting servers on SQLite, PostgreSQL and MySQL; a server of the release before, started on the encrypted database, refuses and changes no row. |

To settle in the build: the option of the restore command; the exact paths of the
action addresses a device reports; how the test of step 6 gets the server of the release before; whether a start
with the right key also encrypts a value that it finds readable in a listed column, which reads every such column
at each start (measure that first).

## Also decided

- One key for everything, stored export files included.
- The server writes no key to a file and the configuration page takes none.
- The key is replaced by two settings at a start, not by a new command. Old backups are not rewritten.
- Hidden action addresses stay hidden in the database, so a lost key loses them.
- A token in another address stays readable, and the guide says so.
- The ResourceSet keeps its rolling update on PostgreSQL and MySQL; the upgrade notes say to stop first.

Related: ginsys/shelly-manager#1216 (passwords in exported files) can use the package and key for single values,
a backup without passwords (ginsys/shelly-manager#1219, `database.RemovePasswords`) removes exactly the values
these rules find, and what already stands as lost, and
ginsys/shelly-manager#1201 (settings on the Admin page) may show whether a key is set and its `<id>`, never the
key. A later outside key service only has to hand over 32 bytes. Who may log in is not part of this design.
