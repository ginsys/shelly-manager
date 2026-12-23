# Metrics API

This document summarizes the HTTP endpoints and WebSocket interface for metrics.

Note: The WebSocket endpoint may be registered at `/metrics/ws` (top-level) and is also available as `/metrics/ws` under the `/metrics` subrouter in some setups.

## HTTP Endpoints

The HTTP paths below are under the base path `/api/v1`: the Prometheus address is `/api/v1/metrics/prometheus`.
The WebSocket address `/metrics/ws` stays top-level.

Authentication policy (when `security.admin_api_key` is configured): every
endpoint below marked `(admin)` requires `Authorization: Bearer <ADMIN_KEY>` or
`X-API-Key: <ADMIN_KEY>` and returns `401` otherwise. When no admin key is
configured, those endpoints are open.

`/metrics/prometheus` has a key of its own, `security.metrics_api_key`, and never
takes the admin key:

| `metrics_api_key` | `managed_deployment` | Answer |
|---|---|---|
| set | either | only that key opens it, else `401` (`METRICS_KEY_REQUIRED`) |
| unset | off | open |
| unset | on | `403` (`MANAGED_DEPLOYMENT`) |

- `GET /metrics/prometheus` (metrics key)
  - Exposes Prometheus metrics. Suitable for Prometheus scraping.

- `GET /metrics/status` (admin)
  - Returns JSON status: `{ "enabled": true|false, "last_collection_time": "...", "uptime_seconds": n }`.

- `POST /metrics/enable` / `POST /metrics/disable` (admin)
  - Enables or disables metrics collection. Returns `{ "status": "enabled|disabled" }`.
  - In a managed deployment both answer `403` (`MANAGED_DEPLOYMENT`): set `metrics.enabled` and restart. With
    `metrics.enabled: false` the metrics routes are not registered at all, so both answer `404`.

- `POST /metrics/collect` (admin)
  - Triggers a manual collection. Response includes `{ "status": "collected", "duration_ms": n, "collected_at": "..." }`.

- `GET /metrics/dashboard` (admin)
  - Returns aggregated dashboard metrics as JSON (HTTP route; separate from WebSocket real-time stream).

- `POST /metrics/test-alert?type=<t>&severity=<s>` (admin)
  - Sends a synthetic alert over WebSocket broadcast for testing dashboards.

- `GET /metrics/health` (admin)
  - Overall health (enabled, last_collection_time, uptime_seconds).

- `GET /metrics/system` (admin)
  - SystemStatus block (uptime, metrics enabled, last collection, device counts).

- `GET /metrics/devices` (admin)
  - DeviceMetrics array for dashboards.

- `GET /metrics/drift` (admin)
  - DriftMetrics summary: totals, severity/category breakdowns.

- `GET /metrics/notifications` (admin)
  - NotificationMetrics summary: sent/failed and latency outline.

- `GET /metrics/resolution` (admin)
  - ResolutionMetrics summary: totals and success rates.

When a count cannot be read from the database, the dashboard and summary routes above answer 500
`INTERNAL_ERROR` and the WebSocket skips that update. A failed count never shows as zero.

## WebSocket: `/metrics/ws`

- Connect with standard WebSocket client.
- Messages are broadcast by the server to connected clients to provide real-time dashboard updates and alerts.

Example client (JS):
```
const ws = new WebSocket("ws://localhost:8080/metrics/ws");
ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  console.log("metrics message", msg);
};
```

### Security

- When `security.admin_api_key` is configured, the WebSocket requires authentication.
- Authenticate by:
  - Header: `Authorization: Bearer <ADMIN_KEY>`, for a client that can set headers, or
  - Query param: `/metrics/ws?key=<CONNECTION_KEY>`, for a browser, which cannot.
- The admin key is not accepted in the address: gateways often log addresses. `?token=` is not read.
- A connection key comes from `POST /api/v1/metrics/ws-key` (admin). The answer's `data` holds `key` and
  `expires_at`; without an admin key on the server, `data` is empty and the connection needs none. The key
  opens one connection, on any server of the same database, within 30 seconds. Ask for a new one for each
  connect and reconnect. A change of the admin key ends the keys given before; an open connection stays.
