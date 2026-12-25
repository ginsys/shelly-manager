Fixed
- A device found by a search can be edited in the device form, and a search recognises a device that
  was typed in with its MAC address. MAC addresses are now stored in one form, 12 hexadecimal digits:
  the database upgrade rewrites the stored ones, so a custom export template that prints the stored
  address gets it without separators. Fixes ginsys/shelly-manager#1025.
