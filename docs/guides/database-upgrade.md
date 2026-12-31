# Upgrading an existing database

## How the upgrade runs

A server upgrades the database when it starts, and so does every command that opens the database. The
upgrade is one list of numbered steps. The database records each finished step in the `schema_steps`
table. A start on a database with all steps recorded takes no upgrade lock and leaves the schema as it
is.

- **Several servers can start together.** One of them takes a database lock and runs the steps. The
  others wait and then find them done. SQLite has no such lock: there each step holds the write lock of
  the database.
- **An interrupted upgrade continues at the next start.** A step that has no record runs again. On
  SQLite and PostgreSQL a stopped step is undone as a whole. MySQL cannot undo a schema change, so there
  the step runs again over the part that was done.
- **A failed step stops the start** and the error names the step. No action on the record is needed:
  fix the cause and start again.
- **A server that loses the database connection that holds the lock stops its start.** Start it again.
- **Table locks are waited for briefly** (500 ms on PostgreSQL, 1 s on MySQL), so that requests of a
  running server do not queue behind the upgrade. The step is then undone or repeated later. The log
  says every 10 seconds what the start waits for. After 15 minutes of waiting in total the start fails.
- **A statement that gets no answer ends the start** on PostgreSQL and MySQL; the error says
  `not finished after` and the limit, except for the statement that takes the upgrade lock, where it
  says `failed to take the upgrade lock`. One try of a step, and the record of which servers may use
  the database, has 15 minutes. The statements that take the upgrade lock, create or read the step
  record, list the connections of older servers or end a connection have 10 seconds. Look for what
  holds the statement up, for example an open transaction or a database server that no longer
  answers, then start again: a step that has no record runs again. The first read of the step record
  is the exception: after 5 seconds without an answer the start goes on to the upgrade lock.
- **SQLite** switches foreign key enforcement off for the duration of a step and fails the step if it
  left a new broken reference. References that were broken before stay as they are. A table whose
  references SQLite cannot check (its key is wrong) is not checked; the log names it.

**For the first upgrade to a release with this list, stop the old server first.** An older server does
not take the upgrade lock and changes the schema at its own start.

## Which servers may use the database

Every running server has a row in the `running_servers` table with the highest step it knows. It
renews the row every 5 seconds; the row counts for 60 seconds after the last renewal. The database's
clock measures both. A server that stops cleanly removes its row, so a newer server does not wait
for it.

A step that an older server cannot work with does this:

1. It waits until no server below the step's need has a live row. The log names those servers. They
   keep running and keep the database as it was. After 15 minutes of waiting the start fails.
2. It records the need in `server_requirement`. From then on an older server is refused: it does not
   start, its `/readyz` answers 503, and on PostgreSQL and MySQL it gets no new connection.
3. It ends the connections that older servers still hold to this database, for example of a server
   that lost the network and returns later. Then the step runs.

A step that only adds does none of this, and older servers go on.

**Use one database user for all servers of a database.** Ending connections needs no further right
then. On PostgreSQL a connection of another user needs the role `pg_signal_backend`; without it the
start fails and says so.

**On MySQL all servers of a database must use the same MySQL user during an upgrade.** The upgrade
sees only the connections of its own user. A running server of another user is still in the server
list, so the upgrade waits for it. A server of another user that was cut off from the network is not
ended: it can still write when it returns.

Shelly Manager tags its connections so that a step can find them. On PostgreSQL it sets
`application_name` to `shelly-manager/<step>`; a value you give there is replaced. On MySQL and
MariaDB each connection holds the named lock `sm-conn:<connection id>:<step>`. There it also switches
autocommit on for each connection; an `autocommit` value you give in the DSN or set on the server is
replaced.

A server from before this list (release v0.7.0-beta.0 and earlier) has no row and no tag, so no step
can see it.

### MySQL: ids that compare without case

The provisioner tables need the collation `utf8mb4_0900_bin` (MySQL 8.0.17 or later). Step 1 converts
them. A server that was older then, and has the collation now, logs a warning at every start and does
not convert. Stop the servers and run:

```sql
ALTER TABLE provisioner_agents CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin;
ALTER TABLE provisioning_tasks CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin;
```