- Origins are restricted based on server CORS configuration. In a managed deployment an empty list allows
  the server's own page only.
- The server applies per-IP connection limits; excessive connections receive HTTP 429 before upgrade.

Example (browser) with a connection key:
```
// Prefer wss:// in production
const res = await fetch("https://manager.example.com/api/v1/metrics/ws-key", {
  method: "POST",
  headers: { Authorization: `Bearer ${adminKey}` },
});
const { data } = await res.json();
const ws = new WebSocket(`wss://manager.example.com/metrics/ws?key=${encodeURIComponent(data.key)}`);
ws.onopen = () => console.log("connected");
ws.onmessage = (e) => console.log(JSON.parse(e.data));
ws.onclose = () => console.log("closed");
```

### Message Types

The server emits exactly the types below. The source of truth is
`internal/metrics/websocket.go` (`AllMessageTypes()`); the frontend mirror is
`ui/src/api/metricsMessages.ts`, and a cross-language contract test
(`TestMessageTypeManifestParity`) fails CI if the two diverge. Every frame is
`{ "type": <one of below>, "timestamp": "<RFC3339>", "data": {…} }`.

| `type` | When | `data` |
|--------|------|--------|
| `initial_metrics` | Once, immediately after a client connects | Full `DashboardMetrics` snapshot |
| `metrics_update` | Every 5s | Full `DashboardMetrics` snapshot |
| `alert` | `/metrics/test-alert` or backend sources | `{ alert_type, message, severity }` |
| `device_status_change` | A device goes online/offline | `{ device_id, device_name, old_status, new_status, timestamp }` |
| `drift_detected` | Configuration drift detected | `{ device_id, device_name, drift_count, severity, timestamp }` |

`DashboardMetrics` = `{ system_status, device_metrics[], drift_metrics, notification_metrics, resolution_metrics }`.
`system_status` = `{ uptime_seconds, metrics_enabled, last_collection_time, total_devices, online_devices, devices_with_drift }` — note there is **no** CPU/memory/disk telemetry; charts derive from device/drift counts.

Snapshot (`initial_metrics` / `metrics_update`):
```json
{
  "type": "metrics_update",
  "timestamp": "2026-01-01T00:00:00Z",
  "data": {
    "system_status": { "total_devices": 10, "online_devices": 7, "devices_with_drift": 2, "uptime_seconds": 3600, "metrics_enabled": true, "last_collection_time": "2026-01-01T00:00:00Z" },
    "device_metrics": [ { "id": "1", "name": "Living Room", "type": "shelly1", "status": "online", "config_synced": true, "last_seen": "2026-01-01T00:00:00Z" } ],
    "drift_metrics": { "total_drift_issues": 3, "severity_distribution": { "high": 1, "low": 2 }, "category_distribution": {}, "trend_analysis": [] },
    "notification_metrics": { "total_sent": 0, "total_failed": 0, "channel_breakdown": {}, "alert_level_breakdown": {}, "average_latency_seconds": 0 },
    "resolution_metrics": { "total_resolutions": 0, "auto_fix_success_rate": {}, "resolutions_by_category": {}, "average_review_time_seconds": 0 }
  }
}
```

Alert:
```json
{ "type": "alert", "timestamp": "…", "data": { "alert_type": "test", "severity": "warning", "message": "…" } }
```

**Client contract.** Treat the type set as a closed enum: an unrecognized `type`, or a payload that fails validation, must be surfaced (logged/counted) rather than silently applied, and must not be treated as a live feed. The reference UI keeps REST polling active until the first valid snapshot is applied, reports "live" only while snapshots keep arriving (a watchdog demotes a silent feed back to polling), and applies `device_status_change`/`drift_detected`/`alert` to a live-events feed.

## Production guidance

- Retention knobs and collection intervals are configured via `metrics.*` in the app config (see `configs/shelly-manager.yaml`).
- Restrict WebSocket origins via security config when deploying behind proxies.
- Prometheus scraping should be configured at controlled intervals; consider rate limiting at ingress.
