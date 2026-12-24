Fixed
- A MySQL DSN without `parseTime`, as the documents write it, no longer makes
  the server fail to read time columns: `parseTime=true` is now a default.
  Refs ginsys/shelly-manager#959.
