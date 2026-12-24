### Fixed

- The MySQL settings `readTimeout`, `writeTimeout`, `maxAllowedPacket`, `parseTime` and `serverName` in the `database.options` of the configuration file now have an effect. They were ignored until now: the server now uses the value you wrote, and refuses to start with a timeout that is not a duration or with `serverName`, which is not supported. Refs ginsys/shelly-manager#959.
