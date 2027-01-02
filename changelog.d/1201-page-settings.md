Added
- The Admin page can set the networks to search, the time a search waits for a device and the log
  level, where the configuration does not set them. A change needs no restart, every server of the
  database uses it, and it stays after a restart. In the shipped `configs/shelly-manager.yaml` these
  three settings are now commented out. Refs ginsys/shelly-manager#1201.
