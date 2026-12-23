Fixed
- An SMA import no longer stores a new or changed device address that the device routes would
  refuse, and answers an address that another device holds with a message that names both devices
  instead of an internal error. A forced import with an empty address keeps the stored one. Fixes
  ginsys/shelly-manager#952.
