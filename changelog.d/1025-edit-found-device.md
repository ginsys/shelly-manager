Fixed
- A device found by a search can be edited in the device form, and a search recognises a device that
  was typed in with its MAC address. MAC addresses are now stored in one form, 12 hexadecimal digits:
  the database upgrade rewrites the stored ones, so a custom export template that prints the stored
  address gets it without separators. Fixes ginsys/shelly-manager#1025.
- The OPNsense export no longer crashes on a discovered device whose MAC address is shorter than four
  characters. In a hostname template, `{{.Name}}` of a discovered device now ends in the last four
  digits of its MAC address in small letters, also where the address was reported with colons.
