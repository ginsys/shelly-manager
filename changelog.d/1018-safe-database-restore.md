Fixed
- The Kubernetes guide restores a PostgreSQL or MySQL database into a new one first, so a load that
  fails leaves the old one. Its MySQL backup command changed too: with `--set-gtid-purged=OFF`, a server
  with GTIDs takes the dump back. Fixes ginsys/shelly-manager#1018.
