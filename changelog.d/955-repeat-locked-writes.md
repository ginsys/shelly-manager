Fixed
- A transaction that PostgreSQL or MySQL ends because of a lock, for example while a newer server
  upgrades the database, is tried again instead of failing at once, and so is the save of a device's
  login. A device update with `PUT /api/v1/devices/{id}` that changes the login is not tried again.
  Refs ginsys/shelly-manager#955.
