Removed
- `POST /api/v1/discover` no longer offers `import_config`. It had no effect: the
  configuration of each device found is always imported, and a request that still
  sends the setting is answered as before. Refs ginsys/shelly-manager#986.
