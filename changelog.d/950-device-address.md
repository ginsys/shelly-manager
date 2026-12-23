Fixed
- `POST /api/v1/devices` and `PUT /api/v1/devices/{id}` refuse a new device address that is not an
  IPv4 address, a host name or a bracketed IPv6 address in colon-hex form, each with an optional
  `:port`. Fixes ginsys/shelly-manager#950.
