# Install Shelly Manager on Kubernetes

**You do not use Flux?** Then follow
[Install Shelly Manager on Kubernetes without Flux](kubernetes-without-flux.md). This page needs Flux.

You write one small file with parameters. Flux downloads the release, checks your parameters and installs the
server with the database and the route you chose.

This works from the first release that publishes the package `oci://ghcr.io/ginsys/shelly-manager/deploy`.

- [All parameters](kubernetes-parameters.md)
- [Upgrade, back up and restore](kubernetes-upgrade-and-recovery.md)

This page uses the namespace `shelly-manager`, also as the second part of names such as
`shelly-manager.shelly-manager.svc`, and `vX.Y.Z` for the version you install. With another namespace, write yours in
both places.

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
- A private registry with a certificate of your own CA works only when Flux's source-controller and your nodes
  already trust that CA: the package has no setting for it.

## Who can do what in the namespace

The prerequisites give Flux an account that is limited to this namespace. The account can still reach more, in
two ways:

- It may create Kustomizations and ResourceSets. One without a `serviceAccountName` runs as the controller's
  own account, unless Flux and the Flux Operator run with `--default-service-account`.
- It may create Deployments and StatefulSets. Their pods can mount any Secret and use any ServiceAccount of the
  namespace, and can be privileged unless Pod Security forbids it.

So give nobody else write access to your parameter file, and use the namespace for nothing else.

## Install

1. Create the namespace.

   ```sh
   kubectl create namespace shelly-manager
   ```

2. Apply the prerequisites yourself.

   ```sh
   mkdir -p shelly-manager-deploy
   flux pull artifact oci://ghcr.io/ginsys/shelly-manager/deploy:vX.Y.Z --output shelly-manager-deploy &&
     kubectl -n shelly-manager apply -k shelly-manager-deploy/prerequisites
   ```

