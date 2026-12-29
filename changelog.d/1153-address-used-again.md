Fixed
- A search saves a device that got the old address of another device. The other record keeps its
  name, login and settings, and shows "Not known" as its address until its device is found again.
  Nothing is sent to a device without an address. Fixes ginsys/shelly-manager#1153.
