# Install Shelly Manager on Kubernetes

You write one small file with parameters. Flux downloads the release, checks your parameters and installs the
server with the database and the route you chose.

This works from the first release that publishes the package `oci://ghcr.io/ginsys/shelly-manager/deploy`.

- [All parameters](kubernetes-parameters.md)
- [Upgrade, back up and restore](kubernetes-upgrade-and-recovery.md)

The commands below use the namespace `shelly-manager`, and `vX.Y.Z` for the version you install.

## What you need first

- **Flux 2.8 or later** with its source and kustomize controllers, and the kustomize-controller feature gate
  `CancelHealthCheckOnNewRevision`, which is off by default. Without the gate, setting the old version back
  after a failed upgrade can take effect only 45 minutes after the upgrade started, and a SQLite installation
  has no server in that time.
- **Flux Operator 0.53.0 or later.**
- For `exposure.type: httproute`: **Gateway API 1.4 or later**, and a Gateway that admits routes from this
  namespace, with an HTTPS listener whose certificate covers your host name, and a DNS name that points to it.
- For a PostgreSQL created for you: the **CloudNativePG** operator, and its Barman Cloud plugin for backups.
- For `metrics.serviceMonitor`: the **Prometheus Operator**.

## Who can do what in the namespace

The prerequisites give Flux an account that is limited to this namespace. The account can still reach more, in
two ways:

- It may create Kustomizations and ResourceSets. One without a `serviceAccountName` runs as the controller's
  own account, unless Flux and the Flux Operator run with `--default-service-account`.
- It may create Deployments. A pod can mount any Secret and use any ServiceAccount of the namespace, and can be
  privileged unless Pod Security forbids it.

So give nobody else write access to your parameter file, and use the namespace for nothing else.

## Install

1. Create the namespace.

   ```sh
   kubectl create namespace shelly-manager
   ```

2. Apply the prerequisites yourself.

   ```sh
   mkdir shelly-manager-deploy
   flux pull artifact oci://ghcr.io/ginsys/shelly-manager/deploy:vX.Y.Z --output shelly-manager-deploy
   kubectl -n shelly-manager apply -k shelly-manager-deploy/prerequisites
   ```

3. Create the Secrets your parameters name. Each needs the keys listed under
   [Secrets you create](kubernetes-parameters.md#secrets-you-create). The smallest installation needs one:

   ```sh
   openssl rand -hex 32 | tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-manager-keys --from-file=admin-api-key=/dev/stdin
   ```

   The web page asks for this key. Read it back with:

   ```sh
   kubectl -n shelly-manager get secret shelly-manager-keys -o jsonpath='{.data.admin-api-key}' | base64 -d
   ```

4. With a route, create the certificate of the pod in a Secret, for example with cert-manager. It covers
   `shelly-manager.shelly-manager.svc`. For `httproute`, also put the CA that signed it into a ConfigMap as
   `ca.crt`. For `ingress`, also create the certificate that browsers see, for your host name, in the Secret that
   `exposure.tlsSecret` names.

5. Commit these three objects to the Git repository that Flux applies. This example uses a PostgreSQL created
   for you, two pods and a Gateway:

   ```yaml
   apiVersion: source.toolkit.fluxcd.io/v1
   kind: OCIRepository
   metadata: {name: shelly-manager, namespace: shelly-manager}
   spec:
     interval: 10m
     url: oci://ghcr.io/ginsys/shelly-manager/deploy
     ref: {tag: vX.Y.Z}                 # the version, only here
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

   The smallest installation is SQLite with one pod. Its parameters are these, and nothing else:

   ```yaml
   adminKeySecret: shelly-manager-keys
   discovery:
     networks: ["192.168.1.0/24"]
   ```

6. Wait, then open the web page once. Ready means that the database and the server work, and with `httproute`
   that the gateway accepted the route. DNS and the public certificate are outside what Flux can see.

   ```sh
   kubectl -n shelly-manager wait --for=condition=Ready kustomization/shelly-manager-install --timeout=45m
   kubectl -n shelly-manager get resourceset shelly-manager
   ```

   A refused parameter shows as a message on the ResourceSet.

Without a route, reach the server from your machine with
`kubectl -n shelly-manager port-forward service/shelly-manager 8080`.

**Network.** The pods must reach your Shelly devices over HTTP.

## Change

Edit the parameters and commit. The server pods are replaced. A new parameter file that is refused changes
nothing: the pods keep running and the ResourceSet shows the reason. For a new version or another database, read
[Upgrade, back up and restore](kubernetes-upgrade-and-recovery.md) first.

## Remove

Delete the three objects. The SQLite volume (`shelly-manager-data`) and a created PostgreSQL
(`shelly-manager-db`) stay, and a new installation in the same namespace uses them again. Delete them yourself
when you no longer need them. Your Secrets and the prerequisites stay too.

## The Wi-Fi agent

A Wi-Fi agent in the cluster is not available yet. Run it on a machine near your new devices, as
[Run the Wi-Fi agent in a container](wifi-agent.md) describes.

## Coming from the old Kustomize files

Releases before this package shipped Kustomize files. An installation made with them keeps running and is not
converted. To move a SQLite installation: back it up, install anew, and restore.

1. In the old installation, create a database backup on the Backup Management page and download it.
2. Stop the old server, and install as above in a new namespace, so that the old volume stays as it is.
3. In the new installation, create one backup. That makes the directory for backups on the new volume.
4. Copy your file there, under the name it was downloaded with.

   ```sh
   kubectl -n shelly-manager cp <file> <server pod>:/data/exports/data/backups/<file>
   ```

5. [Restore it](kubernetes-upgrade-and-recovery.md#restore-sqlite).

With PostgreSQL, dump the old database and load the dump into the new one with the commands under
[Restore](kubernetes-upgrade-and-recovery.md#restore).
