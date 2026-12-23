Changed
- The provisioning agent, and the server's `scan-ap` and `provision` commands, use only the Wi-Fi card named in
  `network.interface` (`SHELLY_NETWORK_INTERFACE`), so **an agent with no named card no longer starts**. A run
  joins the device's network with a temporary NetworkManager profile of its own, deletes it afterwards, touches
  no other profile, and takes no route or DNS server that the device hands out. A finished run no longer claims
  that the device joined your network: it says the Wi-Fi settings were sent and that this was not checked. The
  server now stores the result and error an agent reports; update server and agent together. The unused settings
  `network.preferred_interface`, `scan_timeout` and `connect_timeout` are gone from the sample config.
  Refs ginsys/shelly-manager#961.
