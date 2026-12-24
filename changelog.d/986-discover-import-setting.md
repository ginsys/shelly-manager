Removed
- `POST /api/v1/discover` no longer offers `import_config`. It had no effect: discovery
  tries to import the configuration of every device it finds and stores, and a request that still
  sends the setting as true or false is answered as before. Refs ginsys/shelly-manager#986.
