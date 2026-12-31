Fixed
- A stop or an update of the server now waits for the work that runs in the background, such as a send
  to a device that just woke or a search, for at most 5 minutes 30 seconds, and closes the database
  after that. On the device page, a wait that ends while a read runs keeps Read and Send busy until the
  read ends. Fixes ginsys/shelly-manager#1244.
