Removed
- The OPNsense export plugin no longer writes DHCP reservations. Its formats `dhcp_reservations`,
  `bidirectional_sync` and `xml_config` (which never wrote a file) are refused; only `firewall_aliases`
  is left, and the settings that served only the removed formats are gone. Refs ginsys/shelly-manager#1134
