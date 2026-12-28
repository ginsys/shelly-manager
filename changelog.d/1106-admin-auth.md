Added
- The browser now remembers the admin key until you choose **Forget key** or the server refuses it; you type
  it once more after the upgrade. An installation can also run without a key when it says so: `security.admin_auth: none`, or
  `adminAuth: none` on Kubernetes. Then anybody who reaches the server can use it, and the Wi-Fi agent is off.
  With Compose, a keyless `.env` holds `SHELLY_SECURITY_ADMIN_API_KEY=` with nothing after it. Fixes
  ginsys/shelly-manager#1106.
