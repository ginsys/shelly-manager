Added
- A setting `security.managed_deployment` for installations that are set up from outside: the server then
  needs an admin key, refuses run-time changes of that key and of metrics, allows no other web origin with
  an empty list, and needs MySQL 8.0.17 or later. A key of its own, `security.metrics_api_key`, for the
  Prometheus address. The web page shows why the server refused an action. Refs ginsys/shelly-manager#957.
