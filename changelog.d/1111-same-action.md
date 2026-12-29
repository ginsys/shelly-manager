Fixed
- A save of a template or of device settings that would drop the stored addresses of an action listed
  twice is refused with a message that names the action, instead of dropping them without a word. Where
  both sides of a comparison list an action's addresses, an empty address among them no longer reads as
  one that is set. Fixes ginsys/shelly-manager#1111.
