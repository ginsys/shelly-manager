Changed
- The database upgrade is one list of numbered steps, recorded in the `schema_steps` table and run
  under one database lock. Several servers can start together, an interrupted upgrade continues at the
  next start, and a failed step stops the start. Stop the old server before the first upgrade to this
  release. Refs ginsys/shelly-manager#955.
