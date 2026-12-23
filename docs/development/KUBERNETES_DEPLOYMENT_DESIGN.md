# Kubernetes deployment

Status: the owner validated this design on 23 December 2026 for ginsys/shelly-manager#951, with two conditions: a database
upgrade never interrupts a compatible running server, and recovery from an interrupted upgrade is tested. Nothing in it
is built yet. An installation on a real cluster and a test with a real device each need the owner's separate approval.

Facts about today's code were read at commit 62e7e64e. "You" is the person who installs Shelly Manager.

## 1. What you get

You write one small file with parameters. Flux downloads the release, checks your parameters and installs Shelly
Manager with the database and the options you chose.

```text
your Git                                cluster
--------                                -------
OCIRepository (the version) ---------->  shelly-manager/deploy:<version>
Kustomization "install" -------------->  ResourceSet of that version
ResourceSetInputProvider (parameters)       |  checks the parameters, then creates:
                                            v
                         1. source    -> the same version, fixed
                         2. database  -> PostgreSQL by CloudNativePG  (only if you ask for it)
                         3. app       -> settings, server, Service
                         4. route     -> HTTPRoute or Ingress         (only if you ask for it)
                            agent     -> Wi-Fi agent                  (only if you ask for it)
```

Each part waits for the part before it.

**What you can choose:**

| Option | Values | Default |
|---|---|---|
| Database | `sqlite`; `postgresql`, existing or created for you; `mysql`, existing | `sqlite` |
| Number of server pods | 1 with SQLite; 1 or more with PostgreSQL or MySQL | 1 |
| Access from outside | `none`, `httproute` (Gateway API), `ingress` | `none` |
| Wi-Fi agent | off, or on for the nodes you name | off |
| Agent outside the cluster | a Docker Compose file, for a machine outside the cluster | separate file |

**Databases.** These three are the ones Shelly Manager supports today. There is no plan for a fourth in the code or
in the open issues. Any other value is refused with a message. A new database later means one new value here.

## 2. What must change in the server first

Today's code runs well as one pod. Several pods and upgrades without a stop need these changes. They come first in the
build, so that the first published package supports several pods from day one.

| Today | Why it matters | Change |
|---|---|---|
| Every pod upgrades the database when it starts, in two places and with no lock (`internal/database/manager.go`, `internal/configuration/service.go:30`). The second place only logs a failure | Two pods that start together can collide, and a half-upgraded database can go unseen | All changes happen in one place, under one database lock (section 6) |
| The database does not record its version, and no server knows about the others | An old server can run on a newer database and nobody sees it | Record both (section 6) |
| Exports are files on one pod | Another pod cannot serve or delete them | Store the file in the database |
| Each pod remembers export and import results and looks there first (`internal/sync/engine.go`) | A deleted export can still show up through another pod | The database record decides. The full list of changes stays part of the answer to the import itself |
| `/healthz` queries the database and always answers 200 | It can hang with the database and never reports a fault | A liveness check without a database query; readiness also checks the database version |
| The server stops cleanly only when the drift schedule is on | An upgrade cuts running requests | Always finish running requests before stopping |
| The API refuses every request that carries `X-Forwarded-Proto` or `X-Forwarded-Host` (`internal/api/middleware/validation.go:61`) | Most gateways and Ingress controllers add the first one, so the web page would load and its data would not | Accept both headers and do not use their values |
| The server speaks only plain HTTP | The admin key is readable between the gateway and the pod | The server can serve HTTPS with a certificate from a Secret, and picks up a renewed one without a restart |
| The live metrics connection sent the admin key in its address (`internal/metrics/websocket_key.go`) | Gateways often log addresses, and then the key is in a log | A key that works once and for a short time (done: `POST /api/v1/metrics/ws-key`, 30 seconds) |
| The setting for trusted gateways has no effect, and the server believes any address a caller sends (`internal/api/middleware/security.go:826`) | A caller can avoid the request limit, which is what slows down guessing the admin key | Use the address of the connection, and the sent address only from a trusted gateway |
| A saved device login is protected by a lock inside one pod (`internal/service/service.go:852`, `1305`) | With two pods, a new login can be erased when another pod is just refused with the old one | Write only if the record is still the one that was read |
| An empty admin key leaves the whole API open | A Secret with an empty value would do that unseen | A setting "managed deployment" (`security.managed_deployment`): the server refuses to start without an admin key |
| The admin key, and metrics on or off, can be changed while the server runs. Only one pod changes, until its restart | Pods would disagree | In a managed deployment the server refuses both changes and says where to make them |
| Without a host name the server accepts every web origin | Any web page could call it from your browser | In a managed deployment an empty list means none but the server's own page |
| The Prometheus address needs no key | Anyone who reaches the server can read it | It gets its own key (`security.metrics_api_key`). Without that key it is closed in a managed deployment |

