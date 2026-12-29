Changed
- A search for devices, a check of all devices, a read of one device and Bulk Import try the login of
  the base template on a device that asks for one, and the configured login only where no base
  template holds a login. Fixes ginsys/shelly-manager#1125.
