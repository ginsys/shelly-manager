# Shelly Manager Documentation

For how the code is built, start with [ARCHITECTURE.md](../ARCHITECTURE.md).

These documents are published as a site: <https://ginsys.github.io/shelly-manager/>.

## Directory Structure

```
docs/
├── api/                 # API reference documentation
├── frontend/            # Frontend architecture and gap analysis
├── guides/              # User guides and tutorials
├── features/            # Architecture and feature specifications
├── security/            # Security documentation
├── testing/             # Testing documentation
└── development/         # Developer documentation (internal)
```

---

## API Reference (`api/`)

| Document | Description |
|----------|-------------|
| [api-overview.md](api/api-overview.md) | Comprehensive overview of all 139 API endpoints |
| [openapi.yaml](api/openapi.yaml) | OpenAPI 3.1 specification for code generation |
| [API_EXPORT_IMPORT.md](api/API_EXPORT_IMPORT.md) | Export/Import API with pagination, filters, dry-run |
| [API_NOTIFICATION.md](api/API_NOTIFICATION.md) | Notification channels, rules, and history API |
| [METRICS_API.md](api/METRICS_API.md) | Prometheus metrics, WebSocket, and dashboard API |

---

## Frontend (`frontend/`)

| Document | Description |
|----------|-------------|
| [frontend-review.md](frontend/frontend-review.md) | Frontend architecture, the API coverage definition and command, and open frontend work |

---

## User Guides (`guides/`)

| Document | Description |
|----------|-------------|
| [export-import-system.md](guides/export-import-system.md) | Complete guide to export/import functionality |
| [ui-guide.md](guides/ui-guide.md) | Web UI navigation and features guide |
| [sma-format.md](guides/sma-format.md) | SMA (Shelly Manager Archive) format specification |
| [router.md](guides/router.md) | Reading the address reservations of an OPNsense router: the rights the key needs, the settings, the Test button, which reservation each device shows |
| [provisioner-status.md](guides/provisioner-status.md) | What `shelly-provisioner status` reports for the Wi-Fi device, and how a device that cannot scan fails discovery |
| [docker.md](guides/docker.md) | Installing the server with Docker Compose: the two files, the first start, backups, upgrade, going back and removal |
| [linux.md](guides/linux.md) | Installing the server from a release archive on Linux: the systemd service, settings, backups, upgrade, going back and removal |
| [install.md](guides/install.md) | Choosing among the ways to install the server |
| [wifi-agent.md](guides/wifi-agent.md) | Running the Wi-Fi provisioning agent in a container on a machine outside the cluster: the user, the polkit rule, the files and the approval |
| [database-upgrade.md](guides/database-upgrade.md) | Upgrading an existing database: startup schema repair, and how to resolve a refused upgrade |
| [upgrade-and-rollback.md](guides/upgrade-and-rollback.md) | Moving a running install to the next release and back: the tags a release publishes, where to pin one, the backup, and the order of a rollback |
| [kubernetes.md](guides/kubernetes.md) | Installing on Kubernetes with Flux: what is needed, the three objects, removal |
| [kubernetes-without-flux.md](guides/kubernetes-without-flux.md) | Installing on Kubernetes with `kubectl` and the release's YAML files: your folder, routes, upgrade, going back, removal |
| [kubernetes-parameters.md](guides/kubernetes-parameters.md) | Every Kubernetes parameter and the Secrets you create |
| [kubernetes-upgrade-and-recovery.md](guides/kubernetes-upgrade-and-recovery.md) | Backup, upgrade, going back and restore on Kubernetes |

---

## Architecture & Features (`features/`)

| Document | Description |
|----------|-------------|
| [DATABASE_ARCHITECTURE.md](features/DATABASE_ARCHITECTURE.md) | Multi-provider database abstraction (SQLite, PostgreSQL, MySQL) |
| [DEVICE_CONFIGURATION_ARCHITECTURE.md](features/DEVICE_CONFIGURATION_ARCHITECTURE.md) | Capability-based device configuration system |
| [EXPORT_PLUGIN_SPECIFICATION.md](features/EXPORT_PLUGIN_SPECIFICATION.md) | Export plugin architecture and development |
| [BACKUP_FORMAT_SPECIFICATION.md](features/BACKUP_FORMAT_SPECIFICATION.md) | Detailed SMA backup format internals |
| [PLUGIN_ARCHITECTURE_IMPLEMENTATION.md](features/PLUGIN_ARCHITECTURE_IMPLEMENTATION.md) | Plugin registry and extensibility system |

---

