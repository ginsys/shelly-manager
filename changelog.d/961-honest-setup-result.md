Fixed
- **A device setup task says what the device really took.** A task whose login the device refuses, does not
  confirm or cannot take now fails, and no Wi-Fi settings are sent. A setting that the device does not take is
  named in the result (`not_taken`). A report on a canceled task no longer changes its status, and a discovery
  report no longer completes a setup task. A task with a wrongly typed or empty login is refused with `400`, and
  `provision --enable-auth` without a password now fails.
  Refs ginsys/shelly-manager#961.
