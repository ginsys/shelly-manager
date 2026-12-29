Changed
- The Provisioning page starts and stops a session and lists its devices. It replaces the form for one new device:
  a task for one chosen device or for an open Wi-Fi is made through the API. The session routes have their own limit
  of 600 requests an hour, with Stop counted apart. An agent told to scan asks again after 15 seconds at most, and
  a device task set to running is ended like any other whose agent left it. Fixes ginsys/shelly-manager#1121.
