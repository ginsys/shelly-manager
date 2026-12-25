Fixed
- A second device added by hand without a MAC address is no longer refused. A search that finds a
  Shelly at the address of such a device now fills in its MAC address, and the device keeps its name
  and saved login. The database upgrade changes the `mac` column. Fixes ginsys/shelly-manager#1023.
