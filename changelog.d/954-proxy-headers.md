Security
- The server works behind a reverse proxy: requests with `X-Forwarded-Proto` or `X-Forwarded-Host`
  are no longer refused. A client can no longer choose its own address: `X-Forwarded-For` and
  `X-Real-IP` count only when `security.use_proxy_headers` is on and the connection comes from a
  `security.trusted_proxies` address. Behind a proxy, set both, or all users share one request limit
  and the 5 live metrics connections. A provisioning agent's stored address no longer holds the
  connection port. Fixes ginsys/shelly-manager#954.
