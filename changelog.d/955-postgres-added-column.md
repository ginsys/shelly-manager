Fixed
- A running server on PostgreSQL no longer fails a read after a newer server adds a column. Each
  statement now takes one more round trip to the database, unless the DSN sets
  `default_query_exec_mode`. Refs ginsys/shelly-manager#955.
