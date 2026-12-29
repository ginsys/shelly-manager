Added
- The server can search for devices by itself every 15 minutes, so that new devices and changed
  addresses appear without a button. It reads the settings of each device found and sends the login of
  the base template to a device that asks for one. The switch is on the Devices page: on for a new
  installation, off after an update of one that has devices. `discovery.automatic: false` takes it
  away. Fixes ginsys/shelly-manager#1126.
