# Install Shelly Manager on Kubernetes without Flux

You download the YAML files of a release, write your settings in a small folder of your own, and apply that
folder with `kubectl apply -k`. If you use Flux, take [the Flux route](kubernetes.md): it checks your values
and does more of the work.

The commands below use the namespace `shelly-manager`, and `vX.Y.Z` for the version you install.

## What you need first

- **kubectl 1.27 or later.** An older one may not render your folder.
- A cluster with a default StorageClass, for SQLite.
- Pods that can reach your Shelly devices over HTTP.
- For a route: an Ingress controller, or **Gateway API 1.4 or later** with a Gateway that admits routes from
  this namespace, and a DNS name that points to it.

## Get the files of a release

**The first release after v0.7.0-beta.1 is the first one with this download.** v0.7.0-beta.1 and older
releases have no such file, so for them the first `curl` command below fails.

Make one folder for Shelly Manager, and run every command of this page in it:

```sh
mkdir -p shelly && cd shelly
```

Then, for each release:

```sh
curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/shelly-manager-kubernetes-vX.Y.Z.tar.gz &&
  curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/SHA256SUMS &&
  grep ' shelly-manager-kubernetes-vX.Y.Z.tar.gz$' SHA256SUMS | sha256sum -c - &&
  rm -rf release && mkdir release && tar -xzf shelly-manager-kubernetes-vX.Y.Z.tar.gz -C release
```

The download has a checksum and no signature; the Flux package is signed.

## Your folder

Make `mine` beside `release`. An upgrade replaces `release` and never `mine`.

```text
shelly/
  release/                      the files of one release: an upgrade replaces them
  mine/
    kustomization.yaml          what to install
    shelly-manager.yaml         your settings
    storage/kustomization.yaml  the SQLite volume
```

This is the smallest installation: SQLite and one pod.

`mine/kustomization.yaml`

<!-- direct: sqlite mine/kustomization.yaml -->
```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: shelly-manager
resources:
  - ../release/base
configMapGenerator:
  - name: shelly-manager-settings
    files: [shelly-manager.yaml]
patches:
  # No Prometheus Operator needed, and no disruption budget with one pod.
  - patch: |-
      $patch: delete
      apiVersion: monitoring.coreos.com/v1
      kind: ServiceMonitor
      metadata: {name: shelly-manager}
  - patch: |-
      $patch: delete
      apiVersion: policy/v1
      kind: PodDisruptionBudget
      metadata: {name: shelly-manager}
```

`mine/shelly-manager.yaml`

<!-- direct: settings mine/shelly-manager.yaml -->
```yaml
server: {host: 0.0.0.0, port: 8080}
logging: {level: info, format: text, output: stdout}
database: {provider: sqlite, dsn: /data/shelly.db}
discovery:
  networks: ["192.168.1.0/24"]   # your networks
  enable_mdns: false
security: {managed_deployment: true, agent_enrolment: strict}   # keep both
sync: {export_base_dir: /data/exports}
```

Keep `managed_deployment: true` and `agent_enrolment: strict`. Each of them stops the start when there is no
admin key and no `admin_auth: none`, which would leave the whole API open. Without the first, any website may
also call the API from a browser, and the Prometheus address is open. Without the second, an agent can register
with no key of its own that you approved.

### Without an admin key

