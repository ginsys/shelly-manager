Fixed
- The server does not start with a certificate file that holds a mistyped `BEGIN` or `END` line, also
  when a valid block follows it, or a block that is neither a certificate, a private key nor
  `EC PARAMETERS`. Refs ginsys/shelly-manager#957.
