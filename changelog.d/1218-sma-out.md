Removed
- The SMA archive: the export, its page controls, its routes and the SMA
  check form on Import History. An SMA file can no longer be imported, and
  v0.7.0-beta.7 is the last version that can read one. A database backup
  holds all data of Shelly Manager; with PostgreSQL or MySQL it leaves out
  stored export files and their entries. An SMA export already in Export
  History can still be deleted, and downloaded while the server has its copy
  or its file. Fixes ginsys/shelly-manager#1218.
