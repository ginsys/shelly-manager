Added
- The server can search for devices by itself every 15 minutes, so that new devices and changed
  addresses appear without a button. It reads the settings of each device found. A device that asks
  for a login gets the stored one, or else that of the base template, or the configured one where no
  base template holds a login. The switch is on the Devices page: on for a new installation, off after
  an update of one that has devices or on which a search or a check ran. `discovery.automatic: false` takes it
  away. Fixes ginsys/shelly-manager#1126.
