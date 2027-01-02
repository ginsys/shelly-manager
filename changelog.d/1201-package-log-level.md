Changed
- The Kubernetes package no longer writes the log level `info` into the settings file. The level is
  still `info` where nothing sets it, and the Admin page can then change it. Refs
  ginsys/shelly-manager#1201.