**What stays separate per pod, and why that is acceptable:** request limits, the limit on notifications per hour, live
updates in the web page, a running discovery, the connections to devices, and the hourly cleaning of old agent records. With three pods the
effective limits can be three times as high. A discovery stops when its pod stops, and you start it again. Metrics are
also counted per pod; the numbers read from the database, such as devices with drift, are the same in every pod, so do
not add those up.

**What already works with several pods:** applying settings, the drift schedule, and the agent's registration and
tasks. They use the database.

## 3. The manifests

Plain Kubernetes files, with no template language in them. They replace the present `deploy/kubernetes/kustomize`,
whose production variant would not work: it starts three pods without the lock on a volume for one node, and its
monitoring asks port 9090, where nothing listens.

```text
deploy/kubernetes/
  base/                              server Deployment, Service, ServiceAccount
  options/storage/                   PersistentVolumeClaim (SQLite only)
  options/postgres-cloudnativepg/    CloudNativePG Cluster
  options/exposure-httproute/        HTTPRoute, BackendTLSPolicy
  options/exposure-ingress/          Ingress
  options/agent/                     agent Deployment
  prerequisites/                     the rights Flux needs (you apply these)
  install/                           ResourceSet
deploy/docker/agent/                 compose.yaml for an agent outside Kubernetes
```

**The server pod.** It keeps today's protection: user 10001, read-only file system, no extra rights, and no access to
the Kubernetes API. The paths it writes to are set explicitly: the volume with SQLite, temporary space otherwise.

| Check | Path | Effect |
|---|---|---|
| Startup | liveness path, up to 15 minutes | Leaves time for a database upgrade |
| Liveness | new path without a database query | Restarts a server that hangs, and not one whose database is away |
| Readiness | `/readyz` | Sends no traffic until the database answers and its version fits |

**Replacing pods** follows from the database:

| Database | Volume | Pods | Method |
|---|---|---|---|
| `sqlite` | one, for one node | exactly 1 | Stop the old pod, then start the new one (a short stop) |
| `postgresql`, `mysql` | none | 1 or more | Start one new pod, then stop an old one. Never fewer pods than you asked for |

A stopping pod gets 6 minutes, because applying settings to many devices may take 5. While pods are replaced, the web
page may ask you to load it again.

**Each release has its own settings file,** with the release and a checksum in its name. An old pod that restarts during an
upgrade still finds the file it was made for. The ResourceSet makes this file itself, because it removes old objects only
after the new pods are ready. A Flux Kustomization removes them before that check.

With two or more pods, a PodDisruptionBudget keeps one running while nodes are maintained, and the pods prefer
different nodes.

**What removal leaves in place.** The SQLite volume and a created PostgreSQL each have their own Flux Kustomization with
`prune: false`, so Flux never deletes them: not when you remove Shelly Manager, and not when you switch the option off.
The PostgreSQL also carries `ssa: IfNotPresent`, so Flux never changes it after creation. A new installation in the same namespace uses both again.

### 3.1 Shared with Bronzeward

