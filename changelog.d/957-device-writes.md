Fixed
- With two servers on one database, one server could write an older device record over a newer one
  and lose a saved login, a corrected address or a newer status. A device update now writes only the
  fields that the request sends, and a forced import keeps a login saved while it runs. Adding a
  device without last_seen now works on MySQL. Refs ginsys/shelly-manager#957.
