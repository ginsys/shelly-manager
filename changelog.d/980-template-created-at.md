Fixed
- Updating a configuration template replaced its creation time with year 1, and failed on MySQL. The
  creation time now stays as it is. Fixes ginsys/shelly-manager#980.
