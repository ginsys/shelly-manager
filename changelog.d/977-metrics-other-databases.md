Fixed
- Live metrics on PostgreSQL and MySQL showed zero drift and zero notifications. A count that fails
  now answers with an error and a log line, not with zero. Fixes ginsys/shelly-manager#977.
