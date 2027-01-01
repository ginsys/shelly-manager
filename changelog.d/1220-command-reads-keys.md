Changed
- `shelly-manager restore` now reads the encryption key settings. With a key that is not 32 bytes in
  base64, or a key file that it has to read and cannot, it stops and restores nothing, as a server
  start does. Refs ginsys/shelly-manager#1220.
