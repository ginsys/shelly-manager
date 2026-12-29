Fixed
- A device that came in through an import keeps its imported settings when it has or gets a template:
  those that differ from its templates are set on the device and win, where this version knows every
  name in them. Devices imported by an earlier version stay as they are until the archive is imported
  again with `force_overwrite`.
  Fixes ginsys/shelly-manager#1171.
