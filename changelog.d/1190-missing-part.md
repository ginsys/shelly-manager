Fixed
- On a first-generation device, a setting for a part that its model does not have, such as the LEDs or a relay, no
  longer stops the send. It is left out, the rest is sent, and the pages say **Not on this model** and name it,
  before and after the send. Such a setting no longer counts as a difference. Fixes ginsys/shelly-manager#1190.
