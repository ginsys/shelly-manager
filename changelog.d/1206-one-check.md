Changed
- One **Scheduled check** of all devices on the Admin page takes the place of the drift schedules and their page. At
  the upgrade the oldest schedule that is switched on becomes that check, with its time, and now checks every device;
  its name and device choice and the other schedules are no longer used. It stays on only where a switched-on schedule
  has run and was next due at most 7 days before the upgrade, also after putting back an older backup. The routes under
  `/api/v1/config/drift-schedules` and `/drift-scheduler` are gone, and `drift.scheduler_enabled` now defaults to true.
  Fixes ginsys/shelly-manager#1206.
