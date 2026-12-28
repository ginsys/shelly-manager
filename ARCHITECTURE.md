# Architecture

This file describes the code as it is on `main`. Each claim names the file it comes from.

## 1. What this is

Shelly Manager keeps track of Shelly smart-home devices (Gen1 and Gen2) and sets their configuration from one place. It has two programs: an API server that also serves the web UI, and a provisioning agent that runs on a host next to new devices.

## 2. Map

Programs:

- `cmd/shelly-manager`: the API server (the `server` command) and a few command-line commands such as `discover` and `add`. `main.go` builds the services and starts the server. A stop finishes the running requests (`serve`), and the server can speak HTTPS from a certificate and key file (`tls.go`).
- `cmd/shelly-provisioner`: the agent. It registers with the server, polls it for tasks, scans for devices that are not on the network yet, and gives them Wi-Fi settings. It uses one Wi-Fi card, the one named in `network.interface`, through a NetworkManager profile of its own (`internal/provisioning/network_linux.go`). It talks to the server only over HTTP.
- `cmd/shelly-test`: a small manual tool for one Gen1 device.

Packages in `internal/`:

- `shelly`: the device client and the factory that finds the generation of a device. `gen1` speaks HTTP (`/settings`, `/status`). `gen2` speaks JSON-RPC (`POST /rpc`). It does not know the database.
- `discovery`: finds devices by HTTP scan and mDNS. It finds and does not store.
- `service`: the business layer for devices. It stores discovered devices, builds and caches a client for each device, and keeps the stored login of a device working. A login is sent only to a device that has just shown the stored MAC address in a read without a login (`configuration.CheckAddressIdentity`, which the drift scheduler's client uses too), so a record with no MAC address sends none. The device at the address can still change between that read and the next request. A cached client is used only while the login and the generation it was built with are the stored ones, so a change saved on another server counts here too. `search.go` runs the search for devices: one at a time per database, recorded in the one row of `device_searches`, which holds no login.
- `configuration`: the desired configuration of each device, the templates it is built from, apply, verify, drift detection, rollback and the drift scheduler.
- `database`: models, the database upgrade and one provider for each database (sqlite, postgresql, mysql). The upgrade (`upgrade.go`, `upgrade_lock.go`) is one list of numbered steps, run at start under one database lock and recorded in `schema_steps`. It is the only code that changes the schema. A step may alter a table while other servers run, because a running server tries a write again when the database ends it for a lock: a transaction outside the upgrade goes through `provider.RepeatTransaction`. On PostgreSQL and MySQL a step ends after 15 minutes, so work that can take longer is split into several steps. `servers.go` keeps the list of running servers, which the database needs to shut out a server that is too old for a step. `database/restore` swaps in a stored SQLite backup: a staged one at the next server start, before that server opens the database, and at once for `shelly-manager restore`. A shelly-manager program that opens a SQLite file by a plain path holds a shared lock on `<file>.lock` where the lock can be taken, and that command takes it exclusively; a start does not, so the operator stops every other server before it.
- `sync` and `plugins/sync/*`: export and import. The engine runs a plugin (`sma`, `json`, `yaml`, `gitops`, `opnsense`, `backup`). The `opnsense` plugin uses the OPNsense client in `internal/opnsense`.
- `api`: the HTTP routes (`router_routes.go`), handlers and security middleware. `metrics` and `notification` hold the metrics stream and the notification channels and rules.
- `redact`, `security`, `agentkey`: shared guards. `redact` is the one rule for which JSON keys are secrets, used by the routes and the exports. `security` compares API keys, reads secrets and decides the client address of a request (`clientip.go`). `agentkey` defines the agent identity and uses the standard library only, so the agent does not link the database drivers.
- `netguard` and `testutil/dialguard`: the dial function that device clients use, and the test guard that replaces it. Production never replaces it. `netguard` can tie a connection to one network device, which the provisioner does.
- `config`, `logging`, `version`: settings, logs and the one version string.

`ui/` is the web UI, a Vue single-page app. It calls the server under `/api/v1` (`ui/src/api/client.ts`).

## 3. How data moves

Flow A. Discover devices and read their configuration

1. A user presses "Search for devices" in the UI, or runs `shelly-manager discover`. The handler calls `service.StartDeviceSearch`, which claims the search: while one runs, on any server of the database, another starts nothing. The command calls `service.DiscoverDevicesReport`, records no search and reads no settings.
2. `discovery.CombinedDiscoveryWith` scans the configured networks over HTTP, and over mDNS when `EnableMDNS` is on.
3. `service.storeDiscovered` writes each device to the database, or updates its row. A found device is matched by its MAC address. With no match, it fills in the stored device that has the same address text and no MAC address, and that device keeps its name and login. With no such device either, it is stored as a new one, which fails when another device holds that address. Several devices can be stored without a MAC address: the database holds NULL for each. It holds a MAC address in one form, 12 hexadecimal digits in upper case, however it was typed. A text that is no MAC address stays as it is, and so does the second of two rows of one device.
4. The search reads the live configuration of each device it found and stores it. A request cannot turn this off. On a device that asks for a login and has none stored, it first tries the login of the request and the configured one, and saves the one that works, for the stored device only. It never replaces or removes a stored login. The button on the page of one device and Bulk Import read a device through the same code (`service.readDeviceSettings`), which refuses a device at the stored address that is not the stored one. A read that finds no changed setting replaces the stored reading and adds no history. A read that succeeds also stores the firmware version the device reports on its record; where that write fails, the server logs it and the read still succeeds. One list, `readingNoise` in `internal/configuration/reading.go`, says what is no setting, both for the history and for the `since_before` member of the typed configuration read. The history answer says what each read found too (`read`, made from the stored rows when the history is asked for, in `internal/api/reading_changes.go`). The Settings tab of the device page shows the last reading and `since_before` in its section "On the device". Opening a device page, on whichever tab, reads the device once through the same code, unless a read of it already runs, and Refresh reads it again, whatever status its record holds. The head of the page, the Settings tab and the Overview give the comparison of the stored reading with the desired configuration (`comparison` of `GET /api/v1/devices/{id}/desired-config`), so they give one number; the page asks no drift check. The typed reads turn a stored first-generation reading into the form's names with the reader apply, verify and the drift check use (`configuration.Gen1Converter.FromAPIConfig`, called from `internal/api/typed_config_reading.go`). There is no second reader.
5. The agent reports devices it found with `POST /api/v1/provisioner/discovered-devices`.

Flow B. Apply the desired configuration (Gen1 and Gen2)

1. A change to a template or to the overrides of a device calls `RecomputeDesiredConfig`. It merges the template layers, then the device overrides (`merge.go`), and stores the result with `SetDeviceDesiredConfigPending`. Where the values changed, the device is now "pending"; where they did not, for example because the device's own setting wins over the changed one, its "applied" flag stays as it was.
2. `ConfigurationService.ApplyDesiredConfig` picks the Gen1 path or the Gen2 path (`applyPathFor`). It takes a lock for the device. In one server, the lock is in memory. With PostgreSQL or MySQL and more than one connection in the pool, it is also a database lock, so it holds across server copies. SQLite has one server and no database lock.
3. It refuses a setting that it cannot write, before it sends anything. It compares the MAC address of the device with the stored one. A different MAC means a different device, so nothing is written.
4. It writes the settings one section at a time, then reads the device back and compares.
5. It marks the device "applied" only when the read-back matches and the desired configuration did not change meanwhile.
6. A send to one device goes on when the client leaves. It ends at the latest 110 s after it began, inside a request of 2 minutes (`ApplyDeviceNewConfig`). Where that time ends it after a write had begun and the outcome is not known, the answer is 504 and the device stays pending (`applyOutcomeOpen`).

The template page asks the same refusal check of step 3 for every device, and the device page for every template, with a template and without it (a device of another model that does not use it is checked only without; stored data of a device or a template that does not parse, or an unknown generation, ends that device's check, with the reason in its row), from the stored records only (`FitTemplate` in `internal/configuration/template_fit.go`). The side a device has today is its stored desired configuration, which apply sends; the other is built from its templates and overrides, as an add or a remove would store it. It takes the check by the device's stored generation (`checkFor`), which apply takes by its client's.
Flow C. Drift detection

1. `cmd/shelly-manager/drift_scheduler.go` starts `configuration.Scheduler` when `drift.scheduler_enabled` is on.
2. The scheduler claims each due run with one database update. Only one server copy wins a claim, so a schedule does not run twice.
3. `BulkDetectDrift` calls `DetectDrift` for each device. That calls `VerifyDesiredConfig`, the same comparison as apply, and changes nothing on the device. A device with no desired configuration is an error, never "no drift". The drift check and the drift report of one device (`service.DetectConfigDrift`, `service.GenerateDeviceDriftReport`) start a 25 s deadline (`singleDriftDeadline`) before the client is set up and end the comparison's device reads at it, so that a silent device is answered before the request ends at 30 s. The setup keeps its own shorter timeouts and is not cut at the deadline. Bulk and scheduled checks have no such deadline.
4. When a device differs, a notifier (set up in `main.go`) sends a `drift_detected` event to `notification`.

Flow D. Import an SMA archive

1. `SyncEngine.Import` hands the request to the plugin it names, here `sma`. The plugin limits the size of the input (gzip or plain JSON) and parses it strictly.
2. It checks the format version, the structure, the record count and the checksum. Any failure refuses the whole archive.
3. It checks the identity of each record with `sync.ValidateImportIdentities`. A preview and a real import use the same check.
4. A dry run or a validate-only request stops here and writes nothing.
5. A real import writes the devices, templates and discovered devices in one database transaction. If it fails, nothing is written. Records that already exist stay as they are unless the request sets `force_overwrite`. A new or changed device address must pass the rule of the device routes, and an address that another device holds is refused. Network, plugin and system settings in the archive are not restored, and the result says so.

Export runs the other way: `SyncEngine.Export` loads the data, masks secrets unless the request sets `exclude_sensitive` to false, and the plugin writes under the export root. The export routes call `SyncEngine.ExportAndStore`, which also keeps what a file plugin wrote in the database (table `export_contents`), so any server on it can serve and delete the export. The agent enrolment and notification delivery are not shown here.

Flow E. Set up one new device from the web page. The page creates a `provision_named_device` task. An agent claims it on its next poll, configures only the device with the named network, sends the Wi-Fi settings last, asks the device to restart and reports that the settings were sent. A login that the task asks for and the device does not confirm ends the run before the Wi-Fi settings, and the task fails. Another setting that the device does not take is named in the task's result. A result that the agent cannot send is held in its memory and sent at a later poll.

## 4. Rules the code keeps

"Enforced by" names the test or CI job that fails when the rule breaks.

| Rule | Enforced by |
|---|---|
| Apply refuses a setting it cannot write, before it touches the device. | `TestApplyDesiredConfig_RefusesUnsupportedSettingsBeforeWriting` in `internal/configuration/apply_service_test.go`, `TestDeviceSchemaApplicableMatchesApply` in `internal/configuration/device_schema_test.go` |
| The settings the template page and the device page say apply refuses are those apply refuses with the template on the device, or today where the template is for another model and the device does not use it. | `TestFitTemplate_AgreesWithApply` in `internal/configuration/template_fit_test.go` |
| A "Not on" note in the form of a global or group template means apply refuses every value of that setting on the device type. It is worked out at each request and not stored. | `TestNotOnMatchesApply` in `internal/configuration/not_on_test.go`, which names the exceptions |
| Apply writes nothing to a device whose MAC differs. | `TestApplyDesiredConfig_RefusesADeviceWithAnotherMAC` in `internal/configuration/apply_identity_test.go` |
| One apply per device at a time in a server. Across server copies, only with PostgreSQL or MySQL and a pool of more than one connection. | `TestApplyLockProviders_*` in `internal/configuration/apply_lock_test.go` |
| A device is "applied" only when the read-back matches and nothing changed meanwhile. | `TestApplyDesiredConfig_CloudStaysPendingWhenDeviceKeepsTheOldFlag` (read-back) and `TestApplyDesiredConfig_ConfigChangedDuringApplyStaysPending` (change meanwhile), both in `internal/configuration/apply_service_test.go` |
| With an admin key set, a request with no key is refused on every `/api/v1` route except the open reads the test lists with a reason and CORS preflight (`OPTIONS`) requests, which the test skips. The agent key opens only the agent register and health routes. One admin key serves every admin guard. | `TestRouteTable_EveryRouteRequiresTheAdminKey` and `TestRouteTable_AgentKeyOpensOnlyTheAgentRoutes` in `internal/api/route_guards_test.go`, `TestAdminKey_OneKeyForEveryGuard` in `internal/api/admin_key_holder_test.go` |
| The Prometheus address, `/api/v1/metrics/prometheus`, never takes the admin key. With a metrics key (`security.metrics_api_key`) set only that key opens it; with none it is open, and in a managed deployment closed. | `TestPrometheusAddress` in `internal/api/managed_test.go` |
| The live metrics connection does not take the admin key from its address. With an admin key set it opens for a bearer header, or for a connection key that opens one connection, on any server of the database, within 30 seconds. The database keeps only a hash of that key. | `TestWebSocketKey_*` in `internal/api/websocket_key_test.go` and `internal/metrics/websocket_key_test.go` |
| Only `security.admin_auth: none`, written out, lets a managed or strict-enrolment server run with no admin key: an unknown or empty word, and `none` beside a key, stop the start. With `none` the Wi-Fi agent's routes (unless the agent has its own port) and the key rotation are refused, and so is a request another website makes a browser send, unless its origin is listed (`GET /version` and the Prometheus address are not checked). | `TestValidateAdminAuth` in `internal/config/admin_auth_test.go`, `TestNoAdminAuth_*` in `internal/api/admin_auth_test.go` |
| With `server.agent_port` set, that port answers the agent's five requests and nothing else, the server's own port refuses them, and on the agent's port nobody is the administrator. The start needs an agent key that differs from the admin key, and with `admin_auth: none` strict enrolment. | `TestAgentPort_*` in `internal/api/agent_port_test.go`, `TestValidateAgentPort` in `internal/config/agent_port_test.go`, `TestServerProcess_AgentPort*` in `cmd/shelly-manager/agent_port_test.go` |
| In a managed deployment (`security.managed_deployment`) the server does not start without a usable admin key or `security.admin_auth: none`, and the admin key and the metrics switch cannot be changed at runtime. | `TestValidateManagedDeployment` in `internal/config/managed_test.go` and `TestServerProcess_RefusesAnUnsafeStart` in `cmd/shelly-manager/managed_test.go` (start); `TestManagedDeployment_RefusesRuntimeChanges` and `TestManagedDeployment_RefusesToEnableMetrics` in `internal/api/managed_test.go` (runtime) |
| A task whose config holds a secret is claimed only with the agent's own token, and its secrets are replaced by `********` when it ends. | `TestNamedDeviceTask_OnlyTheClaimingAgentGetsThePassword` and `TestNamedDeviceTask_ThePasswordGoesWhenTheTaskEnds` in `internal/api/named_device_task_test.go` |
| A canceled task stays canceled: a later report is kept in its result. Where an admin key is configured, only that key sets it to pending again. | `TestProvisionerStore_SQLite` in `internal/database/provisioner_store_test.go`, `TestTaskStatus_ALateReportKeepsTheCancel` in `internal/api/task_outcome_test.go` |
| A status or discovery report with an agent token sets no other status on a `pending` task, so the result of an earlier run does not end the next one. | `TestProvisionerStore_SQLite` in `internal/database/provisioner_store_test.go`, `TestTaskStatus_AReportOnAWaitingTaskIsAConflict` in `internal/api/task_outcome_test.go` |
| A discovery report completes no setup task and no canceled task. | `TestNamedDeviceTask_ADiscoveryReportDoesNotCompleteIt` in `internal/api/named_device_task_test.go`, `TestProvisionerStore_SQLite` in `internal/database/provisioner_store_test.go` |
| A client address comes from a proxy header only on a connection from a trusted proxy. Every place that needs one calls `security.ClientIP`; that no other code reads the headers is by review. | `TestRequestLimitClientAddress`, `TestWebSocketLimitClientAddress` and `TestRegisterClientAddress` in `internal/api/client_ip_test.go` |
| Every call the UI makes has a registered route. | `TestRouteContract` in `internal/api/route_contract_test.go` |
| WebSocket message types are the same in Go and TypeScript. | `TestMessageTypeManifestParity` in `internal/metrics/contract_test.go` |
| A backup cannot be restored through the generic import routes. | `TestImportOfABackupIsRefusedOnBothRoutes` in `internal/api/backup_import_refused_test.go` |
| `shelly-manager restore` does not run while another shelly-manager program holds the lock file of the SQLite database. | `TestOpenDatabaseShutsOutARestore` in `internal/database/lock_test.go` |
| A package's tests make no call that leaves the host through the default HTTP transport, the default resolver or `netguard`. Raw dials, multicast and database drivers are not covered. | `dialguard.Main` in the package's `TestMain`, and `TestEveryTestPackageCallsMain` in `internal/testutil/dialguard/dialguard_test.go`, which fails when a test package does not call it |
| TypeScript type errors never go up. | CI job "Frontend Unit Tests": `npm run typecheck:baseline` against `ui/typecheck-baseline.json` |
| `.go-version` is the one Go version. `go.mod`, `mise.toml` and the Dockerfiles match it at major and minor, and the workflows do not hardcode a version. A different `toolchain` line in `go.mod` only warns. | CI job "Validate Go Version": `scripts/check-go-version.sh` |
| Only the database upgrade changes the schema. A change to a model needs a new upgrade step. | `TestNewService_ChangesNoSchema` in `internal/configuration/config_templates_owner_test.go`, `TestUpgrade_ModelsMatchTheSteps` in `internal/database/upgrade_sqlite_test.go` |
| Every raw JSON column that gorm reads or writes goes through a serializer (`internal/database/rawtext`), which reads the same text from every database. | `TestRawJSON_FieldsHaveASerializer` in `internal/database/raw_json_test.go` |
| An interrupted upgrade finishes at the next start. | `TestUpgrade_KilledProcessRecovers` and `TestUpgradeProviders_KilledProcessRecovers` in `internal/database/upgrade_interrupt_test.go` |
| A device save or settings write lands only if the row still has the `updated_at` it was read with, and a forced import locks the row before it reads what it keeps. | `TestDeviceWrite_TwoServersSQLite` and `TestDeviceWriteProviders_TwoServers` in `internal/service/device_two_servers_test.go`, `TestImportTwoServersProviders` in `internal/sync/import_two_servers_test.go` |
| A step that an older server cannot work with waits for that server to stop, and a server cut off before it writes nothing afterwards. | `TestUpgradeProviders_AnOldServerHoldsBackAStep` in `internal/database/gate_test.go`, `TestUpgradeProviders_ACutOffServerWritesNothing` in `internal/database/gate_api_test.go` |
| A transaction that the database ends because of a lock is run again from the start. | `TestEveryTransactionIsRepeated` in `internal/database/provider/repeat_guard_test.go`, which fails when code outside the upgrade opens its own transaction |
| A step of the upgrade on PostgreSQL or MySQL ends after a time limit, and the next start finishes it. | `TestUpgradeProviders_AStepThatHangsEnds` in `internal/database/upgrade_limit_test.go` |
| Reads list their columns, so that an added column interrupts no running server. | `TestUpgradeProviders_ReadsSurviveAnAddedColumn` in `internal/database/upgrade_columns_test.go` |
| Which package may import which. | By review only. The `depguard` linter is off in `.golangci.yml`. |

## 5. Boundaries

- HTTP API: `internal/api/router_routes.go`. The OpenAPI file is `docs/api/openapi.yaml`.
- Devices: Gen1 over HTTP (`internal/shelly/gen1/client.go`), Gen2 over JSON-RPC (`internal/shelly/gen2/client.go`).
- Agent and server: the client is `internal/provisioning/api_client.go`, the routes are under `/api/v1/provisioner/` (`internal/api/provisioner_handlers.go`), and the key format is `internal/agentkey`. `server.agent_port` gives these requests a second listener with a router of its own (`internal/api/agent_port.go`).
- Databases: `internal/database/provider/factory.go` chooses sqlite, postgresql or mysql.
- Export and import formats: the plugins in `internal/plugins/sync/`. The SMA archive is written by `sma/generation.go` and read by `sma/importer.go`.
- Metrics stream: `internal/metrics/websocket.go` and `ui/src/api/metricsMessages.ts`.
- Container images: `deploy/docker/Dockerfile.manager` (server and built UI) and `deploy/docker/Dockerfile.provisioner` (agent). The agent's container reaches the host's NetworkManager over D-Bus: of its Wi-Fi tools the agent runs only `nmcli`, and no NetworkManager daemon is started in it. Its final stage is Debian 12, because an `nmcli` newer than the host's NetworkManager cannot add a profile; its Compose file and polkit rule are in `deploy/docker/agent/`, and the Kubernetes package can run it as one pod (`deploy/kubernetes/options/agent`). People who install the server with Docker use `deploy/docker/server/compose.yaml`, which needs no copy of the repository; the Compose files in `deploy/docker-compose/` are for working on the code.
- Release archives: `.goreleaser.yaml` builds the server and the agent for Linux. The server's archive holds the built UI, `configs/shelly-manager.yaml` and the systemd unit of `deploy/systemd/`; `docs/guides/linux.md` installs it.
- Kubernetes: `deploy/kubernetes/` holds plain manifests (`base/`, `options/`, `prerequisites/`) and a Flux Operator ResourceSet (`install/`) that checks the parameters, writes each release's settings file and patches the manifests. `restore-job.yaml` there is applied by hand and runs `shelly-manager restore` on the SQLite volume. Without Flux, a person's own kustomization names `base/` and `options/` and adds the components in `direct/` for what the ResourceSet would patch. `internal/deploytest` renders all of it offline and checks it, and holds the folders that `docs/guides/kubernetes-without-flux.md` shows equal to the ResourceSet's result. The administrator's guides are that one and `docs/guides/kubernetes.md`. The release run publishes that directory as a signed OCI package: `scripts/release/` fills, pushes and verifies it, and the signing job stays in `release.yml`, because the signature names that file. The same files go on the release page as one archive, for an installation without Flux (`package-kubernetes.yml`).
- Kubernetes deployment test: `go run ./test/cluster` checks `deploy/kubernetes` on a temporary cluster that it makes and removes ([how](docs/testing/CLUSTER_TEST.md)). No CI job runs it.

## 6. Where to start reading

1. `cmd/shelly-manager/main.go`: how the server is wired.
2. `internal/api/router_routes.go`: what the server offers.
3. `internal/configuration/apply_service.go`: the main flow, apply and verify.
4. `internal/shelly/factory.go`: how a device generation is chosen.
5. `ui/src/router/routes.ts`: which pages the UI shows.
