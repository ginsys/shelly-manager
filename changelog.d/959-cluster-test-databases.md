Added
- The cluster test for developers also runs with PostgreSQL, external or created
  by CloudNativePG, and with MySQL, and upgrades them under load
  (`go run ./test/cluster --db postgres|cnpg|mysql`). Refs ginsys/shelly-manager#959.
