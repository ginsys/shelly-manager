Changed
- A database upgrade on PostgreSQL or MySQL no longer waits without a limit: a step ends after 15
  minutes, and a server that stops cleanly leaves the list of running servers, so a newer server does
  not wait for it. Refs ginsys/shelly-manager#955.
