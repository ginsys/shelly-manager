Fixed
- A variable for a database option, such as `SHELLY_DATABASE_OPTIONS_JOURNAL_MODE`, now wins over the settings file at
  every start. A variable that had no effect until now can take effect, so check its value. Fixes
  ginsys/shelly-manager#1215.
