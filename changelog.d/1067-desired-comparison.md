Added
- `GET /devices/{id}/desired-config` also returns `comparison`: for every setting, what is set for
  the device, what its last stored reading holds, and whether the two agree, judged as verify judges
  them. It contacts no device and carries no password. Refs ginsys/shelly-manager#1067.
