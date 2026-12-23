Fixed
- Both edit windows of the web UI erased stored data on save; v0.7.0-beta.0 has this fault. A save on
  the device detail page erased the address, MAC address, type, firmware version and status. A save
  in the device list erased firmware version and status and replaced the settings with defaults,
  so the stored login and model were lost. An update now keeps every field that the request leaves
  out. A network scan does not refill a device whose MAC address was erased: it adds a second one.
  Enter the address and MAC address on the old entry first, and enter a lost login again. Refs
  ginsys/shelly-manager#950.
