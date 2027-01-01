Changed
- `shelly-manager restore` now reads the encryption key settings. With a key that is not 32 random
  bytes in base64, or a key file that cannot be read, it stops and restores nothing, as a server
  start does. Refs ginsys/shelly-manager#1220.
