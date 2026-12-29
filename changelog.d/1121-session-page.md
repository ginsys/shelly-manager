Changed
- The Provisioning page starts and stops a session and lists its devices. It replaces the form for one new device:
  a task for one chosen device or for an open Wi-Fi is made through the API. The session routes have their own limit
  of 600 requests an hour, an agent scans every 15 seconds, and a device task set to running ends when its agent
  stops. Fixes ginsys/shelly-manager#1121.
