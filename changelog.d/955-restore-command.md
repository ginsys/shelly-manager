Added
- `shelly-manager restore <backup file>` puts a backup into a SQLite database while the server is
  stopped, also when it cannot start. It keeps the present file as `.pre-restore` and refuses while a
  server or command of this release has the database open, which they show with a lock on
  `<database file>.lock`. A restore that is killed and run again no longer loses the kept copy, for
  the staged restore too. A database path that is a symbolic link is now refused by the staged
  restore as well. Refs ginsys/shelly-manager#955.
