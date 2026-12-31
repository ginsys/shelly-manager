Removed
- The old JSON, YAML and OPNsense firewall alias exports and the import history are gone from the
  server, with their API routes, the plugin list and schemas, and the list **Older JSON and YAML
  exports** on the Backups page. Download an older export that you want to keep before you update; the
  file with devices and templates holds more. Backups and the address reservations of an OPNsense
  router stay. The setting `sync.import_base_dir` has no effect any more. A stored device or template
  value that the server cannot read no longer makes a backup fail. Fixes ginsys/shelly-manager#1216.
