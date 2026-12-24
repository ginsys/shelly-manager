# Install Shelly Manager on Kubernetes without Flux

You download the YAML files of a release, write your settings in a small folder of your own, and apply that
folder with `kubectl apply -k`. If you use Flux, take [the Flux route](kubernetes.md): it checks your values
and does more of the work.

The commands below use the namespace `shelly-manager`, and `vX.Y.Z` for the version you install.

## What you need first

- **kubectl 1.21 or later.** Your folder uses Components.
- A cluster with a default StorageClass, for SQLite.
- Pods that can reach your Shelly devices over HTTP.
- For a route: an Ingress controller, or **Gateway API 1.4 or later** with a Gateway that admits routes from
  this namespace, and a DNS name that points to it.

## Get the files of a release

**The first release after v0.7.0-beta.1 is the first one with this download.** v0.7.0-beta.1 and older
releases have no such file, so for them the first `curl` command below fails.

```sh
mkdir -p shelly && cd shelly
curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/shelly-manager-kubernetes-vX.Y.Z.tar.gz
curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS &&
  rm -rf release && mkdir release && tar -xzf shelly-manager-kubernetes-vX.Y.Z.tar.gz -C release
```

The download has a checksum and no signature; the Flux package is signed.

## Your folder

Make `mine` beside `release`. An upgrade replaces `release` and never `mine`.

```text
shelly/
  release/                      the files of one release: do not edit them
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

Keep `managed_deployment: true` and `agent_enrolment: strict`. Without the first the server starts even with no
admin key, which leaves the whole API open, any website may call it from a browser, and the Prometheus address
is open. Without the second an agent can register with no key of its own that you approved.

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
| `shelly-manager-keys` | `admin-api-key` | always |
| `shelly-manager-database` | `password` (PostgreSQL) or `dsn` (MySQL, the whole connection text) | external database |
| `shelly-manager-database-ca` | `ca.crt` | a database certificate of your own CA |
| `shelly-manager-tls` | `tls.crt`, `tls.key` | a route |
| `shelly-manager-public-tls` | `tls.crt`, `tls.key` | a route by Ingress |
| `shelly-agent-key` | `agent-api-key` | an agent outside the cluster |

## Install

1. Create the namespace and `shelly-manager-keys`, and read the key back: steps 1 and 3 of
   [the Flux route](kubernetes.md#install) are the same here.
2. Apply the volume, then the server. With an external database, leave out the first command.

   ```sh
   kubectl apply -k mine/storage
   kubectl apply -k mine
   kubectl -n shelly-manager rollout status deployment/shelly-manager
   ```

3. Open `http://localhost:8080` while this runs, and give the admin key:

   ```sh
   kubectl -n shelly-manager port-forward service/shelly-manager 8080
   ```

## Change a setting

Edit `mine/shelly-manager.yaml`, then:

```sh
kubectl apply -k mine
kubectl -n shelly-manager rollout status deployment/shelly-manager
```

The pods are replaced. **Nothing checks your values before they are applied.** With SQLite, a setting that the
server refuses leaves you with no server until you correct it; `kubectl -n shelly-manager logs
deployment/shelly-manager` says why.

A changed Secret does not replace the pods. Restart the server with
`kubectl -n shelly-manager rollout restart deployment/shelly-manager`. If a key leaked, stop the server first,
as under [Go back](#go-back), and start it again with `kubectl apply -k mine`.

A renewed CA of your database in `shelly-manager-database-ca` needs no restart: new connections use it.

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

Replace in `mine/shelly-manager.yaml`, with your host name:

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

## Upgrade

Upgrade one release at a time, and read its release notes.
**[Back up](kubernetes-upgrade-and-recovery.md#back-up) before every upgrade: an upgrade of the database cannot
be undone.**

1. [Get the files](#get-the-files-of-a-release) of the new version. This replaces `release`.
2. Apply, and wait:

   ```sh
   kubectl apply -k mine
   kubectl -n shelly-manager rollout status deployment/shelly-manager
   ```

With SQLite the old pod stops before the new one starts, so there is a short stop. With PostgreSQL or MySQL a
new pod starts before an old one stops. If the new server does not become ready, or you skip a release, stop the
server first (step 1 of [Go back](#go-back)) and then apply.

## Go back

First get the files of the older version and `kubectl apply -k mine`. The older server checks by itself whether
it may use the database. If it may, it becomes ready, and you are done.

If it does not become ready, get the files of the newer version again, and go back with the backup you made
before the upgrade. Everything written after the backup is lost.

1. Stop the server, and wait until the second command shows no pod:

   ```sh
   kubectl -n shelly-manager scale deployment/shelly-manager --replicas=0
   kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
   ```

2. [Restore](#restore), with the `release` folder of the version you ran last.
3. Get the files of the older version, then `kubectl apply -k mine`. This starts the server again.

## Restore

Stop the server first (step 1 of [Go back](#go-back)). Stop an agent too, and after the restore cancel the old
tasks: [why](kubernetes-upgrade-and-recovery.md#restore).

- **SQLite:** follow steps 2 to 4 of [Restore SQLite](kubernetes-upgrade-and-recovery.md#restore-sqlite), with
  `release/restore-job.yaml` where they say `shelly-manager-deploy/restore-job.yaml`.
- **External PostgreSQL or MySQL:**
  [the same commands as with Flux](kubernetes-upgrade-and-recovery.md#restore-an-external-postgresql-or-mysql).

To start the server afterwards with the same version: `kubectl apply -k mine`.

## Remove

```sh
kubectl delete -k mine
```

The SQLite volume, your Secrets and older settings ConfigMaps stay. `kubectl apply -k mine` installs again and
reads the same volume. To delete the data too: `kubectl delete -k mine/storage`. Deleting the namespace deletes
the volume.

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
