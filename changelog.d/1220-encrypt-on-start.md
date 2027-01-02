Added
- With an encryption key set (`SHELLY_SECURITY_ENCRYPTION_KEY`), a server start encrypts the saved
  passwords. Keep a copy of the key outside the server: without it they cannot be read. Give the server
  768 MiB of memory for it. Before you upgrade, stop every server and every running command. After the
  first start of this version, also without a key, do not run an earlier version on the database any
  more: v0.7.0-beta.1 and later refuse it, and v0.7.0-beta.0 does not notice. To go back with SQLite,
  move the upgraded database aside and restore your backup from before the upgrade with the earlier
  version's own `restore` command (v0.7.0-beta.1 or later); with PostgreSQL or MySQL, load your dump into an
  empty database.
  The install guides have the steps. Everything written after the backup is lost. Refs
  ginsys/shelly-manager#1220.
