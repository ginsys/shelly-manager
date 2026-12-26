Fixed
- Device control, the drift check and the drift report answer a silent device with 504 and a
  refused login with 502 instead of 500. When control gets no answer, the message says whether the
  command was not carried out or may have been, and another device's refusal no longer clears the
  stored login. The restart button of the device page restarts the device, and a retried toggle
  whose channel is gone reports an error. Fixes ginsys/shelly-manager#1051.
