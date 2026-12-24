# Test the Kubernetes deployment on a temporary cluster

One command makes a Talos cluster in Docker, installs Shelly Manager on it as
an administrator does, checks what the design promises, and removes the cluster:

```sh
go run ./test/cluster --db sqlite
```

No CI job runs it. Run it when you change `deploy/kubernetes`, the database
upgrade or the restore command.

## You need

- Docker with `buildx`, and `mise`. The run gets its own `talosctl`, `kubectl`
  and `flux` through `mise exec`, in the versions that `test/cluster/tools.go` names.
- Internet access, for images and two pinned manifests.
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
  were not there before. It says what stays. The builder pulls its pinned
  BuildKit tag even when you have it, so your copy of that tag can change.
- The server in the cluster scans only `10.59.0.248/29`, which holds nothing.
  No real device is reached.

## Options

| Option | Effect |
| --- | --- |
| `--db` | the database; `sqlite` is the only one so far |
| `--dir` | where the run's files go |
| `--keep` | leave the cluster running; the run prints where its kubeconfig is |
| `--limit` | time limit of setup and proofs (default 1 hour); diagnosis and removal then have up to 13 minutes |
| `--min-free-mib` | start no run with less free space |

The run prints one line per step and proof: `PASS`, `FAIL` or `NOT RUN`, with
the time it took. It stops at the first failure. Its directory keeps `run.log`,
the `kubeconfig` and `talosconfig` of the removed cluster, `talos-patch.yaml` and
the backup it took. A failure after the cluster answered also writes
`diagnosis.txt` (objects, events and logs, no Secret); read it before you share
it.

Two commands of the guides are adapted to run without a person: the port forward
takes a free local port instead of `8080`, and the restore polls the pods of the
Job instead of watching them.

## What it proves

The server versions are the working tree and the last commit before database
upgrade step 4. The packages are made from `deploy/kubernetes` of the working
tree, without signatures.

| Proof | What it checks |
| --- | --- |
| install | the three objects give a ready server; Flux applies as `shelly-manager-reconciler` |
| change a parameter | new settings file, new pods; the old file is gone in the end |
| refused parameter | the ResourceSet says why; no pod changes |
| restart after a changed Secret | the old key stops working; Flux does not undo the restart |
| stop and start | no pod while stopped; the data is there afterwards |
| refused upgrade | a release that refuses the parameters changes nothing |
| interrupted upgrade | a server killed while it waits to upgrade is replaced and finishes |
| go back from a backup | `restore-job.yaml` and the older version bring the earlier data back |
| remove and install again | the volume stays, and the new installation reads it |

## What it does not prove

- The interrupted upgrade kills the server **while it waits for the database
  lock**, not in the middle of a step. A step cut off in the middle is covered by
  the code test `TestUpgrade_KilledProcessRecovers`.
- No device settings are applied during the upgrade.
- One worker node, `amd64` only.
- PostgreSQL, MySQL, more than one replica and a gateway are not built yet.
