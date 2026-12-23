Fixed
- A running server on PostgreSQL no longer fails a read after a newer server adds a column: every
  read now names its columns. A server of an earlier release still fails one read per connection and
  statement. Refs ginsys/shelly-manager#955.
