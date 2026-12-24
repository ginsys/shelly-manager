Fixed
- A restore into a SQLite database in memory, such as `:memory:?cache=shared`, is now refused.
  Before, the restore on the web page was accepted for it, although such a database has no file to
  restore. Refs ginsys/shelly-manager#955.
