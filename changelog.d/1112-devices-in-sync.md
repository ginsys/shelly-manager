Added
- The devices page says whether a device whose settings were sent is In sync or Drifted, from its last
  stored reading and with the age of that reading, and counts and filters the drifted ones. It contacts
  no device for this. The update adds one database column by itself, and going back to the previous
  version stays possible. The Status column sorts by the word it shows. Refs ginsys/shelly-manager#1112.
