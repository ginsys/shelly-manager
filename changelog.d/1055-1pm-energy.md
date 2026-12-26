Fixed
- Gen1 devices that report their meter in `/status` but have no `/meter/<n>` page, such as the
  Shelly 1PM, showed no energy card. The manager now reads the meter from `/status` and shows the
  total, and the power where the device reports it. A meter without a total, as on a Shelly 1,
  still gives no power reading. Fixes ginsys/shelly-manager#1055.
