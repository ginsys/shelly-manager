Changed
- Exports are kept in the database (up to 32 MiB each, 30 days, the newest 50), so every server on
  it can download and delete them. An SMA, JSON or YAML export leaves a file on the server only if
  `output_path` is set, a later read of an export or an import comes from its history record (the
  change list of an import is only in the answer to the import), and deleting an unknown export
  answers 404. Fixes ginsys/shelly-manager#956.
