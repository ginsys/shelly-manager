Removed
- Settings that nothing read are gone from the code, the samples and the documentation:
  `server.log_level`, `discovery.{enabled,interval,enable_ssdp,concurrent_scans}`,
  `provisioning.{cloud_enabled,mqtt_enabled,mqtt_server,device_name_pattern,auto_provision}`, `dhcp.*`,
  `opnsense.*` (with `SHELLY_OPNSENSE_API_KEY`, `SHELLY_OPNSENSE_API_SECRET` and their `_FILE` forms),
  `main_app.*`, `api.{timeout,retry_attempts,retry_delay}`, `notifications.{enabled,webhooks,thresholds}`,
  `notifications.email.tls`, `resolution.*` and
  `metrics.{prometheus_enabled,prometheus_port,retention_days,enable_http_metrics,enable_detailed_timing}`.
  A file or environment that still has them is ignored, so an unreadable `_FILE` of a removed setting no
  longer stops the start. Three of them looked like off switches and never
  switched anything off: with `metrics.prometheus_enabled: false` the Prometheus address
  `/api/v1/metrics/prometheus` stayed served (`metrics.enabled: false` removes it, and
  `security.metrics_api_key` limits who reads it); `discovery.enabled: false` did not stop a discovery
  (one runs only when asked through the API or the `discover` command); `notifications.enabled: false` did
  not stop mail or webhooks (disable or delete the notification rules). Discovery now refuses IPv6, over
  which it never found a device: the API answers 400, the `discover` and `add` commands fail, and a server
  with such an entry in `discovery.networks` starts and warns. A mail server without a login now works with
  `smtp_user` empty, and an IPv6 `smtp_host` can be written bare or in brackets.
  `SHELLY_NOTIFICATIONS_EMAIL_SMTP_HOST`, `_SMTP_PORT`, `_SMTP_USER`, `_FROM_ADDRESS` and
  `SHELLY_PROVISIONING_AUTH_PASSWORD` now work when the configuration file does not name the setting.
  Refs ginsys/shelly-manager#986.
