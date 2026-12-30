Added
- **Reserve an address** on the page of a device makes its reservation on the router, or changes the one
  that exists after you confirm. Saving then tries to put it into effect, which restarts the DHCP service of the
  router for a moment and applies what somebody saved there and did not apply yet. The router's key must be
  able to save. The API has `GET` and `PUT /api/v1/devices/{id}/reservation` and
  `POST /api/v1/dhcp/router/apply`. Where the server has no router, the page of a device no longer shows a
  **Reservation** line. Fixes ginsys/shelly-manager#1134.
