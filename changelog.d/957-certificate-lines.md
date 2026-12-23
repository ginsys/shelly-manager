Fixed
- The server does not start with a certificate file that holds a mistyped `BEGIN` or `END` line, also
  when a valid block follows it. Refs ginsys/shelly-manager#957.
