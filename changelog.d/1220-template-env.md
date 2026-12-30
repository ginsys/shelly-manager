Security
- A configuration template can no longer read the server's own settings (environment names starting
  with `SHELLY_`, secrets among them). Applying such a template is refused and nothing is stored.
  Part of ginsys/shelly-manager#1220.
