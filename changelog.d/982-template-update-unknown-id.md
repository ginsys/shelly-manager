Fixed
- Updating a configuration template that does not exist answered 200 and created it, and on MySQL could
  change another template with the same name. It now answers 404 and stores nothing. Fixes
  ginsys/shelly-manager#982.
