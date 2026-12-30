Fixed
- A send to a first-generation device whose settings name a relay or input that the model does not
  have, or a second light on a Dimmer, is now refused before anything is written. Before, the
  channels ahead of it were written and the send then failed. Fixes ginsys/shelly-manager#1194.
