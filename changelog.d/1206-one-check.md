Changed
- One **Scheduled check** of all devices on the Admin page takes the place of the drift schedules and their page. At
  the upgrade the oldest schedule that is switched on becomes that check, with its time, and now checks every device
  that has saved settings; its name and device choice and the other schedules are no longer used. It stays on only where
  a switched-on schedule has run and the time it was next due is still to come or at most 7 days past, also after putting
  back an older backup. The routes under `/api/v1/config/drift-schedules` and `/drift-scheduler` are gone, and
  `drift.scheduler_enabled` now defaults to true. Fixes ginsys/shelly-manager#1206.
