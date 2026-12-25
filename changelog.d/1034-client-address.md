Fixed
- A device that moves to another address is no longer sent its new login at its old address, and a
  switch command or a restart no longer goes to an address that another device holds. A login that
  could not be saved is saved later, and a login try that gets no answer no longer asks for a login.
  Fixes ginsys/shelly-manager#1034.