## Devices without a MAC address

Step 5 lets several devices be stored without a MAC address. It changes only the `mac` column of
`devices` and its index; on SQLite the column moves to the end of the table. On SQLite an index or
view that you added on that column makes the step fail: drop it, start the server, and create it again.

An older server goes on working on the upgraded database, and it can edit the devices without a MAC
address. As before this release, it stores only one empty MAC address of its own: after one add
without a MAC address, or one save that sends an empty `mac`, the next one answers 409.

## One form for a MAC address

Step 6 writes every stored MAC address as 12 hexadecimal digits in upper case, however it was typed.
A text that is not a MAC address stays as it is. Where two rows turn out to be one device, both stay
as they were, and the start logs `Two devices have one MAC address. Both are kept; delete one of them`
with their ids (`device_id` and `other_id`).

Where step 6 could not rewrite a row, for example because an older server changed it in that moment,
the start logs `The MAC address of a device was not rewritten` with its `device_id`. A search does not
match a MAC address in a typed form, so it can add that device a second time. Open the device; where
its MAC address is not 12 hexadecimal digits in upper case without separators, write it that way with
`PUT /api/v1/devices/{id}` and the body `{"mac": "AABBCCDDEEFF"}`, where `{id}` is the `device_id`
of the log line. Sending the stored text back unchanged does not change the MAC address. Where a
search has already added the second record, this request answers 409: delete one of the two first.

An older server goes on working on the upgraded database. It finds a rewritten row by the new text
only, so its import of an archive that holds a typed form no longer finds that device. A MAC address
that it stores as typed after the upgrade is found by that exact text only. Step 6 keeps no copy of
the typed text: to go back to it, restore a backup.

A custom export template that prints the stored address, such as `{{.Device.MAC}}`, now gets it
without separators where it had colons. For a fixed form use `macColon`, `macDash` or `macNone`, for
example `{{.Device.MAC | macColon}}`.

## A provisioning session that asks

An older server goes on working on the upgraded database. It knows nothing of **Ask before each device**:
where it hands out the work of such a session, during a rolling update or after a rollback, it ends the session
with "There is no such template." and sets no device up. Where a device of that session then reads "a backup was
put back since this setup", assign its template and send the settings from the page of the device. During a
rolling update the older server cannot start a session that asks, and the page says so.

**Change for this device** waits until every server has it: while an older one runs, **Set up** with something typed
is refused, and a plain **Set up** works. After a rollback, a device that still waits with typed values is set up
with the values of the template, and what you typed can stay in the database.

A newer server starts no session that reserves addresses on the router while an older server runs. A start that
reaches the older server starts a session that reserves nothing, and its answer has no `reserve`. An older server
that starts during a session that reserves knows nothing of it: it lets a device whose report it answers go on at
once, also where a newer server still saves the address. The session then shows the address as reserved, although
the device can have joined before: restart the device to get it.

## The repair of legacy schemas

Step 1 repairs legacy schemas before GORM's AutoMigrate runs.
AutoMigrate cannot add a `NOT NULL` column to a table that already holds rows —
SQLite refuses the `ALTER` outright and PostgreSQL rejects the NULLs it would
create — so the server would otherwise abort on upgrade:

```
ALTER TABLE `config_templates` ADD `scope` text NOT NULL
→ SQL logic error: Cannot add a NOT NULL column with default value NULL (1)
ERROR Database migration failed  models=15
ERROR Failed to initialize database
```

A fresh database was never affected: `CREATE TABLE` carries the constraints
itself. This only ever bit databases created before a column was added.

## What the startup check does

For `config_templates`:

1. **Preflight (read-only).** Every row is classified, and nothing is written.
   If any row cannot be resolved the server refuses to start and lists **all**
   offending templates at once.
2. **Data phase (one transaction).** Missing columns are added nullable and
   without a default, and each row is given the scope the preflight decided on.
3. **Constraint phase.** `scope` and `config` are tightened to `NOT NULL`, each
   only if it is actually still nullable.

The check is idempotent: on an already-migrated database it does nothing.

### How a missing scope is inferred

The scope is derived from the legacy `device_type` column, and the rule can only
preserve or narrow which devices a template applies to — never widen it:

