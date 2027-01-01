Added
- With an encryption key set (`SHELLY_SECURITY_ENCRYPTION_KEY`), a server start encrypts the saved
  passwords. Keep a copy of the key outside the server: without it they cannot be read. All servers of one
  database must run this version or a newer one. The server needs up to 768 MiB of memory for it. Refs
  ginsys/shelly-manager#1220.
