Fixed
- A send to a first-generation device whose settings name a relay, input or light that the model
  does not have is now refused before anything is written. Before, the channels ahead of it were
  written and the send then failed. Fixes ginsys/shelly-manager#1194.