## Security (`security/`)

| Document | Description |
|----------|-------------|
| [API_SECURITY_FRAMEWORK.md](security/API_SECURITY_FRAMEWORK.md) | Security middleware, rate limiting, attack detection |
| [SECURITY_SECRETS.md](security/SECURITY_SECRETS.md) | Environment variables, K8s secrets, credential management |
| [SECURITY_TLS_PROXY.md](security/SECURITY_TLS_PROXY.md) | NGINX/Traefik TLS termination and hardening |
| [OBSERVABILITY.md](security/OBSERVABILITY.md) | Logging, request IDs, response metadata |

---

## Testing (`testing/`)

| Document | Description |
|----------|-------------|
| [TESTING.md](testing/TESTING.md) | Test commands, coverage, and CI/CD integration |
| [testing-strategy.md](testing/testing-strategy.md) | Network test isolation and safety patterns |
| [CLUSTER_TEST.md](testing/CLUSTER_TEST.md) | Check the Kubernetes deployment on a temporary cluster |
| [E2E_DEVELOPMENT_CONFIG.md](testing/E2E_DEVELOPMENT_CONFIG.md) | Optimized E2E test configuration |
| [E2E_TEST_OPTIMIZATION_PLAN.md](testing/E2E_TEST_OPTIMIZATION_PLAN.md) | E2E performance optimization strategy |
| [TEST_COVERAGE_IMPROVEMENT.md](testing/TEST_COVERAGE_IMPROVEMENT.md) | Test coverage achievements and metrics |

---

## Developer Documentation (`development/`)

Internal documentation for contributors:

### API Internals
- `api-response-standardization.md` - JSON response format standard
- `api-security-architecture.md` - 9-layer security middleware
- `api-security-configuration.md` - Environment-specific security config
- `api-security-features.md` - Attack protection patterns

### Database Providers
- `mysql-provider-*.md` (4 files) - MySQL provider documentation
- `postgresql-*.md` (8 files) - PostgreSQL provider documentation
- [`development/postgresql-api-reference.md`](development/postgresql-api-reference.md) - provider API and `DatabaseConfig`, including the `Username` and `Password` credential fields

### Planning
- `PHASE_8_WEB_UI_PLAN.md` - Vue 3 SPA modernization roadmap
- [`development/BULK_APPLY_AND_DOWNLOAD_DESIGN.md`](development/BULK_APPLY_AND_DOWNLOAD_DESIGN.md) - design note: bulk apply and bulk download of device configuration (ginsys/shelly-manager#594, ginsys/shelly-manager#595)
- [`development/PROVISIONER_REGISTRY_DESIGN.md`](development/PROVISIONER_REGISTRY_DESIGN.md) - proposal: provisioner agents, tokens and tasks in the database, and agent enrolment
- [`development/PLUGIN_CONFIG_DESIGN.md`](development/PLUGIN_CONFIG_DESIGN.md) - proposal: stored plugin configuration, plugin test and plugin enablement (ginsys/shelly-manager#290)
- [`development/RELEASING.md`](development/RELEASING.md) - how to cut a release: the Release workflow (a call of the shared ginsys release workflow), its inputs and what to do when it is red (ginsys/shelly-manager#846)
- [`development/RELEASE_WORKFLOW_DESIGN.md`](development/RELEASE_WORKFLOW_DESIGN.md) - record, superseded by the shared release workflow: versioning, artifacts and a release workflow (ginsys/shelly-manager#846)
- [`development/DESIRED_CONFIG_ROLLBACK_DESIGN.md`](development/DESIRED_CONFIG_ROLLBACK_DESIGN.md) - design note: roll a device's desired configuration back to an earlier version (ginsys/shelly-manager#775)
- [`development/KUBERNETES_DEPLOYMENT_DESIGN.md`](development/KUBERNETES_DEPLOYMENT_DESIGN.md) - design: deploy on Kubernetes with Flux, from a signed manifest package and parameters (ginsys/shelly-manager#951)
- [`development/SECRETS_AT_REST_DESIGN.md`](development/SECRETS_AT_REST_DESIGN.md) - design, not built: passwords, keys and tokens encrypted in the database (ginsys/shelly-manager#1220)

---

## Quick Links

- **Admin Key Rotation**: `POST /api/v1/admin/rotate-admin-key`
- **Liveness**: `GET /livez`
- **Health Check**: `GET /healthz`
- **Readiness**: `GET /readyz`
- **Prometheus Metrics**: `GET /metrics/prometheus`
- **WebSocket Metrics**: `GET /metrics/ws`
