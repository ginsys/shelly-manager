Fixed
- A first-generation send is now refused before anything is written where the settings name more
  relays or inputs than a model that has them can take, or a second light for a Dimmer. Before,
  where the entries were numbered in order, the channels ahead of the extra one were written and the
  send then failed. Fixes ginsys/shelly-manager#1194.
