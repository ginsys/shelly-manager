Fixed
- A device that moves to another address is no longer sent its new login, a switch command or a
  restart at its old address or at one that another device holds. A login that could not be saved is
  saved later, and a login try that gets no answer no longer asks for a login. Fixes ginsys/shelly-manager#1034.
