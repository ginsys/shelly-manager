# Test the Kubernetes deployment on a temporary cluster

One command makes a Talos cluster in Docker, installs Shelly Manager on it as
an administrator does, checks what the design promises, and removes the cluster.
It takes one database per run:

```sh
go run ./test/cluster --db sqlite
go run ./test/cluster --db postgres
go run ./test/cluster --db cnpg
go run ./test/cluster --db mysql
```

No CI job runs it. Run it when you change `deploy/kubernetes`, the database
upgrade or the restore command.

## Without Flux

`--route kubectl` follows [Install on Kubernetes without Flux](../guides/kubernetes-without-flux.md) on a
cluster that has a StorageClass and no Flux, with `--db sqlite` (one pod) or `--db postgres` (external, two
pods, a certificate of the run's CA):

```sh
go run ./test/cluster --route kubectl --db sqlite
go run ./test/cluster --route kubectl --db postgres
```

The reader's folder comes from the YAML blocks of the page, and every `kubectl` command the run types has to be
on the page. The page's download commands run as they are, except `curl`: no release holds the two versions of a
run, so the files are made from the working tree with the script of the release, and a stand-in for `curl`
takes them, for an address of that release only.

| Proof | What it checks |
| --- | --- |
| install | the page's folder gives a ready server; its address answers with the web page and the device list |
| change a setting | `apply -k` replaces the pods, and they read the new file |
| restart after a changed Secret | the old key stops working |
| stop, and start with apply | `apply -k` starts a server that was scaled to 0 |
| upgrade | the newer files upgrade the database and the server logs that it encrypted what is stored; with PostgreSQL the servers stop first |
| go back to the older files, restore first | after the restore the older files run on the earlier data, and the newer files work again |
| a wrong setting (`sqlite`) | no server, the page's log command says why, and the corrected file brings it back |
| go back from a backup | the restore of the page and the older files bring the earlier data back |
| remove and install again | `delete -k mine` keeps the volume and the Secret; `delete -k mine/storage` removes the claim |

With SQLite both ways back move the upgraded database aside inside the restore Job first, so the backup stays as it
is. This run also gives the Secret of the key an empty `encryption-key-old`, which counts as none.

A route, an agent and MySQL are checked by rendering only (`internal/deploytest`).

## You need

- Docker with `buildx`, and `mise`. The run gets its own `talosctl`, `kubectl`
  and `flux` through `mise exec`, in the versions that `test/cluster/tools.go` names.
- Internet access, for images and pinned manifests.
- 15 GB of free space and about 10 GB of free memory.
- The network `10.59.0.0/24` must not be in use. The run stops before it starts
  if a route or a Docker network of your computer covers any of it.

## What it touches

- It writes to the cluster that it made, and to no other: before the first write
  it checks that the kubeconfig leads to the control plane container of this run.
  It does not read `~/.kube` or `~/.talos`.
- Its files are in a new temporary directory, or in a new directory under
  `--dir`; `kubectl` keeps its cache there too. `mise` keeps the programs it
  installed, and Go its build cache.
- It removes its containers, network, volumes, image builder and the images that
  were not there before. It says what stays. The builder's BuildKit image is
  pinned by its digest, so the run moves no tag of yours.
- The server in the cluster scans only `10.59.0.248/29`, which holds nothing.
  No real device is reached.
- The Wi-Fi agent talks to the D-Bus of its node, which is a container. Before
  the run starts it, it checks that no node has the `/run` of your computer.

## Options

| Option | Effect |
| --- | --- |
| `--db` | the database: `sqlite` (default), `postgres` (external), `cnpg` (PostgreSQL that the installation creates with CloudNativePG) or `mysql` (external) |
| `--dir` | where the run's files go |
| `--keep` | leave the cluster running; the run prints where its kubeconfig is |
| `--limit` | time limit of setup and proofs (default 1 hour); diagnosis and removal then have up to 13 minutes |
| `--min-free-mib` | start no run with less free space |

A full run took about 11 minutes with SQLite, 13 with an external PostgreSQL,
14 with MySQL and 18 with CloudNativePG, image builds included, on one developer
machine that had other work.

The run prints one line per step and proof: `PASS`, `FAIL` or `NOT RUN`, with
the time it took. It stops at the first failure. Its directory keeps `run.log`,
the `kubeconfig` and `talosconfig` of the removed cluster, `talos-patch.yaml` and,
with `sqlite` and `cnpg`, the backup it took. A failure after the cluster
answered also writes `diagnosis.txt` (objects, events and logs, no Secret); read
it before you share it. A failed proof under load also writes the log of every
server pod that it saw, `server-<pod>.log`; a pod that lived only a few seconds
can be missing.

An external database is one pod in its own namespace of the test cluster.
PostgreSQL serves TLS with a certificate of the run's CA, and the installation
gets that CA (`caBundleSecret`).
The external PostgreSQL is version 17, and the one the installation creates is
the version the package names, 16, so the two cover both.

To show what the database kept, the proofs write configuration templates with
`sqlite`, and devices with the other databases, because the previous version
cannot list a template on PostgreSQL. The devices have addresses in the range
that holds nothing.

The MySQL connection text has `parseTime=true` from the installation on,
because the previous version does not add it and cannot read a time column
without it.

Some commands of the guides are adapted to run without a person: the port forward
takes a free local port instead of `8080`, the restore of SQLite polls the pods
of the Job instead of watching them, the commands for an external database run in
its pod, and MySQL takes its password from `MYSQL_PWD` instead of the prompt
of `-p`.

## What it proves

The server versions are the working tree and the last commit before database
upgrade step 4. The packages are made from `deploy/kubernetes` of the working
tree, without signatures.

With every database:

| Proof | What it checks |
| --- | --- |
| install | the three objects give a ready server; Flux applies as `shelly-manager-reconciler` |
| change a parameter | new settings file, new pods; the pods read the new file |
| restart after a changed Secret | the old key stops working; Flux does not undo the restart |
| stop and start | no pod while stopped; the data is there afterwards |
| interrupted upgrade | a server killed while it waits to upgrade is replaced; the upgrade finishes, and a server logs that it encrypted what is stored |
| go back | the guide's restore commands and the older version bring the earlier data back |
| remove and install again | the data stays, and the new installation reads it |

With `sqlite` also:

| Proof | What it checks |
| --- | --- |
| refused parameter | the ResourceSet says why; no pod changes |
| refused upgrade | a release that refuses the parameters changes nothing |
| restore with the Job as shipped | `restore-job.yaml` with only the file name set, on the upgraded database: the earlier records are back, and the log of the server that then runs has no line that it encrypted |
| the Wi-Fi agent's pod | on this tree's server again, on nodes without a Wi-Fi card: it is `Pending` while no node fits, and the installation reads ready; with the selector corrected a new pod runs, says that the card cannot be used and waits for approval; `agent.enabled: false` removes it, and the server's pods stay. Then with `adminAuth: none` and `agentPort.enabled` the agent registers on port 8081 and port 8080 lists it as `pending`; port 8080 refuses the agent's health request with `403`, and port 8081 answers it and has neither the web page nor the agent list |

In the proof "go back", the restore Job of SQLite first moves the upgraded database aside: this is the one change
to its command.

With `postgres`, `cnpg` and `mysql` also:

| Proof | What it checks |
| --- | --- |
| upgrade | after a stop the new version upgrades the database and logs that it encrypted what is stored |
| scale to 3, upgrade with 3 pods | three pods, counted by their PodDisruptionBudget; after a stop they upgrade the database |
| replace 3 pods under load | on the encrypted database no request fails while the pods are replaced |

Here the servers stop before each upgrade from the previous version, which knows no encryption key.

With `cnpg` also: an edit of the `Cluster` object stays after a parameter change
and a reconcile.

With `mysql` also: after the last upgrade the connection text in the Secret
loses `parseTime`, as the server's documents write it, and the restarted server
reads and writes.

**The load** is four pods that list devices and create and delete configuration
templates. Two keep their connections, two open one per request. Each sends two
requests a second and at most 900, because the server refuses more than 1000
requests an hour from one address. A run fails when a pod has sent all 900 before
the change ended, and when one request fails, a `429` included; a list without
the device written at the installation is a failed request. The result line
gives the number of requests and how many the HTTP client sent again by itself.

## What it does not prove

- The interrupted upgrade kills the server **while it waits for the database
  lock**, not in the middle of a step. A step cut off in the middle is covered by
  the code test `TestUpgrade_KilledProcessRecovers`.
- A rolling upgrade from one version to the next, without a stop. That is proven again once the older version in
  the test knows the encryption key.
- No device settings are applied while the pods are replaced.
- No load above the server's rate limit.
- That the server refuses a database certificate that it should not trust.
- No failover of the database, and no backup of a created PostgreSQL to an object
  store.
- One worker node, `amd64` only.
- The agent with a Wi-Fi card: Talos Linux has no Wi-Fi support, so nothing
  here uses a card or NetworkManager, and no agent is approved.
- A gateway route, and the signed package of a real release. Both run on an
  installation of the project's owner since v0.7.0-beta.1; a gateway here would
  test the gateway more than this project.
