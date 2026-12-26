Changed
- Reading a device's configuration adds a history entry only when a setting changed, not for its
  clock, its counters or whether a relay is on. A saved typed configuration now has the status
  "pending", as it did not come from the device. The typed configuration of a first-generation plug
  or dimmer now holds its light settings, so "Create template from this import" and the common
  settings offer them. Refs ginsys/shelly-manager#1061.
