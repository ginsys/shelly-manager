Security
- The live metrics connection (`/metrics/ws`) no longer takes the admin key as `?token=`, so the key is
  not part of an address that a gateway can log. A browser asks `POST /api/v1/metrics/ws-key` for a key
  that opens one connection within 30 seconds and passes it as `?key=`; a client that can set headers
  still sends `Authorization: Bearer <admin key>`. The database upgrade adds one table. Refs
  ginsys/shelly-manager#957.
