Fixed
- A device's login is sent only after the device at the stored address has shown the stored MAC
  address in a read without a login, so another device at that address gets none. A record with a
  login and no MAC address is refused until its MAC is set or a search fills it in. A device whose
  generation discovery corrects is read with the new protocol. Fixes ginsys/shelly-manager#1046 and
  ginsys/shelly-manager#1047.
