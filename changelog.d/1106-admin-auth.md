Added
- The browser now remembers the admin key until you choose **Forget key**. An installation can also run
  without a key when it says so: `security.admin_auth: none`, or `adminAuth: none` on Kubernetes. Then
  anybody who reaches the server can use it, and the Wi-Fi agent is off. Fixes ginsys/shelly-manager#1106.
