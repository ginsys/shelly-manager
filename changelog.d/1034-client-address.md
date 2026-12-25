Fixed
- A device that moves to another address is no longer sent its new login at its old address, and a
  switch command or a restart no longer goes to an address that another device holds. A login whose
  save failed is saved at a later request, and a login try that gets no answer no longer asks for a
  login. Fixes ginsys/shelly-manager#1034.
