Fixed
- A first-generation device can now be given a setting for only a later channel, such as the second
  relay of a Shelly 2.5. It was refused before, and the drift check and the desired comparison held
  that entry against the first channel. Each entry now stands for the channel its id names.
  Fixes ginsys/shelly-manager#1084.
