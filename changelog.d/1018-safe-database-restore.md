Fixed
- The Kubernetes guide restores a PostgreSQL or MySQL database into a new one first, so a load that
  fails leaves the old one. Its MySQL backup command changed too: it has `--set-gtid-purged=OFF`, which
  a server with GTIDs needs. Fixes ginsys/shelly-manager#1018.
