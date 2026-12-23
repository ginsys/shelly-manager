Fixed
- `POST` and `PUT /api/v1/devices` answer 400 to the settings text `null`; before, the request
  crashed. Refs ginsys/shelly-manager#950.
