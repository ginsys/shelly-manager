Changed
- On the Devices page, "Check now" contacts the ticked devices, and the Status column says "no answer"
  for one that did not answer. Bulk Import is gone from the page, since Check now makes the same read,
  and Drift Report is now called "Add to Drift Reports". `POST /api/v1/devices/check` takes
  `device_ids`, and refuses a body it cannot read. Fixes ginsys/shelly-manager#1169.
