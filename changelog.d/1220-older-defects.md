Fixed
- The request log no longer holds the `Referer` header, which can carry a login or a token. The Backups
  page no longer says that a restore is staged when a proxy's page answered instead of the server. Refs
  ginsys/shelly-manager#1220.
