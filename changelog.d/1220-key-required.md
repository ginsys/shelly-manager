Changed
- A managed installation (the systemd service, the server Compose file, the Kubernetes files) does not
  start without an encryption key. Before you upgrade, make one if you have none
  (`openssl rand -base64 32`), keep a copy outside the server, and set it as `SHELLY_SECURITY_ENCRYPTION_KEY` beside the admin key, on
  Kubernetes in the Secret `shelly-manager-encryption`. With Flux, add the parameter
  `encryptionKeySecret` in the same change as the new version. Refs ginsys/shelly-manager#1220.
