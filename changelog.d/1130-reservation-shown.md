Changed
- The device page and the device list show the address that the router reserves for a device. The answer
  of `GET /api/v1/dhcp/reservations` has another form: `data` was a list that was always empty and now
  holds `configured` and `reservations`. On Kubernetes, set the router with `routerSecret` and
  `settings.router`. Fixes ginsys/shelly-manager#1130.
