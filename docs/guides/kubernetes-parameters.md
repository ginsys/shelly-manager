# Kubernetes parameters

The parameters of your ResourceSetInputProvider, under `spec.defaultValues`. See
[Install Shelly Manager on Kubernetes](kubernetes.md).

Write each part of a name as its own level: `database.type` is `type` under `database`. A wrong value or
combination, and a misspelled name, stop the ResourceSet with a message, such as
`replicas: SQLite supports exactly 1`, and nothing is changed.

## All parameters

| Name | Default | What it sets |
|---|---|---|
| `adminAuth` | `key` | `key` or `none`. `none` runs the server without an admin key: anybody who reaches it can use it. See [Without an admin key](kubernetes.md#without-an-admin-key) |
| `adminKeySecret` | required, except with `adminAuth: none` | Secret with the admin key. Not with `adminAuth: none` |
| `encryptionKeySecret` | required | Secret with the key that encrypts the saved passwords, also with `adminAuth: none` |
| `hostname` | required with a route | Host name of the route, and the only web origin the server accepts |
| `replicas` | `1` | Number of server pods. SQLite supports exactly 1 |
| `stopped` | `false` | `true` runs no server pod, for a restore or an upgrade that needs a stop |
| `database.type` | `sqlite` | `sqlite`, `postgresql`, `mysql` |
| `database.provisioning` | `external` | For PostgreSQL: `external` or `in-cluster`. MySQL is always external |
| `database.host`, `port`, `name`, `user` | host required; `5432`; `shelly`; `shelly` | External PostgreSQL |
| `database.sslMode` | `verify-full` | External PostgreSQL: `disable`, `allow`, `prefer`, `require`, `verify-ca`, `verify-full` |
| `database.passwordSecret` | required for external PostgreSQL | Secret with the database password |
| `database.dsnSecret` | required for MySQL | Secret with the whole MySQL connection text |
| `database.maxOpenConns` | `8` | PostgreSQL and MySQL: connections per pod, at least 2. (Pods + 1) x this number must stay below what the database has free |
| `database.instances` | `1` | `in-cluster`, at creation. 3 survives the loss of a node |
| `database.storage.size`, `class` | `5Gi`, cluster default | `in-cluster`, at creation |
| `database.backup.objectStore`, `schedule` | none | `in-cluster`, at creation: an existing Barman ObjectStore, and when to back up, in six fields with seconds first |
| `storage.size`, `class` | `1Gi`, cluster default | The volume, only with SQLite |
| `discovery.networks` | required | IPv4 networks to scan, such as `192.168.1.0/24`. The server scans them when you ask, and by itself every 15 minutes while the switch on the Devices page is on. The Admin page shows them and cannot change them |
| `discovery.mdns` | `false` | Multicast search. It does not cross a normal pod network |
| `exposure.type` | `none` | `none`, `httproute`, `ingress` |
| `exposure.gateway.name`, `namespace`, `sectionName` | required for `httproute` | `sectionName` is the HTTPS listener. The package cannot check that it is one |
| `exposure.ingressClassName`, `tlsSecret`, `annotations` | cluster default; required; none | For `ingress`. Most controllers need an annotation to speak HTTPS to the pod |
| `exposure.trustedProxies` | none | Addresses of the gateway, so that request limits count the real client. Without it, all users behind the gateway share one limit |
| `internalTLSSecret` | required with a route, `agent.enabled` or `agentPort.enabled` | Certificate of the pod, for the traffic from the gateway and from the agent. It covers `shelly-manager.<namespace>.svc`, and with `agentPort.enabled` also the name the agent uses, in the cluster `shelly-manager-agent.<namespace>.svc` |
| `internalTLSCAConfigMap` | required for `httproute` and `agent.enabled` | The CA that signed it, as `ca.crt`. The Gateway API and the agent read it from a ConfigMap |
| `caBundleSecret` | none | Private CA of an external PostgreSQL. A renewed CA in the Secret is used for new connections without a restart |
| `agent.enabled` | `false` | Runs one [Wi-Fi agent](kubernetes.md#the-wi-fi-agent) in the cluster. A task carries your Wi-Fi password, so the package gives the agent an `https://` address of the server |
| `agent.nodeSelector`, `interface`, `seedSecret` | required with `agent.enabled` | Labels of the node; the one Wi-Fi card of that node the agent may use, such as `wlan1`; the Secret with the agent's seed. With the agent off they do nothing |
| `agentKeySecret` | required with `agent.enabled` or `agentPort.enabled` | Secret with the agent key, for an agent in the cluster or outside it |
| `agentPort.enabled` | `false` | Gives the Wi-Fi agent [a port of its own](kubernetes.md#the-agents-own-port), 8081, at the Service `shelly-manager-agent`. With `adminAuth: none`, `agent.enabled` needs it |
| `agentPort.serviceType`, `annotations` | `ClusterIP`, none | `ClusterIP` or `LoadBalancer`, and the annotations of that Service. Only with `agentPort.enabled` |
| `metrics.keySecret` | none | Opens the Prometheus address `/api/v1/metrics/prometheus` for this key |
| `metrics.serviceMonitor` | `false` | Creates a Prometheus ServiceMonitor. Needs `metrics.keySecret`, and with `internalTLSSecret` also `internalTLSCAConfigMap` |
| `smtpSecret` | none | Password for mail |
| `routerSecret` | none | Secret with the API key and secret of your [router](router.md) and the certificate authority it is checked against. Only with `settings.router` |
| `settings` | none | Other server settings, from the list below |
| `images.server`, `images.agent`, `images.postgres`, `source.url` | from the package | For a private registry. `images.postgres` is read at creation |
| `source.verify` | `true` | Signature check of the second download. Switch it off for a registry that does not copy signatures |
| `imagePullSecret` | none | For a private registry. Your OCIRepository needs its own reference to it |
| `resources.server`, `resources.agent` | requests 100m CPU and 128Mi; limits 250m, and 768Mi for the server and 256Mi for the agent | `requests` and `limits` of the server pod and of the agent pod |

## Secrets you create

| Parameter | Keys in the Secret |
|---|---|
| `adminKeySecret` | `admin-api-key` |
| `encryptionKeySecret` | `encryption-key`: 32 random bytes in base64; `encryption-key-old` only while you [replace it](kubernetes-upgrade-and-recovery.md#replace-the-encryption-key) |
| `internalTLSSecret` | `tls.crt`, `tls.key` |
| `exposure.tlsSecret` | `tls.crt`, `tls.key`: the certificate that browsers see, for `hostname` |
| `database.passwordSecret` | `password` |
| `database.dsnSecret` | `dsn`: the whole MySQL connection text, with user, password and TLS option |
| `caBundleSecret` | `ca.crt` |
| `agentKeySecret` | `agent-api-key` |
| `agent.seedSecret` | `agent-seed`: made with `shelly-provisioner seed` |
| `metrics.keySecret` | `metrics-api-key` |
| `smtpSecret` | `password` |
| `routerSecret` | `api-key`, `api-secret`, `ca.crt` (in PEM form) |

No parameter holds a secret value. How the Secrets reach the cluster is your choice. A changed Secret does not
replace the pods: see [Changed Secret](kubernetes-upgrade-and-recovery.md#changed-secret).

## Settings

`settings` accepts these keys and no other:

```yaml
settings:
  discovery:
    timeout: 5
    automatic: false   # no search by itself
  logging:
    level: info      # debug, info, warn, error
    format: text     # text, json
  drift:
    scheduler_enabled: false   # never check automatically, whatever the Admin page says
  notifications:
    email:
      smtp_host: mail.example.org
      smtp_port: 587
      smtp_user: shelly
      from_address: shelly@example.org
```

Leave `discovery.timeout` and `logging.level` out to set them on the
[Admin page](ui-guide.md#admin-page-search-for-devices-and-log), which needs no new pod. A value here wins over the
page. Without either, the search time is 5 seconds and the level is `info`.

The server reads an OPNsense [router](router.md) with a Secret and four settings, all of them or none:

```yaml
routerSecret: router
settings:
  router:
    url: https://router.example.test
    network: 192.0.2.0/24
    range_start: 192.0.2.10
    range_end: 192.0.2.20
```

Keys that no server code reads, keys that hold a secret and keys that change the protection of the server are
refused. So is `opnsenseSecret`.

## Databases

- **SQLite** is one file on the volume. Backups made on the web page sit on the same volume, so copy them
  elsewhere.
- **PostgreSQL, external:** you give host, name, user and password Secret.
- **PostgreSQL, created for you** (`provisioning: in-cluster`): one CloudNativePG cluster. It is created once
  and then it is yours: no later release or parameter changes it. Change its size, version or backup on the
  `Cluster` object `shelly-manager-db` itself. With one instance, all server pods are without a database while
  its node is down.
- **MySQL**, external: version 8.0.17 or later, with InnoDB tables. MariaDB is refused. The server cannot
  check a certificate of a private CA.

**Backups added after the database was created.** First add the Barman Cloud plugin to `spec.plugins` of the
`Cluster` object, with `name: barman-cloud.cloudnative-pg.io`, `isWALArchiver: true` and
`parameters.barmanObjectName` set to your ObjectStore. Then set `database.backup`. Without the first step the
ScheduledBackup appears and its backups cannot run.
