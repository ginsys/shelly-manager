Fixed
- A start on PostgreSQL (with its default settings) or MySQL no longer fails when a server of an
  earlier version adds a device while the database upgrade is rewriting the MAC address of that same
  device. Both rows are kept, the log names their ids, and the start goes on.
  Fixes ginsys/shelly-manager#1027.