**Anybody who reaches such a server can use it.** Read [when this is safe](kubernetes.md#without-an-admin-key)
first. Add these two changes to your folder, and create no `shelly-manager-keys` Secret (the
`shelly-manager-encryption` one stays). The Wi-Fi agent then needs
[a port of its own](#the-agents-own-port), and with it **anybody who reaches port 8080 can approve an agent.**

<!-- direct: no-key set mine/shelly-manager.yaml -->
```yaml
security: {admin_auth: none, managed_deployment: true, agent_enrolment: strict}
```

<!-- direct: no-key add mine/kustomization.yaml -->
```yaml
patches:
  - patch: |-
      apiVersion: apps/v1
      kind: Deployment
      metadata:
        name: shelly-manager
      spec:
        template:
          spec:
            containers:
              - name: server
                env:
                  - name: SHELLY_SECURITY_ADMIN_API_KEY
                    $patch: delete
```

`mine/storage/kustomization.yaml`

<!-- direct: sqlite mine/storage/kustomization.yaml -->
```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: shelly-manager
resources:
  - ../../release/options/storage
```

## Secrets

Your folder holds no secret. Create the Secrets in the cluster, with these names and keys:

| Secret | Keys | When |
|---|---|---|
| `shelly-manager-keys` | `admin-api-key` | always, except [without an admin key](#without-an-admin-key) |
| `shelly-manager-encryption` | `encryption-key`; `encryption-key-old` only while you [replace a key](kubernetes-upgrade-and-recovery.md#replace-the-encryption-key) | always: the server does not start without it |
| `shelly-manager-database` | `password` (PostgreSQL) or `dsn` (MySQL, the whole connection text) | external database |
| `shelly-manager-database-ca` | `ca.crt` | a PostgreSQL certificate of your own CA |
| `shelly-manager-tls` | `tls.crt`, `tls.key` | a route |
| `shelly-manager-public-tls` | `tls.crt`, `tls.key` | a route by Ingress |
| `shelly-agent-key` | `agent-api-key` | an agent outside the cluster, or [the agent's own port](#the-agents-own-port) |

The `dsn` of MySQL reads like `user:password@tcp(db.example.org:3306)/shelly?tls=true`. Without `tls=true` the
server connects in plain text when the database offers no TLS. A CA of your own cannot be given for MySQL.

## Install

1. Create the namespace, `shelly-manager-encryption` and, with an admin key, `shelly-manager-keys`, and keep a
   copy of the encryption key: steps 1 and 3 of [the Flux route](kubernetes.md#install) are the same here.
2. Apply the volume, then the server. With an external database, leave out the first command.

   ```sh
   kubectl apply -k mine/storage &&
     kubectl apply -k mine &&
     kubectl -n shelly-manager rollout status deployment/shelly-manager
   ```

3. Open `http://localhost:8080` while this runs, and give the admin key if there is one:

   ```sh
   kubectl -n shelly-manager port-forward service/shelly-manager 8080
   ```

   With [a route](#a-route) the pod speaks HTTPS only: open the address of your route instead. With
   [the agent's own port](#the-agents-own-port) and no route, open `https://localhost:8080`.

## Change a setting

Edit `mine/shelly-manager.yaml`, then:

```sh
kubectl apply -k mine &&
  kubectl -n shelly-manager rollout status deployment/shelly-manager
```

The pods are replaced. **Nothing checks your values before they are applied.** With SQLite, a setting that the
server refuses leaves you with no server until you correct it; `kubectl -n shelly-manager logs
deployment/shelly-manager` says why.

A changed Secret does not replace the pods. Restart the server with
`kubectl -n shelly-manager rollout restart deployment/shelly-manager`. If a key leaked, stop the server first,
as under [Go back](#go-back), and start it again with `kubectl apply -k mine`.

Two renewals need no restart: a new certificate in `shelly-manager-tls`, and a new CA of your PostgreSQL in
`shelly-manager-database-ca`. The server reads both again by itself.

## An external PostgreSQL or MySQL

Use this `mine/kustomization.yaml` for two pods. You need no `mine/storage`.

<!-- direct: database mine/kustomization.yaml -->
```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: shelly-manager
resources:
  - ../release/base
replicas:
  - {name: shelly-manager, count: 2}
configMapGenerator:
  - name: shelly-manager-settings
    files: [shelly-manager.yaml]
patches:
  # No Prometheus Operator needed.
  - patch: |-
      $patch: delete
      apiVersion: monitoring.coreos.com/v1
      kind: ServiceMonitor
      metadata: {name: shelly-manager}
```

With one pod, set `count: 1` and add the `PodDisruptionBudget` patch of the smallest installation.
`(pods + 1) x max_open_conns` must stay below the connections your database has free.

Then add the lines of your database. **Add** a line under the key of the same name in `mine/kustomization.yaml`.
**Replace** the key of the same name in `mine/shelly-manager.yaml`.

### PostgreSQL

Add to `mine/kustomization.yaml`:

<!-- direct: postgresql add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/postgresql
```

Replace in `mine/shelly-manager.yaml`:

<!-- direct: postgresql set mine/shelly-manager.yaml -->
```yaml
database:
  provider: postgresql
  dsn: postgresql://pg.example.org:5432/shelly   # your host, port and database
  username: shelly
  options: {sslmode: verify-full}
  max_open_conns: 8
```

If your own CA signed the certificate of the database, also add to `mine/kustomization.yaml`:

<!-- direct: database-ca add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/database-ca
```

and use this `database` in `mine/shelly-manager.yaml`:

<!-- direct: database-ca set mine/shelly-manager.yaml -->
```yaml
database:
  provider: postgresql
  dsn: postgresql://pg.example.org:5432/shelly
  username: shelly
  options: {sslmode: verify-full, sslrootcert: /etc/shelly-database-ca/ca.crt}
  max_open_conns: 8
```

### MySQL

Version 8.0.17 or later. Add to `mine/kustomization.yaml`:

<!-- direct: mysql add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/mysql
```

Replace in `mine/shelly-manager.yaml`:

<!-- direct: mysql set mine/shelly-manager.yaml -->
```yaml
database: {provider: mysql, max_open_conns: 8}
```

## A route

The traffic from the gateway to the pod is HTTPS. Create the certificate of the pod in `shelly-manager-tls`,
for example with cert-manager. It covers `shelly-manager.shelly-manager.svc`. Add to `mine/kustomization.yaml`:

<!-- direct: route add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/pod-tls
```

Replace in `mine/shelly-manager.yaml`, with your host name. [Without an admin key](#without-an-admin-key), keep
`admin_auth: none` in this `security`:

<!-- direct: route set mine/shelly-manager.yaml -->
```yaml
server:
  host: 0.0.0.0
  port: 8080
  tls: {cert_file: /etc/shelly-tls/tls.crt, key_file: /etc/shelly-tls/tls.key}
security:
  managed_deployment: true
  agent_enrolment: strict
  cors: {allowed_origins: ["https://shelly.example.org"]}
  # So that request limits count the real client, give the addresses of your gateway:
  # use_proxy_headers: true
  # trusted_proxies: ["10.0.0.0/8"]
```

Then add one of the two to `mine/kustomization.yaml`, under the keys of the same name.

### By Ingress

Create the certificate that browsers see in `shelly-manager-public-tls`. Your controller has to speak HTTPS to
the pod; the annotation below is the one of ingress-nginx.

<!-- direct: ingress add mine/kustomization.yaml -->
```yaml
resources:
  - ../release/options/exposure-ingress
patches:
  - patch: |-
      apiVersion: networking.k8s.io/v1
      kind: Ingress
      metadata:
        name: shelly-manager
        annotations:
          nginx.ingress.kubernetes.io/backend-protocol: HTTPS
      spec:
        ingressClassName: nginx
        tls:
          - hosts: [shelly.example.org]
            secretName: shelly-manager-public-tls
        rules:
          - host: shelly.example.org
            http:
              paths:
                - {path: /, pathType: Prefix, backend: {service: {name: shelly-manager, port: {name: http}}}}
```

### By Gateway

Put the CA that signed the certificate of the pod into the ConfigMap `shelly-manager-ca` as `ca.crt`. Name your
Gateway, its HTTPS listener and your host:

<!-- direct: gateway add mine/kustomization.yaml -->
```yaml
resources:
  - ../release/options/exposure-httproute
patches:
  - patch: |-
      apiVersion: gateway.networking.k8s.io/v1
      kind: HTTPRoute
      metadata:
        name: shelly-manager
      spec:
        parentRefs:
          - {name: internal, namespace: gateway, sectionName: https}
        hostnames: [shelly.example.org]
```

## An agent outside the cluster

[The Wi-Fi agent](wifi-agent.md) can run on a machine near your new devices. It reaches the server over your
route. Create a Secret `shelly-agent-key` with the key `agent-api-key`, and add to `mine/kustomization.yaml`:

<!-- direct: agent-key add mine/kustomization.yaml -->
```yaml
patches:
  - patch: |-
      apiVersion: apps/v1
      kind: Deployment
      metadata:
        name: shelly-manager
      spec:
        template:
          spec:
            containers:
              - name: server
                env:
                  - name: SHELLY_SECURITY_AGENT_API_KEY
                    valueFrom:
                      secretKeyRef:
                        name: shelly-agent-key
                        key: agent-api-key
```

## The agent's own port

The agent can have a port of its own, 8081, at the Service `shelly-manager-agent`. It takes the agent's requests and
nothing else. So port 8080 can stand behind a sign-in proxy that the agent does not pass.
[What each port is for](kubernetes.md#the-agents-own-port). [Without an admin key](#without-an-admin-key), the agent
works only this way, and **anybody who reaches port 8080 can approve an agent and start a provisioning task.** Every
pod of your cluster can reach it. So add the port with your admin key still set, and take the key out **last**: when a
NetworkPolicy of your own closes port 8080 and leaves 8081 to your agent, a try from another pod gets no answer, and
any route of yours asks for a sign-in. Where you run without a key now, create `shelly-manager-keys` and take those two
changes out for these steps.

First:

1. Do [An agent outside the cluster](#an-agent-outside-the-cluster) for the agent key.
2. Create the certificate of the pod in `shelly-manager-tls`. It covers `shelly-manager.shelly-manager.svc`, the
   name or address that the agent will use and, without a route, `localhost`. With [a route](#a-route) you have this
   Secret already: add the agent's name, and wait until the Secret holds the new certificate.

Without a route, add the certificate to `mine/kustomization.yaml`; with a route it is there already:

<!-- direct: pod-certificate add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/pod-tls
```

Add the port to `mine/kustomization.yaml`, under the key of the same name:

<!-- direct: agent-port add mine/kustomization.yaml -->
```yaml
components:
  - ../release/direct/agent-port
```

Replace `server` in `mine/shelly-manager.yaml`:

<!-- direct: agent-port set mine/shelly-manager.yaml -->
```yaml
server:
  host: 0.0.0.0
  port: 8080
  agent_port: 8081
  tls: {cert_file: /etc/shelly-tls/tls.crt, key_file: /etc/shelly-tls/tls.key}
```

Apply with `kubectl apply -k mine`. Both ports then speak HTTPS only. The Service is `ClusterIP`: for an agent outside
the cluster, change its type to `LoadBalancer` with a patch, or point a route of your own that speaks HTTPS to it.
The agent's address is `https://<name>:8081`, or the address of your own route.

**To go back to a release without this port:** it has no `direct/agent-port` and serves an agent on port 8080, only
where an admin key is set. Without one, first create `shelly-manager-keys` and take the two changes of
[Without an admin key](#without-an-admin-key) out of your folder. Take that line, any patch of that Service and
`server.agent_port` out too, and delete the Service with
`kubectl -n shelly-manager delete service shelly-manager-agent` and any route of your own to it. Then point the agent
at an address of port 8080 that it reaches without a sign-in. Where there is none, stop the agent.

## Upgrade

Upgrade one release at a time, and read its release notes.
**[Back up](kubernetes-upgrade-and-recovery.md#back-up) before every upgrade: an upgrade of the database cannot
be undone.**

**Coming from v0.7.0-beta.10 or older?** Do [that section](#from-v070-beta10-or-older) instead.

When you skip a release, stop the server first (step 1 of [Go back](#go-back)), and then do these steps.

1. [Get the files](#get-the-files-of-a-release) of the new version. This replaces `release`.
2. Apply, and wait:

   ```sh
   kubectl apply -k mine &&
     kubectl -n shelly-manager rollout status deployment/shelly-manager
   ```

With SQLite the old pod stops before the new one starts, so there is a short stop. With PostgreSQL or MySQL a
new pod starts before an old one stops.

If the new server does not become ready, look why, as under [Go back](#go-back). Stop the server and apply again
only when the log of the new pod says `Database upgrade is waiting for these servers to stop`. For any other
reason, such as an image that cannot be fetched, correct that reason instead. The server writes that line at
log level `info`: with the level `warn` or `error` it does not appear, so set `info` to see it.

### From v0.7.0-beta.10 or older

The server does not start without an encryption key, and every older server must be stopped before the new one
starts. Do not upgrade as above, but so:

1. [Back up](kubernetes-upgrade-and-recovery.md#back-up). The backup holds your stored passwords readable: keep
   it where nobody else can read it.
2. Put your encryption key in the Secret `shelly-manager-encryption`, and keep a copy of it outside the cluster.
   [Step 2 of the Flux route](kubernetes-upgrade-and-recovery.md#from-v070-beta10-or-older) has the command, for a
   new key and for one you have already.
3. Stop the server (step 1 of [Go back](#go-back)), and every other server and command that uses this database.
4. Do the two upgrade steps above.
5. Look in the logs for `Stored passwords are now encrypted with key`.

   ```sh
   kubectl -n shelly-manager logs -l app.kubernetes.io/name=shelly-manager --tail=-1 --prefix
   ```

   Where the line is not there (log level `warn` or `error`, or an earlier start did the work), reload the Devices
   page, and look again half a minute after your devices show: there is neither "Passwords are stored readable" nor "The list of passwords to
   enter again could not be loaded". By then the page has its answer or has given up.

To replace the key later, see [Replace the encryption key](kubernetes-upgrade-and-recovery.md#replace-the-encryption-key),
with these differences:

- Stop the server as in step 3 above, and start it with `kubectl apply -k mine`.
- With more than one pod, set `count: 1` in `mine/kustomization.yaml` first. At the end set your count again, and
  apply once more.
- To restart the server after you took the old key out, run
  `kubectl -n shelly-manager rollout restart deployment/shelly-manager`.

## Go back

A release that does not know `admin_auth` needs an admin key: before you go back to one, create
`shelly-manager-keys` and take the two changes of [Without an admin key](#without-an-admin-key) out of your folder.

With [the agent's own port](#the-agents-own-port), read its last paragraph first.

**Going back to v0.7.0-beta.10 or older from a newer version, do not try the older tag first:** get the files of
the older version, do not apply them yet, and start with the numbered steps below.

First get the files of the older version and `kubectl apply -k mine`. The older server checks by itself whether
it may use the database. If it may, it becomes ready, and you are done.

If it does not become ready, look why. List the pods, and read the log of the one that is not ready, with its
name for `<pod>`:

```sh
kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
kubectl -n shelly-manager logs <pod>
```

Restore only when that log says `the database needs a newer version of shelly-manager`. For any other reason,
such as an image that cannot be fetched, do not restore: correct that reason instead.

If no new pod appears at all, there is no log to read: `kubectl -n shelly-manager get events` says why, for
example a quota of your namespace.

For that restore, keep the files of the older version, and go back with the backup you made before the
upgrade. Everything written after the backup is lost.

1. Stop the server, and every other server and command that uses this database. Stop a Wi-Fi agent too, and
   cancel the old set-ups before you start it again: [why](kubernetes-upgrade-and-recovery.md#restore). Wait until
   the second command shows no pod:

   ```sh
   kubectl -n shelly-manager scale deployment/shelly-manager --replicas=0 &&
     kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
   ```

2. Restore, with the `release` folder of the **older** version, which only releases after v0.7.0-beta.1 have as a
   download. With SQLite, do
   [Go back with SQLite](kubernetes-upgrade-and-recovery.md#go-back-with-sqlite), with `release/restore-job.yaml`,
   and of [Restore SQLite](kubernetes-upgrade-and-recovery.md#restore-sqlite) its steps 2 to 4 only.
   With PostgreSQL or MySQL, [load your dump into a new, empty database](#restore).
3. `kubectl apply -k mine`. This starts the server again.

## Restore

Stop the server first (step 1 of [Go back](#go-back)). Stop an agent too, and after the restore cancel the old
tasks: [why](kubernetes-upgrade-and-recovery.md#restore).

- **SQLite:** follow steps 2 to 4 of [Restore SQLite](kubernetes-upgrade-and-recovery.md#restore-sqlite), with
  `release/restore-job.yaml` where they say `shelly-manager-deploy/restore-job.yaml`. The Job reads the backup
  from the volume. These steps do not copy a file from your machine onto a new volume.
- **External PostgreSQL or MySQL:**
  [the same commands as with Flux](kubernetes-upgrade-and-recovery.md#restore-an-external-postgresql-or-mysql).
  Where they and the backup commands name values of the Flux route, take [yours](#your-database-values).

To start the server afterwards with the same version: `kubectl apply -k mine`. Not when you
[go back](#go-back): continue with step 3 there, or the newer server upgrades the restored database again.

<a id="your-database-values"></a>**Your database values.** For PostgreSQL, `<host>`, `<port>` and `<database>`
are in `database.dsn`, and `<user>` is `database.username`, both in `mine/shelly-manager.yaml`; a CA of your own
is the `ca.crt` of `shelly-manager-database-ca`. For MySQL all four are in the `dsn` of your Secret.

## Remove

```sh
kubectl delete -k mine
```

The SQLite volume, your Secrets and older settings ConfigMaps stay. `kubectl apply -k mine` installs again and
reads the same volume. To delete the data too: `kubectl delete -k mine/storage`, which deletes the claim of the
volume; deleting the namespace does the same. Where the reclaim policy of your StorageClass is `Retain`, the
volume and its data stay even then.

`kubectl apply -k` removes nothing. When you take a line out of your folder, such as a route, delete its objects
yourself.

## What this route does not do

- It checks no value and no combination before you apply.
- It makes no PostgreSQL for you.
- It does not run the Wi-Fi agent in the cluster.
- It sets up no metrics, no ServiceMonitor and no mail password.
- It has nothing for a private registry.
- It removes nothing that you take out of your folder.
- The download has a checksum and no signature.
