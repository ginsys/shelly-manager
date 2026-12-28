Security
- The PostgreSQL driver is updated to pgx 5.14.0. With `sslmode=verify-ca` and no root certificate
  configured (`sslrootcert`, `PGSSLROOTCERT`, `~/.postgresql/root.crt` or a service file), it now also
  checks that the database's certificate is for the host name you connect to (GHSA-w722-7wvf-5whx).
  A connection that worked before can be refused: set `sslrootcert`, or connect with a name that the
  certificate holds. Refs ginsys/shelly-manager#1099.
