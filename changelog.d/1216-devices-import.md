Added
- `POST /api/v1/devices-file/check` and `POST /api/v1/devices-file/import` read a devices file
  and add its devices and templates; what is saved already changes only where the request names
  it. A waiting "Send when it wakes" of a device whose settings the import changes ends, and the
  answer names the device. Part of ginsys/shelly-manager#1216.
