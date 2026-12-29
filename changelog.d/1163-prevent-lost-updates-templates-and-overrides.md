Fixed
- Saving a template or a device's settings now checks a stored revision counter and refuses an
  update made from an older copy with 409 and a plain message, keeping what was typed on the page.
  Concurrent patches to different settings of one device now merge atomically instead of overwriting
  one another. The update adds two revision columns (schema step 13) and stays compatible with the
  previous server version. Fixes ginsys/shelly-manager#1163.