3. Create the Secrets your parameters name. Each needs the keys listed under
   [Secrets you create](kubernetes-parameters.md#secrets-you-create). The smallest installation needs two: the
   admin key, which you sign in with (none [without an admin key](#without-an-admin-key)), and the encryption
   key, which encrypts your devices' saved passwords.

   ```sh
   openssl rand -hex 32 | tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-manager-keys --from-file=admin-api-key=/dev/stdin
   openssl rand -base64 32 | tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-manager-encryption --from-file=encryption-key=/dev/stdin
   ```

   With an admin key, the web page asks for it. Read it back with:

   ```sh
   kubectl -n shelly-manager get secret shelly-manager-keys -o jsonpath='{.data.admin-api-key}' | base64 -d
   ```

   **Keep a copy of the encryption key outside the cluster,** such as in a password manager. Without it nobody
   can read the saved passwords, also not from a backup. This shows it:

   ```sh
   kubectl -n shelly-manager get secret shelly-manager-encryption -o jsonpath='{.data.encryption-key}' | base64 -d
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
       encryptionKeySecret: shelly-manager-encryption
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
   encryptionKeySecret: shelly-manager-encryption
   discovery:
     networks: ["192.168.1.0/24"]
   ```

   A digest on your OCIRepository pins the installer only: step 2 and the installer download the release by its
   version tag.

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

## Without an admin key

Set `adminAuth: none` in your parameters and leave `adminKeySecret` out. Then you need no `shelly-manager-keys`
Secret, and the web page asks for no key. The encryption key stays: `encryptionKeySecret` is still required.

**Anybody who reaches the server can use it, and can download a backup that holds the saved passwords.** Do this
only where something else decides who reaches it: a sign-in proxy that is the only way in, or a network where you
trust everybody.

- The server refuses requests that another website makes your browser send. A website that points its own name at
  your server's address (DNS rebinding) gets past that check; a sign-in proxy stops it, a closed network does not.
- A proxy in front keeps the `Host` header, or the address your browser uses is the `hostname` parameter.
- The Wi-Fi agent needs [a port of its own](#the-agents-own-port) here. Without it the server closes the agent's
  addresses, and `agent.enabled` is refused. With it, **anybody who reaches the first port can approve an agent and
  start a provisioning task.**

## Change

Edit the parameters and commit. The pods that the change reaches are replaced. A new parameter file that is refused changes
nothing: the pods keep running and the ResourceSet shows the reason. For a new version or another database, read
[Upgrade, back up and restore](kubernetes-upgrade-and-recovery.md) first.

## Remove

Delete the three objects. The SQLite volume (`shelly-manager-data`) and a created PostgreSQL
(`shelly-manager-db`) stay, and a new installation in the same namespace uses them again. Delete them yourself
when you no longer need them. Your Secrets and the prerequisites stay too.

## The Wi-Fi agent

The agent gives a new device its first settings over Wi-Fi, as [Run the Wi-Fi agent in a container](wifi-agent.md)
describes. The package can run one agent in the cluster, on a node near your new devices. An agent outside the
cluster works as well, and needs only `agentKeySecret` here. With `adminAuth: none`, both need
[the agent's own port](#the-agents-own-port).

Before you choose the cluster:

- The pod uses the node's network and its D-Bus socket. A namespace with Pod Security has to be `privileged` for
  that, and then it allows such pods for the server too. If you do not want that, run the agent outside the cluster.
- The node needs what [the agent guide](wifi-agent.md#what-the-machine-needs) names, without Docker: NetworkManager
  with polkit, and one Wi-Fi card that nothing else needs. Talos Linux has no Wi-Fi support, so a Talos node cannot
  do this: the pod runs there, and its log says `The Wi-Fi card cannot be used`.
- The polkit rule cannot name one card: whoever controls the pod can change every network connection of the node,
  the one you reach it by too.
- The pod's settings were tried in a container, and the pod has run in a test cluster, both without a Wi-Fi card.

To set it up:

1. On the node, make the agent's user and add the polkit rule: steps [1](wifi-agent.md#1-make-the-agents-user) and
   [2](wifi-agent.md#2-allow-that-user-to-use-networkmanager) of the agent guide.
2. Create the agent's key and its seed. The seed is the agent's identity, a secret.

   ```sh
   openssl rand -hex 32 | tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-agent-key --from-file=agent-api-key=/dev/stdin
   seed=$(docker run --rm --network none ghcr.io/ginsys/shelly-provisioner:vX.Y.Z ./shelly-provisioner seed) &&
     printf '%s' "$seed" |
     kubectl -n shelly-manager create secret generic shelly-agent-seed --from-file=agent-seed=/dev/stdin
   unset seed
   ```

3. Create the certificate of the pod and the ConfigMap with its CA, as in step 4 of [Install](#install), also when
   you have no route. The server then speaks only HTTPS, over `port-forward` too. Without a route, add `localhost`
   to the names of the certificate, or your browser warns at `https://localhost:8080`, where you approve the agent.
4. Add to your parameters. Name one node: with labels that fit several, the pod can move to another card.

   ```yaml
   internalTLSSecret: shelly-manager-tls
   internalTLSCAConfigMap: shelly-manager-ca
   agentKeySecret: shelly-agent-key
   agent:
     enabled: true
     nodeSelector: {kubernetes.io/hostname: worker-2}
     interface: wlan1                  # nmcli device status on the node lists the names
     seedSecret: shelly-agent-seed
   ```

**Then check the agent yourself.** The installation reads ready also when the agent does not run on its node, so
that a node cannot stop an install or an upgrade. An object that Kubernetes refuses is different: then the
installation is not ready.

```sh
kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-agent
kubectl -n shelly-manager get pod shelly-agent-0 -o jsonpath='{.spec.containers[0].image}'
kubectl -n shelly-manager logs shelly-agent-0
```

After an upgrade, the package's own image names the new version: until then you read the old pod. The pod
`shelly-agent-0` reads `Running`, and its log shows a fingerprint. The **Wi-Fi agents** card on the web page's
**Admin** page shows the same one as pending: compare them and approve it. What it looks like when something is wrong:

| You see | Cause, and where to read it |
|---|---|
| no pod | `kubectl -n shelly-manager describe statefulset shelly-agent`: its events say why, for example Pod Security |
| no StatefulSet, or a change that does not arrive | The ResourceSet shows a refused parameter. Or `kubectl -n shelly-manager describe kustomization shelly-manager-agent` shows what Kubernetes refused, such as a wrong node label or a request above its limit |
| `Pending` | No node fits `agent.nodeSelector`: `kubectl -n shelly-manager describe pod shelly-agent-0` |
| `ContainerCreating` that stays | In the same `describe`: the node has no D-Bus socket, or a Secret, the ConfigMap or one of their keys is missing |
| `The Wi-Fi card cannot be used` in the log | The `problem` field says why: the card's name, NetworkManager, or the user of step 1 |
| `Failed to register with API server` in the log | The error says why, for example a certificate that does not cover the server's name, or another CA |

Correct the parameter and commit: the pod is replaced, also one that waits as `Pending`. If the old pod stays, delete
it with `kubectl -n shelly-manager delete pod shelly-agent-0`.

**Never two agents,** unless you force it. Kubernetes makes a new agent pod only when the old one is gone. So a
node that is lost keeps its pod, and no other starts. Power a node off before you remove it from the cluster: with the
node, Kubernetes removes the pod, and a new agent can start while the old one still runs. A forced delete does not
wait for the old agent to stop either: only once you are sure that the node is off, remove the pod with
`kubectl -n shelly-manager delete pod shelly-agent-0 --force --grace-period=0`.

`agent.enabled: false` removes the agent and changes nothing else.

## The agent's own port

The Wi-Fi agent can have a port of its own. That port takes the agent's requests and nothing else: no web page and no
approval. So the first port can stand behind a sign-in proxy that the agent does not pass. Without an admin key, the
agent works only this way.

| Service and port | What it is for | Who may reach it |
|---|---|---|
| `shelly-manager`, 8080 | the web page and the API, approval included | you; without an admin key, only those you trust, such as your sign-in proxy |
| `shelly-manager-agent`, 8081 | the agent's requests, with the agent key | your agent |

**The package makes no network policy.** Every pod of your cluster can reach both ports. Without an admin key, any of
them can approve an agent. So switch the port on with your admin key still set (`adminKeySecret`), and set
`adminAuth: none` **last**: when a NetworkPolicy of your own closes port 8080 and leaves 8081 to your agent, a try
from another pod gets no answer, and any route of yours asks for a sign-in. Where you run without a key now, first
create the Secret `shelly-manager-keys` ([Install](#install), step 3). Then set `adminKeySecret: shelly-manager-keys`
and take `adminAuth: none` out, in one change.

To switch it on. Where your parameters name a Secret for the certificate or the agent's key already, keep that Secret
and its name in these steps:

1. Create the agent's key in the Secret `shelly-agent-key`, as in step 2 of [The Wi-Fi agent](#the-wi-fi-agent).
2. **First** create the certificate of the pod in the Secret `shelly-manager-tls`, or add to the one you have, and
   wait until the Secret holds it. It covers `shelly-manager.shelly-manager.svc` and
   `shelly-manager-agent.shelly-manager.svc`; for an agent outside the cluster, add the name or address that it will
   use, `localhost` if you open the web page with `port-forward`, and the name your own proxy connects to, if it
   checks it. On an installation that already runs the agent's pod, the pod moves to the new name as soon as the port
   is on.
3. Add to your parameters:

   ```yaml
   internalTLSSecret: shelly-manager-tls
   agentKeySecret: shelly-agent-key
   agentPort:
     enabled: true
   ```

An agent in the cluster uses the new port by itself. For an agent outside the cluster, set
`agentPort.serviceType: LoadBalancer`, with `agentPort.annotations` where your load balancer needs them, or point a
route of your own that speaks HTTPS to the Service. `kubectl -n shelly-manager get service shelly-manager-agent`
shows the address; the installation reads ready also when your cluster gives none. The agent's address is then
`https://<name>:8081`, or the address of your own route.

`internalTLSSecret` also makes the first port HTTPS: a proxy of your own and `port-forward` reach it with `https://`.

## Coming from the old Kustomize files

Releases before this package shipped Kustomize files. An installation made with them keeps running and is not
converted. To move a SQLite installation: back it up, install anew, and restore.

1. In the old installation, create a database backup on the Backups page (in an older version Backup Management) and download it.
2. Stop the old server, and install as above in a new namespace, so that the old volume stays as it is. From here
   on, and in the restore, write that namespace wherever a command says `-n shelly-manager`.
3. In the new installation, create one backup. That makes the directory for backups on the new volume.
4. Copy your file there, under the name it was downloaded with.

   ```sh
   kubectl -n shelly-manager cp <file> <server pod>:/data/exports/data/backups/<file>
   ```

5. [Restore it](kubernetes-upgrade-and-recovery.md#restore).

With PostgreSQL, dump the old database and load the dump into the new one with the commands under
[Restore](kubernetes-upgrade-and-recovery.md#restore).
