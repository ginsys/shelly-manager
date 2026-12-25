Fixed
- The energy card shows right totals: a Gen1 total is no longer 60 times too high, a Gen2 total is
  no longer 0, and a value the device does not report is left out. A device that gives no power
  reading is answered with 404, and its open page does not ask it again by itself; "Refresh" does.
  The meter total of a Gen1 device in the status answer is now in Watt-hours; it was in
  Watt-minutes. Fixes ginsys/shelly-manager#1031 and ginsys/shelly-manager#1041.