| legacy `device_type` | resulting scope |
|---|---|
| exactly `all` | `global` |
| any other non-empty value (`SHSW-1`, `SHPLG-S`, …) | `device_type` |
| empty or `NULL` | **startup aborts** |

`all` was the only wildcard the legacy matcher understood, and it matched
case-sensitively — so `All` is treated as a concrete device type, not a
wildcard. An empty `device_type` matched no device at all; mapping it to
`global` would silently turn an unusable template into a fleet-wide one, which
is why it is reported instead of guessed.

## When startup refuses

The error names every row that needs attention, with the reason:

```
config_templates cannot be migrated: 2 template(s) need manual resolution before startup
  - id=3 name="legacy-template": scope is missing and device_type is empty, so the intended scope is ambiguous
  - id=7 name="broken": config is NULL, but the schema requires a value
```

Resolve each row and restart. The database is left untouched, so you can open it
immediately and repair it in place.

| Reported reason | What to do |
|---|---|
| `device_type is empty` | Set `device_type` to `all` for a fleet-wide template, or to the device type the template was written for. |
| `config is NULL` | Give the template a config document, or delete the row. It is never filled in with `{}` automatically — fabricating a template body is worse than refusing to guess. |
| `scope "…" is invalid` | The scope must be `global`, `group` or `device_type`. Older API clients could store anything, including an empty string. |
| `device_type required when scope is 'device_type'` | Give the template a concrete `device_type`, or change its scope. |
| `config column is missing` | The column cannot be reconstructed. Restore from a backup, or drop the rows. |

Example repair with the SQLite CLI:

```sql
-- inspect what the migration is complaining about
SELECT id, name, device_type, config FROM config_templates;

-- a template meant for every device
UPDATE config_templates SET device_type = 'all' WHERE id = 3;

-- a template meant for one device type
UPDATE config_templates SET device_type = 'SHSW-1' WHERE id = 3;

-- or drop a row that is no longer wanted
DELETE FROM config_templates WHERE id = 7;
```

The API can no longer create these rows: `POST /api/v1/config/templates/new`
rejects an invalid scope with a `400`, and an update keeps the stored scope.

## What is guaranteed if something fails

The repair is not atomic as a whole — the constraint phase necessarily runs
after the data transaction commits:

- **Preflight failure** — nothing is written at all.
- **Data-phase failure** — SQLite and PostgreSQL roll the transaction back.
  MySQL commits DDL implicitly, so it may keep a nullable column.
- **Constraint-phase failure** — one constraint may already be applied while the
  other is not.
- **A later AutoMigrate failure** leaves the completed repair in place.

Step 1 runs in one transaction on SQLite and PostgreSQL, so there a failure
undoes the repair as well. In every case the next startup resumes safely from
wherever the previous one stopped.

## Provider notes

- **SQLite** — tightening a constraint rebuilds the table (that is how SQLite
  works). Indexes the application declares are recreated immediately afterwards;
  indexes you added by hand are not, so re-create them after an upgrade that
  changes constraints.
- **PostgreSQL / MySQL** — connecting to either was broken before this release
  (`failed to ping database: not connected to database`), so there are no
  long-lived installations to upgrade. MySQL additionally could not migrate the
  schema at all: `TEXT` columns cannot carry a `DEFAULT`, and indexed string
  columns need a bounded length. Both are fixed; indexed string columns are now
  `varchar(191)`, the largest utf8mb4 prefix that fits MySQL's 767-byte index
  limit.

## Verifying an upgrade

```bash
# point the server at the database explicitly; SHELLY_DATABASE_DSN overrides
# both database.dsn and database.path from the config file
SHELLY_DATABASE_DSN=/path/to/shelly.db ./shelly-manager server
```

The `database` field of the `Shelly Manager initialized` log entry, and the
`Database:` line on stdout, name the database the server actually opened;
check it before trusting the result.

A successful repair logs one line with what it did:

```
Repaired legacy config_templates schema  scope_column_added=true config_column_added=false
  rows_backfilled_global=2 rows_backfilled_device_type=5
  scope_constraint_tightened=true config_constraint_tightened=true
```
