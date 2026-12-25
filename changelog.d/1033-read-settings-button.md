Added
- The page of one device has a "Read settings from device" button, and a failed read, there or in
  Bulk Import, says why and keeps the stored login. A device with no MAC address, or with another
  MAC at its address, is no longer read, also not by Bulk Import. The search no longer reports a
  refused saved login when the identity read, which sends none, is refused. The device page no longer
  says "Online: No" for a device that just answered. Fixes ginsys/shelly-manager#1033.
