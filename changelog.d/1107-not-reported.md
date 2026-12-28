Fixed
- A setting that a first-generation device does not have, such as eco mode or CoIoT on old firmware, no longer
  stops a send: it is left out, the other settings are sent, and the page names it before and after. Failures
  now name settings as the forms do. Fixes ginsys/shelly-manager#1107.
