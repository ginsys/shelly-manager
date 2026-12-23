Changed
- **`POST /api/v1/provisioning/bulk` is removed, and a task of an unknown type is refused with `400`.** Update
  server and agent together: an older agent refuses the new task. The agent asks a device which generation it is,
  sends the Wi-Fi settings last, sends a first generation device form requests, and switches its cloud on only
  when asked. Refs ginsys/shelly-manager#961.
