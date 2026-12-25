Fixed
- The Wi-Fi agent keeps a task result that it cannot send and sends it at a later poll, so a set up device no
  longer leaves its task `assigned`; the server refuses an old result for a task that waits again. A discovery
  task now fails when the server did not confirm the devices it found, a task with `enable_auth` as text fails
  before anything is written to the device, and a reported result is masked before it is measured and stored.
  Fixes ginsys/shelly-manager#961.
