### Fixed

- The MySQL settings `readTimeout`, `writeTimeout`, `maxAllowedPacket`, `parseTime` and `serverName` in the `database.options` of the configuration file now have an effect. They were ignored until now: the server now uses the value you wrote, unless the DSN gives the same parameter, and refuses to start with a value that cannot be read or with `serverName`, which is not supported. Remove `parseTime: "false"` if you have it: the server cannot read time columns with it. Refs ginsys/shelly-manager#959.
