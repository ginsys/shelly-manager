Fixed
- A renewed CA certificate of the PostgreSQL database is used for new connections without a restart
  of the server. A wrong certificate is now reported as such, also where another address of the same
  host name refuses the connection. Fixes ginsys/shelly-manager#1007.
