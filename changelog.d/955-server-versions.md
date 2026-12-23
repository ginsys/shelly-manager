Changed
- The database records which servers run on it. A later upgrade step that an older server cannot work
  with waits for that server to stop, and then refuses it: it does not start, is not ready and gets no
  database connection. Use one database user for all servers; on MySQL this is required during an
  upgrade. On MySQL and MariaDB every connection now runs with autocommit on, whatever the DSN or the
  server says. Refs ginsys/shelly-manager#955.
