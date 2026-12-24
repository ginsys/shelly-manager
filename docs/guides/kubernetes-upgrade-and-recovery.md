# Upgrade, back up and restore on Kubernetes

For an installation made as [Install Shelly Manager on Kubernetes](kubernetes.md) describes, in the namespace
`shelly-manager`.

## Back up

**Back up before every upgrade: an upgrade of the database cannot be undone.**

- **SQLite:** create a database backup on the Backup Management page and download it. The file has the same name
  on the volume as the download: note it, a restore needs it.
- **PostgreSQL created for you:** find the primary pod, and dump the database to a file on your machine.

  ```sh
  kubectl -n shelly-manager get pods -l cnpg.io/cluster=shelly-manager-db,cnpg.io/instanceRole=primary
  kubectl -n shelly-manager exec <primary pod> -c postgres -- pg_dump -Fc -d shelly > shelly.dump
  ```

- **External PostgreSQL:** `pg_dump -Fc -h <host> -U shelly -d shelly -f shelly.dump`
- **MySQL:** `mysqldump --single-transaction --no-tablespaces -h <host> -u shelly -p shelly > shelly.sql`

The scheduled backups of `database.backup` are for the loss of the whole database. CloudNativePG restores them
into a new cluster, which you then connect as an `external` one.

## Upgrade

Back up, then change the tag of your OCIRepository. Upgrade one release at a time.

- With SQLite the old pod stops before the new one starts, so there is a short stop.
- With PostgreSQL or MySQL a new pod starts before an old one stops. The new server upgrades the database while
  the old ones serve. If the change would break a server that still runs, it changes nothing and does not become
  ready.

Then check:

```sh
kubectl -n shelly-manager get resourceset shelly-manager
kubectl -n shelly-manager rollout status deployment/shelly-manager
```

If the upgrade fails, the ResourceSet shows the fault. See [Go back](#go-back).

## Stop, change, start

Use this when you skip a release, when the release notes ask for it, when you change to another database, and for
every restore. **Never put two of these moves in one commit:** the parameters and the version reach the cluster
separately, so the old version could start again in between.

1. Set `stopped: true`, and wait until no server pod is left:

   ```sh
   kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
   ```

2. Change the tag or the parameters. Wait until the ResourceSet is ready and the Deployment names the image you
   expect.
3. Set `stopped: false`.

Changing to another database moves no data.

## Go back

If the older version may still use the database, set the older tag. The older server checks this itself: where it
may not use the database, it does not become ready. Then restore the backup you made before the upgrade.
Everything written after it is lost.

1. [Stop](#stop-change-start). The server does not need to work for this.
2. [Restore](#restore).
3. Set the older tag, and remove parameters that only the newer version knows. Wait, then start.

## Restore

Restore only after `stopped: true` has taken effect and no server pod is left.

### Restore SQLite

The package holds `restore-job.yaml`. The Job runs `shelly-manager restore` on the volume. The command checks
the backup, keeps the present file as `/data/shelly.db.pre-restore`, and refuses while a server runs.

1. Get the file of the version you run now:

   ```sh
   mkdir shelly-manager-deploy
   flux pull artifact oci://ghcr.io/ginsys/shelly-manager/deploy:vX.Y.Z --output shelly-manager-deploy
   ```

2. In `shelly-manager-deploy/restore-job.yaml`, replace `BACKUP-FILE-NAME` with the name of your backup. With a
   private registry, also change the image and add your `imagePullSecrets`.
3. Run it, and watch its pod:

   ```sh
   kubectl -n shelly-manager delete job shelly-manager-restore --ignore-not-found
   kubectl -n shelly-manager apply -f shelly-manager-deploy/restore-job.yaml
   kubectl -n shelly-manager get pods -l job-name=shelly-manager-restore --watch
   ```

   Stop watching with Ctrl-C when the pod says `Completed` or `Error`, then read what it did:

   ```sh
   kubectl -n shelly-manager logs job/shelly-manager-restore
   ```

   It says `Restored <name> into /data/shelly.db`. A restore that was refused says why in the same log, and left
   the database as it was. If the Job was killed before it finished, run it again.
4. Delete the Job, then start the server.

   ```sh
   kubectl -n shelly-manager delete job shelly-manager-restore
   ```

**If you do not know the file name,** run the same Job with `command: ["ls", "-l", "/data/exports"]` and without
`args`, and read its log.

### Restore a PostgreSQL created for you

The second command checks that the whole dump can be read. Go on only if it succeeds: `dropdb` destroys the
data.

```sh
kubectl -n shelly-manager get pods -l cnpg.io/cluster=shelly-manager-db,cnpg.io/instanceRole=primary
kubectl -n shelly-manager exec -i <primary pod> -c postgres -- pg_restore --file=/dev/null < shelly.dump
kubectl -n shelly-manager exec <primary pod> -c postgres -- dropdb shelly
kubectl -n shelly-manager exec <primary pod> -c postgres -- createdb -O shelly shelly
kubectl -n shelly-manager exec -i <primary pod> -c postgres -- pg_restore --exit-on-error -d shelly < shelly.dump
```

### Restore an external PostgreSQL or MySQL

Check the dump first, then empty the database, then load the dump. The first command of each block is the
check: go on only if it succeeds, because the next one destroys the data. Your database may need another user
for the commands that drop and create it.

PostgreSQL:

```sh
pg_restore --file=/dev/null shelly.dump
dropdb -h <host> -U shelly shelly
createdb -h <host> -U shelly -O shelly shelly
pg_restore --exit-on-error -h <host> -U shelly -d shelly shelly.dump
```

MySQL. A complete dump ends with a line that starts with `-- Dump completed`. The check is that the first
command prints that line; a cut-off dump prints something else:

```sh
tail -n 1 shelly.sql
mysql -h <host> -u shelly -p -e "DROP DATABASE shelly; CREATE DATABASE shelly"
mysql -h <host> -u shelly -p shelly < shelly.sql
```

## Changed Secret

A changed Secret does not replace the pods. Restart the server:

```sh
kubectl -n shelly-manager rollout restart deployment/shelly-manager
```

While the pods are replaced, some accept the old key and some the new one. If a key leaked, set `stopped: true`
and then `false` instead, so that the old key is dead at once. For the agent key, change it on the agent's
machine too and restart the agent.
