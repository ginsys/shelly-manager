# Upgrade, back up and restore on Kubernetes

For an installation made as [Install Shelly Manager on Kubernetes](kubernetes.md) describes, in the namespace
`shelly-manager`. Without Flux, the steps are on
[its own page](kubernetes-without-flux.md#upgrade), which uses the backup and database commands of this one.

## Back up

**Back up before every upgrade: an upgrade of the database cannot be undone.**

- **SQLite:** create a database backup on the Backups page (in an older version Backup Management) and download it. Keep the Output Directory
  that the form proposes, `./data/backups`: the file is then in `/data/exports/data/backups` on the volume, under
  the same name as the download. Note the name, a restore needs it. With an empty Output Directory the file is
  directly in `/data/exports`. Leave **Include passwords** on, where the form has it: a backup without them brings
  no password back after [Go back](#go-back).
- **PostgreSQL or MySQL, from the page:** a backup made on that page is a SQLite file with all
  data except the stored export files, passwords included. **Restore** on that page does not undo an upgrade: the
  database keeps what the upgrade changed in its tables, and an upgrade can shut the older version out. So before
  an upgrade also make the database's own backup, below.
- **A dump holds your data:** run `umask 077` first in the shell that makes it and write a new file, so that only
  you can read it. A file that is there already keeps its own permissions.
- **PostgreSQL created for you:** find the primary pod, and dump the database to a file on your machine.

  ```sh
  kubectl -n shelly-manager get pods -l cnpg.io/cluster=shelly-manager-db,cnpg.io/instanceRole=primary
  kubectl -n shelly-manager exec <primary pod> -c postgres -- pg_dump -Fc -d shelly > shelly.dump
  ```

- **External PostgreSQL:** `pg_dump -Fc -h '<host>' -p <port> -U '<user>' -d '<database>' -f shelly.dump`
- **MySQL:**

  ```sh
  mysqldump --protocol=TCP --single-transaction --no-tablespaces --set-gtid-purged=OFF -h '<host>' -P <port> -u '<user>' -p '<database>' > shelly.sql
  ```

  MariaDB's `mysqldump` does not know `--set-gtid-purged`: leave it out there.

<a id="your-database"></a>`<host>`, `<port>`, `<user>` and `<database>` are those of your installation: for
PostgreSQL `database.host`, `port`, `user` and `name`, for MySQL those in the DSN of your Secret. Take them from
there every time: with other values a command can read, and later drop, another database. Keep the single quotes:
they keep a name with a space in one piece. These commands do not cover a name that holds a quote, a backtick or an
equals sign, or that starts with a dash. Keep `--protocol=TCP` for MySQL, or `localhost` means the local socket
whatever `-P` says.
Connect with the TLS setting your installation uses: `PGSSLMODE` for PostgreSQL, and with a `caBundleSecret` also
`PGSSLROOTCERT`, the path of a copy of its `ca.crt`; `--ssl-mode` for MySQL. With `verify-full` and a certificate
of a public CA, set `PGSSLROOTCERT=system`, which needs the PostgreSQL tools of version 16 or newer.

The scheduled backups of `database.backup` are for the loss of the whole database. CloudNativePG restores them
into a new cluster, which you then connect as an `external` one.

## Upgrade

**Coming from v0.7.0-beta.10 or older?** Do [that section](#from-v070-beta10-or-older) instead of these steps.

Upgrade one release at a time. Back up, then get the package of the new version and apply its prerequisites, every
time and before you change the tag:

```sh
mkdir -p shelly-manager-deploy
flux pull artifact oci://ghcr.io/ginsys/shelly-manager/deploy:vX.Y.Z --output shelly-manager-deploy &&
  kubectl -n shelly-manager apply -k shelly-manager-deploy/prerequisites
```

Then change the tag of your OCIRepository. If you set `images.server` or `images.agent`, change it to the same
version together with the tag, or the old image stays. The agent in the cluster is replaced after the server is
ready. Update an agent outside the cluster together with the server.

- With SQLite the old pod stops before the new one starts, so there is a short stop.
- With PostgreSQL or MySQL a new pod starts before an old one stops. The new server upgrades the database while
  the old ones serve. A change that would break a server that still runs is not made while it runs: the new server
  does not become ready. Then use [Stop, change, start](#stop-change-start).

Then check. Flux needs some time to fetch the new tag, and until then the old Deployment reads as healthy. Repeat
the first two commands until the ResourceSet is ready and the `IMAGES` column names the new version:

```sh
kubectl -n shelly-manager get resourceset shelly-manager
kubectl -n shelly-manager get deployment shelly-manager -o wide
```

```sh
kubectl -n shelly-manager rollout status deployment/shelly-manager
```

These checks do not cover the agent: with one in the cluster, [check the agent](kubernetes.md#the-wi-fi-agent) too.

If the upgrade fails, the ResourceSet shows the fault. See [Go back](#go-back).

### From v0.7.0-beta.10 or older

The server does not start without an encryption key, and every older server must be stopped before the new one
starts. Do not upgrade as above, but so:

1. [Back up](#back-up). The backup holds your stored passwords readable: keep it where nobody else can read it.
2. The new version reads the encryption key from the Secret `shelly-manager-encryption`. If you have no key yet,
   this makes one and puts it there. Keep a copy of the key outside the cluster, as
   [Install](kubernetes.md#install) step 3 shows.

   ```sh
   openssl rand -base64 32 | tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-manager-encryption --from-file=encryption-key=/dev/stdin
   ```

   If you have a key already, put that one there instead: run this, paste the key, press Enter and then Ctrl-D.

   ```sh
   tr -d '\n' |
     kubectl -n shelly-manager create secret generic shelly-manager-encryption --from-file=encryption-key=/dev/stdin
   ```

   `AlreadyExists` means that the Secret is there and nothing changed.
   `kubectl -n shelly-manager describe secret shelly-manager-encryption` shows its entries, not their values. Where
   its `encryption-key` is your key, go on. Otherwise write your key into it: make `keys.yaml` with the
   `encryption-key` line alone and run the patch, as in [Replace the encryption key](#replace-the-encryption-key),
   step 2. Where it lists `encryption-key-old` too, take that out with the command of step 5 there. Where a tool
   writes the Secret from Git, make both changes in Git instead, or the tool puts the old content back. Then go on
   only when the Secret in the cluster has them, as that section shows.

3. Set `stopped: true`, and wait until no server pod is left. Stop every other server and command that uses this
   database too.
4. Apply the prerequisites of the new version, as [Upgrade](#upgrade) shows. Then, in one change, set the new
   tag (`images.server` and `images.agent` too, if you set them) and add
   `encryptionKeySecret: shelly-manager-encryption`. Wait until the ResourceSet is ready and the Deployment names
   the new version.
5. Set `stopped: false`, and wait until every server pod is ready:

   ```sh
   kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
   ```

6. Look in the logs for `Stored passwords are now encrypted with key`.

   ```sh
   kubectl -n shelly-manager logs -l app.kubernetes.io/name=shelly-manager --tail=-1 --prefix
   ```

   Where the line is not there (log level `warn` or `error`, or an earlier start did the work), reload the Devices
   page, and look again half a minute after your devices show: there is neither "Passwords are stored readable" nor "The list of passwords to
   enter again could not be loaded". By then the page has its answer or has given up.

## Replace the encryption key

Stop every server first: a changed Secret restarts no pod, and a running server keeps the old key.

Where your Secret has another name (`encryptionKeySecret`), write that name in these commands. Where Flux or
another tool writes the Secret from Git, change it there at each step instead of patching it: the tool puts its own
value back. Then go on only when the Secret in the cluster has the change. This number is another one after every
change, so note it before you change Git:

```sh
kubectl -n shelly-manager get secret shelly-manager-encryption -o jsonpath='{.metadata.resourceVersion}{"\n"}'
```

1. Set `stopped: true`, and wait until no server pod is left.
2. Make the new key with `openssl rand -base64 32`, and keep a copy. Keep the old key too, as long as you keep
   backups that were made with it. Make the file `keys.yaml`, readable by you alone:

   ```sh
   install -m 600 /dev/null keys.yaml
   ```

   Write both keys in it, the present key as the old one.

   ```yaml
   stringData:
     encryption-key: "<new key>"
     encryption-key-old: "<old key>"
   ```

   Put them in the Secret and remove the file. So no key stands on a command line.

   ```sh
   kubectl -n shelly-manager patch secret shelly-manager-encryption --patch-file keys.yaml
   rm keys.yaml
   ```

3. Start one server: set `stopped: false`, and `replicas: 1` where you run more.
4. Read its log. It says `Passwords encrypted again with key`, at the log level `info` only: set that level for this
   step where yours is `warn` or `error`. With `lost:<id>` it says that the passwords are removed and then stops, so
   the pod restarts again and again until you do the next step.
5. Take the old key out of the Secret, and set your `replicas` again.

   ```sh
   kubectl -n shelly-manager patch secret shelly-manager-encryption --type=json \
     -p '[{"op":"remove","path":"/data/encryption-key-old"}]'
   ```

   Then restart the server as under [Changed Secret](#changed-secret), so that no pod holds the old key.

**If the present key is lost,** you need its id. In step 2, write the new key in `keys.yaml`, and
`encryption-key-old: ""` so that no earlier value stays. Start one server as in step 3. It refuses to start, and
its log names the id of the lost key. Set `stopped: true` again. Going on removes what only the lost key opens: the stored passwords and
other secrets. Set-up tasks that are not finished fail, and stored export files made with that key stay closed. To
go on, patch the Secret again, now with `encryption-key-old: "lost:<id>"`, and do steps 3 to 5.

## Stop, change, start

Use this when you skip a release, when the release notes ask for it, when you change to another database, and for
every restore. **Never put two of these moves in one commit:** the parameters and the version reach the cluster
separately, so the old version could start again in between.

1. Set `stopped: true`, and wait until no server pod is left:

   ```sh
   kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager
   ```

2. Change the tag or the parameters. Before a newer tag, apply the prerequisites of that version, as in
   [Upgrade](#upgrade). Wait until the ResourceSet is ready and the Deployment names the image you expect.
3. Set `stopped: false`.

Changing to another database moves no data.

## Go back

**Going back to v0.7.0-beta.10 or older from a newer version, do not try the older tag first:** start with the
steps below. What this paragraph says about parameters holds for their step 3.

If the older version may still use the database, set the older tag, together with `images.server` and
`images.agent` if you set them, and remove parameters that only the newer version knows. A release that does not
know `adminAuth` needs an admin key: before you go back to one, create `shelly-manager-keys`
([Install](kubernetes.md#install), step 3) and set `adminKeySecret: shelly-manager-keys`. A release that does not
know `agentPort` refuses it: take `agentPort` out in the same change as the older tag. With `adminAuth: none`, also
set `agent.enabled: false` where you have an `agent` map, or take `adminAuth` out and set an admin key as above. An
agent goes back to port 8080, which needs an admin key. Only when the older server runs and asks for that key, let the
package's own agent through your NetworkPolicy to that port. Point an agent outside the cluster at an address of that
port that it reaches without a sign-in, or stop it. A release that does not know `encryptionKeySecret` refuses it:
take it out in the same change as the older tag. The older server checks this itself: where it may not use the
database, it does not become ready. Then restore the backup you made before the upgrade. Everything written after it is lost.

1. [Stop](#stop-change-start). The server does not need to work for this. Stop every other server and command
   that uses this database too.
2. [Restore](#restore), with the files of the **older** version. With SQLite, first read
   [Go back with SQLite](#go-back-with-sqlite). With PostgreSQL or MySQL, load your dump into a new, empty
   database, as the steps there do.
3. Set the older tag, together with `images.server` and `images.agent` if you set them, and remove parameters
   that only the newer version knows. Keep `stopped: true` until the ResourceSet is ready and the Deployment names
   the older image, as in [Upgrade](#upgrade). Only then set `stopped: false`.

### Go back with SQLite

The older version restores the backup itself, with its own `restore-job.yaml`, and the upgraded database moves
aside first. Nothing is deleted. This needs v0.7.0-beta.1 or later. Follow [Restore SQLite](#restore-sqlite), with
the package of the older version. The Job of v0.7.0-beta.10 or older has no lines for a key: what step 2 there
says about keys is not for it. In its `restore-job.yaml` put these lines in place of `command` and `args`:

```yaml
          command: ["sh", "-c"]
          args:
            - f="/data/exports/data/backups/BACKUP-FILE-NAME"; ls "$f" && mkdir /data/upgraded &&
              mv /data/shelly.db* /data/upgraded/ &&
              /app/shelly-manager restore --config=/app/configs/shelly-manager.yaml "$f"
```

The log says `Restored`. `File exists` means that an earlier try made `/data/upgraded`: where your database is
already in it, run the Job as it came, which may say `already holds this backup`. Only after one of these two
answers go on: without a restore the server would start with an empty database. Once the older version shows your
devices, you can delete `/data/upgraded`.

## Restore

With PostgreSQL or MySQL, **Restore** on the Backups page puts a backup from that page's list back while the
server runs. Run one server replica and let a rolling update end first: it refuses while another server runs on
the database. Stop the Wi-Fi agent before, as below. The setup of new devices stays as it is. On a new
installation, approve the agent there again. This does not help when the database itself is lost.

The rest of this section restores with the server stopped. Restore that way only after `stopped: true` has taken effect and no server pod is left.

A restore does not check which version made the backup. A server that is too old for the restored database does
not start and says so: set the newer tag again.

A PostgreSQL or MySQL dump of an encrypted database holds the passwords encrypted with the key of its time. Where
you have replaced the key since, put that older key in the Secret as `encryption-key-old` before the server starts,
as in [Replace the encryption key](#replace-the-encryption-key).

**Stop the Wi-Fi agent too, in the cluster or outside it.** `stopped` does not stop it. A restored database holds
again the tasks that waited when you made the backup, with their Wi-Fi passwords, and an agent runs them as soon
as the server is back.

1. Before the server starts on the restored database, stop the agent. In the cluster set `agent.enabled: false`,
   and wait until this shows no pod:

   ```sh
   kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-agent
   ```

   In an installation that is not healthy, the agent stays: set `stopped: true` in the same change.

   Outside the cluster, run `docker compose stop agent` on the agent's machine, in the folder of its `compose.yaml`.
2. Restore the database, as below. Then start the server; when you [go back](#go-back), only as its step 3 says.
   Cancel the old tasks under **Earlier set-ups** (a button of the **New devices** page), and on the **Wi-Fi agents**
   card of the **Admin** page reject the agents that you do not want. In an older version these are the
   **Provisioning Tasks** and **Provisioning Agents** pages. The agents are as they were at the backup: one you
   rejected since is back.
3. Only then start the agent again. One that you approved after the backup asks for approval again.

### Restore SQLite

The package holds `restore-job.yaml`. The Job runs `shelly-manager restore` on the volume. The command checks
the backup, keeps the present file as `/data/shelly.db.pre-restore`, and refuses while a server runs.

A backup you downloaded has to be on the volume first: on a new volume, follow steps 3 and 4 of
[Coming from the old Kustomize files](kubernetes.md#coming-from-the-old-kustomize-files) before `stopped: true`.

1. Get the file of the version you run now:

   ```sh
   mkdir -p shelly-manager-deploy
   flux pull artifact oci://ghcr.io/ginsys/shelly-manager/deploy:vX.Y.Z --output shelly-manager-deploy
   ```

2. In `shelly-manager-deploy/restore-job.yaml`, replace `BACKUP-FILE-NAME` with the name of your backup. With a
   private registry, also change the image and add your `imagePullSecrets`. The Job takes the server's key from
   the Secret `shelly-manager-encryption`; where yours has another name, change it there. A backup of another key
   needs that key in the Secret, as `encryption-key-old`. Where it is lost, add `- --without-passwords` below the
   file name instead.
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
4. Delete the Job.

   ```sh
   kubectl -n shelly-manager delete job shelly-manager-restore
   ```

5. Set `stopped: false`. **Not when you [go back](#go-back):** there you set the older tag first, or the newer
   server upgrades the restored database again.

**If you do not know the file name,** run the same Job with `command: ["ls", "-l", "/data/exports/data/backups"]`
and without `args`, and read its log. A backup you made with another Output Directory is in that directory under
`/data/exports`: change the path in the Job.

### Restore a PostgreSQL created for you

The dump goes into a new database, `shelly_new`, and only a load that worked takes the place of the old one. Run
each command only if the one before it ended without an error:

```sh
kubectl -n shelly-manager get pods -l cnpg.io/cluster=shelly-manager-db,cnpg.io/instanceRole=primary
kubectl -n shelly-manager exec <primary pod> -c postgres -- createdb -O shelly shelly_new
kubectl -n shelly-manager exec -i <primary pod> -c postgres -- pg_restore --exit-on-error -d shelly_new < shelly.dump
kubectl -n shelly-manager exec <primary pod> -c postgres -- psql -d postgres -v ON_ERROR_STOP=1 -c 'ALTER DATABASE shelly RENAME TO shelly_old; ALTER DATABASE shelly_new RENAME TO shelly'
```

The last command renames both or neither. The old database stays as `shelly_old`: once the server works, remove it
with `dropdb shelly_old`, run the same way. A `shelly_new` or `shelly_old` left from an earlier try stops these
commands: remove it the same way, if you do not need it.

Until then the volume of the `Cluster` object `shelly-manager-db` holds the database twice, and a full volume stops
that PostgreSQL. If it lacks the room, first raise `spec.storage.size` in that object: the parameter
`database.storage.size` counts only at creation. Then go on only when `kubectl -n shelly-manager get pvc` shows the
new size.

### Restore an external PostgreSQL or MySQL

The dump goes into a new database, so a load that fails leaves the one [your installation names](#your-database)
as it was. Run each command only if the one before it ended without an error. The database server needs room for
the database twice until you remove the old one.

PostgreSQL. **With a `<database>` longer than 59 bytes, choose two other names of at most 63 bytes that no database
has**, in place of `<database>_new` and `<database>_old`: PostgreSQL cuts a name after 63 bytes, and a `dropdb` of
the long name can then remove `<database>` itself. Creating and renaming a database need a superuser, or the owner of
the database with `CREATEDB`. This prints `t` if `<user>` is one of the two:

```sh
psql -h '<host>' -p <port> -U '<user>' -d '<database>' -tAc "SELECT rolsuper OR rolcreatedb AND pg_has_role(datdba, 'USAGE') FROM pg_roles, pg_database WHERE rolname = current_user AND datname = current_database()"
```

With `f`, give your database administrator's name in `-U` of `createdb`, `psql` and, later, `dropdb`:

```sh
createdb -h '<host>' -p <port> -U '<user>' -O '<user>' '<database>_new'
pg_restore --exit-on-error -h '<host>' -p <port> -U '<user>' -d '<database>_new' shelly.dump
psql -h '<host>' -p <port> -U '<user>' -d postgres -v ON_ERROR_STOP=1 -c 'ALTER DATABASE "<database>" RENAME TO "<database>_old"; ALTER DATABASE "<database>_new" RENAME TO "<database>"'
```

`psql` must connect to a database that it does not rename: if `<database>` is `postgres`, write `-d template1` in
place of `-d postgres`. The last command renames both or neither. The old database stays as `<database>_old`: once the
server works, remove it with `dropdb`. A `<database>_new` or `<database>_old` left from an earlier try stops these
commands: remove it, if you do not need it.

MySQL cannot rename a database, so your installation moves to the new one. A complete dump ends with a line that
starts with `-- Dump completed`, and this prints it:

```sh
tail -n 1 shelly.sql | grep '^-- Dump completed'
```

A user of one database may not create another. Ask your database administrator for a new, empty database, here
`<database>_new`, with the rights for `<user>` that this shows for `<database>`:

```sh
mysql --protocol=TCP -h '<host>' -P <port> -u '<user>' -p -e 'SHOW GRANTS'
```

Load the dump into it:

```sh
mysql --protocol=TCP -h '<host>' -P <port> -u '<user>' -p '<database>_new' < shelly.sql
```

Only if that ended without an error, put `<database>_new` in place of `<database>` in the DSN of your Secret. The
old database stays until you remove it.

If the load stops at a `SET` line of a dump made without `--set-gtid-purged=OFF`, delete the
`SET @@GLOBAL.GTID_PURGED` statement, which can span lines, and the `SET @@SESSION.SQL_LOG_BIN` lines from the file,
and load it again.

## Changed Secret

A changed Secret does not replace the pods. Restart the server:

```sh
kubectl -n shelly-manager rollout restart deployment/shelly-manager --field-manager=flux-client-side-apply
```

Without `--field-manager=flux-client-side-apply` Flux undoes the restart, and the pods are replaced twice.
While the pods are replaced, some accept the old key and some the new one. If a key leaked, set `stopped: true`
instead, wait until no server pod is left, as in [Stop, change, start](#stop-change-start), and only then set
`false`. So no pod accepts the old key once the server is back.

The agent in the cluster needs its own restart after a change of its key or its seed:

```sh
kubectl -n shelly-manager rollout restart statefulset/shelly-agent --field-manager=flux-client-side-apply
```

A renewed CA needs no restart of the agent: it reads the new certificate by itself. It keeps trusting the
certificate it started with until it restarts, so restart it too after the key of your CA leaked.

A new seed is a new identity, which you approve again. Reject the old one on the **Wi-Fi agents** card: it
stays approved otherwise, also when you changed the seed because it leaked. For the agent key, an agent
outside the cluster needs the new key on its machine and a restart.
