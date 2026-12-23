Fixed
- A write that PostgreSQL or MySQL ends because of a lock, for example while a newer server upgrades
  the database, is tried again instead of failing at once. Refs ginsys/shelly-manager#955.
