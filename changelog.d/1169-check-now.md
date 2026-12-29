Changed
- On the Devices page, "Check now" contacts the ticked devices, and the Status column says "no answer"
  for one that did not answer. It takes the place of Drift Report and Bulk Import: the card that records
  differences is now "Add to Drift Reports". `POST /api/v1/devices/check` takes `device_ids`, and
  refuses a body it cannot read. Fixes ginsys/shelly-manager#1169.