Bronzeward is another project of the same owner, a platform for Talos Linux machines ([ginsys/bronzeward](https://github.com/ginsys/bronzeward)).

Both deployments use the same conventions, so that you learn them once:

- The three objects you write, their names, and the version in one place, the tag of your OCIRepository.
- The directory layout, the signed package and the exact signer.
- Parameter names for the host name, pods, stop, database, access, certificates, backups and images.
- `external` or `in-cluster` for a service; what is created in the cluster is created once and is then yours.
- Pod checks, one settings file per release, upgrades under a lock, and never a version change together with a start.
- With two or more pods: one always stays up during maintenance, and they prefer different nodes.

**Different, because the applications differ.** Shelly Manager has SQLite, MySQL, the Wi-Fi agent, discovery and
metrics. Bronzeward has a secret store, sign-in through an identity provider, and a separate web container.

## 4. The package

**Name:** `oci://ghcr.io/ginsys/shelly-manager/deploy`, with the release version as its tag. There is no moving tag
such as `latest`, and the release run refuses to replace a version that exists.

**The release run makes it.** It writes the version and the exact digests of the two images into the files, publishes
the package next to the images, and signs it with cosign without a stored key. The signing job stands in this
repository's own `release.yml`, not in a shared workflow, so the signature names that file. Flux accepts only a signature by the
release workflow on both downloads. You can switch the second check off for a private registry that does not copy
signatures.

**The version stands in one place:** your OCIRepository. The ResourceSet in the package carries the same version and
creates a second source fixed to it, with the version in its name and the same signature check. So new server files are applied only after the new
version has accepted your parameters and its files have arrived.

**If the new version refuses your parameters,** the pods keep running as they are, and the ResourceSet shows the reason.
Until you repair the parameters or set the old tag back, no other parameter change takes effect either.

## 5. What you write

**Needed first:**

- The Flux Operator with Flux's source and kustomize controllers, and a namespace.
- `prerequisites/`: a ServiceAccount that limits Flux to this namespace and these kinds of objects.
- The Secrets of section 5.2. For a created PostgreSQL also the CloudNativePG operator.
- For `httproute`: a Gateway that admits routes from this namespace, with an HTTPS listener whose certificate covers
  your host name, and a DNS name that points to it.
- With a route: a certificate for the pod itself, for example from cert-manager.

This example uses a PostgreSQL created for you, two pods and a Gateway:

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata: {name: shelly-manager, namespace: shelly-manager}
spec:
  interval: 10m
  url: oci://ghcr.io/ginsys/shelly-manager/deploy
  ref: {tag: v0.8.0}                 # the version, only here
  verify:                            # without this block Flux checks no signature
    provider: cosign
    matchOIDCIdentity:
      - issuer: '^https://token\.actions\.githubusercontent\.com$'
        subject: '^https://github\.com/ginsys/shelly-manager/\.github/workflows/release\.yml@refs/heads/main$'
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: shelly-manager-install, namespace: shelly-manager}
spec:
  interval: 10m
  sourceRef: {kind: OCIRepository, name: shelly-manager}
  path: ./install
  targetNamespace: shelly-manager
  serviceAccountName: shelly-manager-reconciler
  prune: true
  wait: true
  timeout: 45m
---
apiVersion: fluxcd.controlplane.io/v1
kind: ResourceSetInputProvider
metadata: {name: shelly-manager, namespace: shelly-manager}
spec:
  type: Static
  defaultValues:
    hostname: shelly.example.org
    replicas: 2
    adminKeySecret: shelly-manager-keys
    internalTLSSecret: shelly-manager-tls
    internalTLSCAConfigMap: shelly-manager-ca
    database:
      type: postgresql
      provisioning: in-cluster
    discovery:
      networks: ["192.168.1.0/24"]
    exposure:
      type: httproute
      gateway: {name: internal, namespace: gateway, sectionName: https}
```

The smallest installation is SQLite with one pod: `adminKeySecret` and `discovery.networks`, and nothing else.

**Who writes the parameters is an administrator of this installation.** That person can choose another image, and an
image can read the Secrets of the pod. So give nobody else write access to this file, and use the namespace for nothing
else.

### 5.1 All parameters

| Name | Default | What it sets |
|---|---|---|
| `adminKeySecret` | required | Secret with the admin key |
| `hostname` | required with a route | Host name of the route, and the only web origin the server accepts |
| `replicas` | `1` | Number of server pods |
| `stopped` | `false` | `true` runs no server pod, for a restore or an upgrade that needs a stop |
| `database.type` | `sqlite` | `sqlite`, `postgresql`, `mysql` |
| `database.provisioning` | `external` | For PostgreSQL: `external` or `in-cluster`. MySQL is always external |
| `database.host`, `port`, `name`, `user` | host required; `5432`; `shelly`; `shelly` | External PostgreSQL |
| `database.sslMode` | `verify-full` | External PostgreSQL |
| `database.passwordSecret` | required for external PostgreSQL | See section 5.2 |
| `database.dsnSecret` | required for MySQL | See section 5.2 |
| `database.maxOpenConns` | `8` | PostgreSQL and MySQL: connections per pod, at least 2. (Pods + 1) x this number must stay below what the database has free |
| `database.instances` | `1` | `in-cluster`, at creation. 3 survives the loss of a node |
| `database.storage.size`, `class` | `5Gi`, cluster default | `in-cluster`, at creation |
| `database.backup.objectStore`, `schedule` | none | `in-cluster`, at creation: an existing Barman ObjectStore, and when to back up. Needs CloudNativePG's Barman Cloud plugin |
| `storage.size`, `class` | `1Gi`, cluster default | The volume, only with SQLite |
| `discovery.networks` | required | Networks to scan, such as `192.168.1.0/24` |
| `discovery.mdns` | `false` | Multicast search. It does not cross a normal pod network |
| `exposure.type` | `none` | `none`, `httproute`, `ingress` |
| `exposure.gateway.name`, `namespace`, `sectionName` | required for `httproute` | `sectionName` is the HTTPS listener. The package cannot check that it is one |
| `exposure.ingressClassName`, `tlsSecret`, `annotations` | cluster default; required; none | For `ingress`. Most controllers need an annotation to speak HTTPS to the pod |
| `exposure.trustedProxies` | none | Addresses of the gateway, so that request limits count the real client. Without it, all users behind the gateway share one limit |
| `internalTLSSecret` | required with a route | Certificate of the pod, for the traffic from the gateway. It covers `shelly-manager.<namespace>.svc` |
| `internalTLSCAConfigMap` | required for `httproute` | The CA that signed it, as `ca.crt`. The Gateway API reads it only from a ConfigMap |
| `caBundleSecret` | none | Private CA of an external PostgreSQL |
| `agent.enabled` | `false` | One Wi-Fi agent in the cluster (section 7) |
| `agent.nodeSelector`, `interface`, `seedSecret` | required when enabled | The node, its Wi-Fi card, and the agent's identity |
| `agentKeySecret` | required for any agent | Secret with the agent key, also for an agent outside the cluster |
| `metrics.keySecret` | none | Opens the Prometheus address for this key |
| `metrics.serviceMonitor` | `false` | Creates a Prometheus ServiceMonitor. Needs `metrics.keySecret` and the Prometheus Operator |
| `opnsenseSecret`, `smtpSecret` | none | Passwords for these two integrations |
| `settings` | none | Other server settings, only from a fixed list without secrets: discovery, logging, drift, notifications, and the address and user for mail and OPNsense |
| `images.server`, `images.agent`, `images.postgres`, `source.url` | from the package | For a private registry. `images.postgres` is read at creation |
| `source.verify` | `true` | Signature check of the second download |
| `imagePullSecret` | none | For a private registry. Your OCIRepository needs its own reference to it |
| `resources.server`, `resources.agent` | today's values | CPU and memory |

### 5.2 Secrets you create

| Parameter | Keys in the Secret |
|---|---|
| `adminKeySecret` | `admin-api-key` |
| `internalTLSSecret` | `tls.crt`, `tls.key` |
| `database.passwordSecret` | `password` |
| `database.dsnSecret` | `dsn`: the whole MySQL connection text, with user, password and TLS option |
| `caBundleSecret` | `ca.crt` |
| `agentKeySecret` | `agent-api-key` |
| `agent.seedSecret` | `agent-seed`: one per agent, never shared |
| `metrics.keySecret` | `metrics-api-key` |
| `opnsenseSecret` | `api-key`, `api-secret` |
| `smtpSecret` | `password` |

MySQL differs because the server accepts its user and password only inside the connection text. No parameter holds a
secret value, and `settings` accepts no setting that could hold one or that changes the protection of the server. How
the Secrets reach the cluster is your choice.

### 5.3 How parameters are checked

- **Wrong value or combination:** the ResourceSet stops with a message, such as `replicas: SQLite supports exactly 1`.
- **Misspelled name:** also refused. Flux itself has no list of valid names, so the template holds one, and a test
  keeps that list equal to the table above.
- **Changed parameter:** the server pods are replaced.
- **Changed Secret:** the pods are not replaced. Restart the server with
  `kubectl rollout restart deployment/shelly-manager`. While the pods are replaced, some accept the old key and some
  the new one. If a key leaked, use `stopped: true` instead, so that the old key is dead at once. For the agent key,
  change it in the agent too and restart the agent.

## 6. The database

**SQLite.** One file on the volume. Backups from the web page sit on the same volume, so copy them elsewhere.

**PostgreSQL, existing.** You give host, name, user and Secret. The tests run on PostgreSQL 16.

**PostgreSQL, created for you.** One CloudNativePG cluster. The password and certificate are made and connected for
you. **It is created once and then it is yours:** a later Shelly Manager release does not change or restart it. Change
its size, version or backup on the Cluster object itself, not through the parameters.

**With one instance the database is not highly available.** When its node stops or is maintained, all server pods are
without a database until it is back. That is the default because it is enough for many installations. Set
`database.instances: 3` when it is not.

**MySQL, existing.** Version 8.0.17 or later. In a managed deployment the server refuses an older version and MariaDB.
Outside it, it only logs a warning. The TLS option in the connection text is yours to set; the server cannot check a
certificate of a private CA for MySQL. The package creates no MySQL
server.

### How an upgrade of the database works

**Who upgrades.** The first new pod that gets the database lock. The others wait. If the pod or its connection dies,
the database releases the lock and the next pod takes over.

**How a server knows that an older version still runs.** Every server writes a row with its version
into the database when it starts and renews it every few seconds. A row that is not renewed for a minute counts as
gone. The database also holds the oldest server version that may use it. A server reads that before it changes anything
and again at each readiness check, so an old server that wakes up late stops taking requests.

**An upgrade never interrupts a running server that may use the result.** Three rules keep this true:

- A step holds a table lock only for a moment. It waits a few seconds for the lock at most, gives up, and tries again, so
  that requests never queue behind it. Large changes to existing rows run in small parts.
- The upgrade ends connections only of servers that may no longer use the database, never of a compatible one.
- A step that cannot keep these rules is not a step for a running system: that release needs a stop and says so.

*The test:* on PostgreSQL and MySQL, the previous release serves requests and applies settings during the whole upgrade.
No request may fail because of the upgrade.

**What a new server does with that:**

| Situation | What happens |
|---|---|
| The change only adds something, and the servers that still run may use the result | It upgrades while they serve |
| The change would break a server that still runs | It changes nothing, says which servers still run, and does not become ready |
| The database is newer than this server allows | It changes nothing and does not start |

**What if an upgrade fails halfway?** The upgrade is a list of numbered steps, and the database records
each finished step. PostgreSQL and SQLite undo a failed step completely. MySQL cannot do that, so each MySQL step is
written so that it can run again. The old pods keep serving, because an old pod stops only after a new one is ready.

**How it recovers by itself.** The failed pod restarts and continues at the first unfinished step.
A short fault, such as a lost connection, repairs itself. A step that fails every time does not: the new pod never
becomes ready, the old ones keep serving, and the ResourceSet shows the fault. Then you set the old tag back, which is
allowed because everything so far only added.

**What if a server was only cut off, and comes back after the upgrade?** It may still have work running that was made for
the old database. One rule covers all of it: **a server whose version may no longer use the database cannot reach it.**
Before a change that would break older servers, the upgrade does two things in this order:

1. It records the oldest version that may use the database from now on.
2. It ends the connections of every server that is older than that. PostgreSQL and MySQL let a user end its own
   connections, so Shelly Manager needs a database user of its own.

Each new connection checks that version before its first use, so the old server gets none. Its unfinished work fails and
is not saved. Settings that it was writing to a device cannot be taken back: that device stays marked as pending, and
you apply again, as happens today when a server loses its lock.

*The test:* cut a server off from the database while it applies settings, upgrade with another one, and connect the
first again. Nothing it still tries to write may arrive in the database.

**Recovery from an interrupted upgrade is tested, not assumed.** On all three databases, the test kills the server before,
during and after each step, and once more while it records the step. Then it starts a server again. Every time the
upgrade must finish, with no lost row and no step left half done, and a compatible old server must have kept serving.

With SQLite there is no old pod left to serve. There the way back is the restore of section 8.

**The rule for releases that makes this true:** a release only adds to the database, and may remove something only one
release later. A test starts the previous release on the upgraded database under load. A release that cannot keep the
rule says so in its notes and needs a stop.

**Changing to another database** moves no data. Always do it with `stopped: true`. Otherwise old and new pods write to
two databases at the same time.

## 7. The Wi-Fi agent

The agent connects a Wi-Fi card to the network of a new Shelly device and gives it its first settings. **While it does
that, the card leaves its current Wi-Fi network.** So it needs a card that the machine does not need for its own
connection.

**Today it is not safe on a machine that uses Wi-Fi, even with a second card.** It takes the first card it finds, and
it disconnects every active Wi-Fi connection (`internal/provisioning/network_linux.go`). Also, it reports "completed"
without checking that the device joined your network (`internal/provisioning/shelly_provisioner.go:599`).

**What the build changes:**

- **One card, by name.** Without that setting the agent does not start. It never touches another connection.
- **An honest result.** "Settings sent" and "device seen on your network" become two different answers.
- **`nmcli` in the image.** The agent steers NetworkManager with it, and the present image does not have it, so the
  agent works in no container today.

**You approve every agent.** Each agent has its own identity, made once with `shelly-provisioner seed`. The web page
shows its fingerprint, and the agent gets no work until you approve it. This is the existing `strict` mode, and the
package always sets it.

**Outside the cluster, with Docker.** The package's `compose.yaml` runs
one container on the host's network, with the host's D-Bus socket, the agent key and its identity as files. It reaches
the server through the HTTPS route. The container runs as its own user, and one rule on the host allows that user to
use NetworkManager and nothing else on that socket. You install that rule once.

**The machine also needs** that user, and the container must trust the certificate of your route; the Compose file can add
a private CA.

**The limit of that rule:** nothing found so far shows that it can name one card. So the choice of the card is kept by the agent's
own code, and a broken or taken-over agent could still change the network of that machine, the wired connection too.

**So a machine that does other work is for testing.** For permanent use, take a small separate machine with its own Wi-Fi
card, such as a Raspberry Pi, that does nothing else. It runs the same `compose.yaml`.

**The test before you use it:** with a second card, one full run with a real device while the machine's own connection is
watched. It may not be interrupted once. This test needs the owner's approval first, because it changes a device.

**In the cluster, optional.** Exactly one pod, on the node you name, with the same socket, the same rule and the host's
network. The old pod stops before a new one starts, so that two never share a card. The namespace must allow such pods, and then it
allows them for the server too.
**Talos nodes cannot do this:** Talos has no Wi-Fi support
([siderolabs/talos#14224](https://github.com/siderolabs/talos/issues/14224) is an open request).

## 8. Operating it

**Install.** Create the Secrets, commit the three objects of section 5, and wait until the install Kustomization is
ready. Ready means that the database and the server work and that the gateway accepted the route. Then open the web
page once: DNS and the public certificate are outside what Flux can see.

**Upgrade without a stop** (PostgreSQL or MySQL, one release at a time).

1. Back up the database. An upgrade cannot be undone. For a created PostgreSQL the guide gives the exact commands for a
   dump to a file.
2. Change the tag. Section 6 describes the rest.

**Upgrade with SQLite.** Back up, then change the tag. The old pod stops first by itself.

**Stop, change, start.** Use this when you skip a release, when the release notes ask for it, and for every restore.
**Never put two of these moves in one commit:** the parameters and the version reach the cluster separately, so the old
version could start again in between.

1. Set `stopped: true`. Wait until no server pod runs.
2. Change the tag. Wait until the ResourceSet is ready and the Deployment names the new image.
3. Set `stopped: false`.

If you forget the stop, the new server sees the old ones and changes nothing.

**Go back.** If the older version may still use the database, set the older tag. The older server checks this itself.
Otherwise restore the backup you made before the upgrade. Everything written after it is lost:

1. Stop, as above. The server does not need to work for this.
2. Restore.
   - *Created PostgreSQL:* put the dump back into the same cluster, with the commands of the guide.
   - *Existing PostgreSQL or MySQL:* with the tools you use for it.
   - *SQLite:* apply `restore-job.yaml` from the package. It runs the new command `shelly-manager restore`
     on the volume. The command checks the backup, keeps the present file beside it, and refuses while a server runs.
3. Set the older tag, and remove parameters that only the newer version knows. Wait, then start.

The scheduled backups of `database.backup` are for the loss of the whole database. CloudNativePG restores them into a
new cluster, which you then connect as an `external` one.

**Remove.** Delete the three objects. The SQLite volume and a created PostgreSQL stay. Delete them yourself when you no
longer need them.

**Network.** The pods must reach your Shelly devices over HTTP, and the machine that runs an external agent must reach
the server. With a route, traffic is encrypted up to the pod. Without a route and without `internalTLSSecret`, the
Service speaks plain HTTP inside the cluster.

**Metrics.** The address is `/api/v1/metrics/prometheus`. It answers only with the key of `metrics.keySecret`, from
inside and through the route.

## 9. Build order

Each step is one issue and one or more pull requests. Each step also updates the guides in `docs/`;
step 4 adds `kubernetes.md`, `kubernetes-parameters.md` and `kubernetes-upgrade-and-recovery.md`.

1. ([#955](https://github.com/ginsys/shelly-manager/issues/955)) **The database upgrade of section 6 and the restore command.** Test on all three databases: several servers start
   together; a step fails halfway; the lock is lost; an old server still runs; a server that was cut off comes back; the
   previous release serves during the whole upgrade; the server is killed at every step; a restore with no server running.
2. ([#956](https://github.com/ginsys/shelly-manager/issues/956)) **Exports in the database.** Test: export on one pod, download and delete on another.
3. ([#957](https://github.com/ginsys/shelly-manager/issues/957)) **The other server changes of section 2.** Test: requests continue while a server stops. The proxy headers are a bug
   today, and so is the trusted gateway setting. Both are fixed on their own
   ([ginsys/shelly-manager#954](https://github.com/ginsys/shelly-manager/issues/954)).
4. ([#958](https://github.com/ginsys/shelly-manager/issues/958)) **Manifests and ResourceSet**, with tests of every option and every refusal. The old Kustomize files go
   away, and so do the four README files under `deploy/` that describe Helm, kurel and the old layout.
5. ([#959](https://github.com/ginsys/shelly-manager/issues/959)) **Test on a temporary cluster,** for each database: install, change a parameter, upgrade under load, a refused
   upgrade, a restart after a changed Secret, an edit of the created database that must stay, go back from a dump, remove
   and install again. Scale to 3 with PostgreSQL and MySQL.
6. ([#960](https://github.com/ginsys/shelly-manager/issues/960)) **Publish and sign the package in the release run.** Test: a package signed by another workflow is refused, and
   one with no signature too.
7. ([#961](https://github.com/ginsys/shelly-manager/issues/961)) **The agent,** as in section 7. The test with a real device needs the owner's approval first.

**To settle in the build:**

- Step 1, settled in the build: a start waits 15 minutes in total; a server row is renewed every 5 seconds and counts for
  60; the database's clock measures that, so the clocks of the pods do not matter; a server's "version" is the highest
  upgrade step it knows; a database from before this change has no requirement and admits every server; every connection
  carries a tag with that step (PostgreSQL `application_name`, on MySQL a named lock), so connections of another program
  with the same database user are left alone.
- Step 2 is settled ([#956](https://github.com/ginsys/shelly-manager/issues/956)): one export is stored up to 32 MiB; a
  directory is stored as a zip; after each export, stored exports older than 30 days or beyond the newest 50 go.
- Step 3: the delay between "not ready" and stopping, so that the gateway notices first.
- Step 4: the exact rights for Flux; a volume that is only made when a pod uses it must not block the other parts; the
  time limits of each part, all longer than the 15 minutes for startup; long-lived connections through the gateway;
  an old pod that restarts halfway through an upgrade;
  lists of networks in one environment value; the check that a gateway
  accepted the route.
- Step 6: the signer in the example, checked against the first signature that a real release makes.
- Step 7: warnings of `nmcli` that today end up in the list of networks; the exact host rule, and whether it can name one card; whether Debian's container protection blocks the
  socket.

## 10. Alternatives not chosen

| Alternative | Why not |
|---|---|
| A Helm chart | The owner asked for plain manifests with a ResourceSet |
| A separate Job or init container for the database upgrade | The server would still need the lock, because Docker users start it without Kubernetes. One mechanism is enough |
| Exports on a shared volume | Many clusters have none |
| Exports in object storage | One more service to run and one more key, for small files |
| Automatic scaling by load | Nobody measured a load that needs it. `replicas` is enough |
| Creating a MySQL server | PostgreSQL covers "create one for me" |
| Version ranges for automatic upgrades | A database upgrade cannot be undone, so you choose the moment |

## 11. Decisions

1. SQLite is the default. PostgreSQL can be existing or created. MySQL must exist already.
2. A created PostgreSQL has one instance unless you ask for more, is created once, and is then yours.
3. Exports live in the database, and only SQLite has a volume.
4. An admin key is always required, and it is changed in its Secret, not in the web page.
5. With a route, the traffic up to the pod is always encrypted. This costs you one certificate.
6. Every agent needs your approval. There is no switch to turn that off.
7. The new manifests replace the present Kustomize files.
8. An upgrade without a stop goes one release at a time.

