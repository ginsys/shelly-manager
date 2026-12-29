Added
- A run of a drift schedule shows what it found: the list says how many devices were in sync, drifted
  or could not be checked, and an opened run lists the drifted devices with their settings and the
  devices that could not be checked. The run stores what it reads, so the device list counts it too.
  A login typed in front of the MQTT server address is masked there as well.
  Fixes ginsys/shelly-manager#1113.
