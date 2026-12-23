Fixed
- Saving a device on its detail page erased its address, MAC address, type, firmware version and
  status, and an update without settings erased the stored device login. v0.7.0-beta.0 has this
  fault. An update now keeps every field that the request leaves out. A network scan does not refill
  an erased device: it adds a second one. Enter the address and MAC address on the old entry first,
  and enter a lost login again. Refs ginsys/shelly-manager#950.
