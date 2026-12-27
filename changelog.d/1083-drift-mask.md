Security
- Drift checks, drift reports and verify now show a saved secret in a difference as `********`: the
  MQTT password in a live answer, and any saved password in a stored drift report, which is masked
  when it is read. Verify showed `[redacted]` before. Fixes ginsys/shelly-manager#1083.
