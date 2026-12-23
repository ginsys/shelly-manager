Fixed
- On PostgreSQL, records that hold raw JSON (notification channels and rules, templates, device
  configurations, drift reports and more) could be stored but not read back. A stored value that is not
  valid JSON now reads as `"unreadable stored value"`, and saving it back unchanged is refused.
  Fixes ginsys/shelly-manager#980.
