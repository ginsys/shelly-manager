Added
- The server can speak HTTPS from `server.tls.cert_file` and `server.tls.key_file` and picks up a renewed
  pair without a restart; `/livez` answers without asking the database. A stop now always takes no new
  connection and finishes the running requests (at most 5 minutes 30 seconds; a second signal ends at
  once), and a wrong `security.trusted_proxies` entry is named in a warning at start. Refs
  ginsys/shelly-manager#957.
