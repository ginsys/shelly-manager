Fixed
- The energy card of a Gen1 device now shows power and total for every model whose meter has a
  total, such as the Shelly 1PM, which showed "no power reading". The manager reads the meter from
  `/status`. A meter without a total, as on a Shelly 1, still gives no power reading. Fixes
  ginsys/shelly-manager#1055.
