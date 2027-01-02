# Install Shelly Manager with Docker

This page installs the server with Docker Compose. You need one folder with two files, and no copy of the
repository:

| File | What it holds |
|---|---|
| `compose.yaml` | how the server runs; you download it |
| `.env` | the version you install, your two keys and your settings; you write it |

**The first release after v0.7.0-beta.1 is the first one with this `compose.yaml`.** For v0.7.0-beta.1 and
older releases the download below fails.

The commands use `vX.Y.Z` for the version you install. The releases are listed on the
[GitHub releases page](https://github.com/ginsys/shelly-manager/releases).

## What you need

- A Linux computer with Docker and **Docker Compose 2.24.0 or newer**
  ([Docker's note on the setting that needs it](https://docs.docker.com/compose/how-tos/environment-variables/set-environment-variables/)).
  `docker compose version` shows yours.
- That computer must reach your Shelly devices over HTTP.
- `curl` and `openssl`.

## Make the folder

1. Make a folder and go into it.

   ```sh
   mkdir shelly && cd shelly
   ```

2. Download the Compose file of your version.

   ```sh
   curl -fLO https://raw.githubusercontent.com/ginsys/shelly-manager/vX.Y.Z/deploy/docker/server/compose.yaml
   ```

3. Make two keys. Each command prints one. The first is the admin key, which you sign in with. The second is
   the encryption key: the server stores your devices' passwords encrypted with it.

   ```sh
   openssl rand -hex 32
   openssl rand -base64 32
   ```

4. Make the file `.env` beside `compose.yaml`, readable by you alone.

   ```sh
   touch .env
   chmod 600 .env
   ```

5. Open it in an editor and write your version, the keys and your networks:

   ```text
   TAG=vX.Y.Z
   SHELLY_SECURITY_ADMIN_API_KEY=the-first-key-from-step-3
   SHELLY_SECURITY_ENCRYPTION_KEY=the-second-key-from-step-3
   SHELLY_DISCOVERY_NETWORKS=192.168.1.0/24
   ```

6. **Keep a copy of the encryption key somewhere else,** such as in a password manager. Without it nobody can
   read the saved passwords, also not from a backup.

A value that holds a `$` goes in single quotes, else Compose reads `$name` as a variable
([Docker's rules](https://docs.docker.com/reference/compose-file/container-spec/#env_file-format)).

For `TAG`, the admin key, `PUBLISH_ADDRESS` and `PUBLISH_PORT`, a variable of the same name exported in your
shell wins over `.env` ([Docker's rules](https://docs.docker.com/compose/how-tos/environment-variables/variable-interpolation/)).
`docker compose config --images` shows the version that would run.

## Settings

A `SHELLY_` line in `.env` reaches the server. The Compose file sets three itself, and a line for one of them
in `.env` changes nothing: `SHELLY_SERVER_PORT` (8080 inside the container), `SHELLY_EXPORT_OUTPUT_DIRECTORY`
(`/data/exports`) and `SHELLY_SECURITY_MANAGED_DEPLOYMENT` (`true`). These are the ones you are likely to need:

| Line in `.env` | What it does |
|---|---|
| `SHELLY_DISCOVERY_NETWORKS` | the networks to search for devices, as `192.168.1.0/24`; separate several with a comma. Without it: `192.168.1.0/24`. Leave the line out to set the networks on the [Admin page](ui-guide.md#admin-page-search-for-devices-and-log) instead |
| `PUBLISH_PORT` | the port on your computer. Without it: `8080` |
| `PUBLISH_ADDRESS` | the address on your computer that answers. Without it: all of them |
| `SHELLY_SECURITY_AGENT_API_KEY` | a second key, for [the Wi-Fi agent](wifi-agent.md). Use another value than the admin key |
| `SHELLY_SECURITY_METRICS_API_KEY` | opens the Prometheus address, which is closed without it |

This page writes 8080 for the web page's port. If you set `PUBLISH_PORT`, use yours in its place, in the commands
and in the steps.

The file runs the server as a [managed deployment](../security/SECURITY_SECRETS.md#managed-deployment): it
does not start without an admin key, unless you say there is none, or without the encryption key. You change the
keys in `.env`, not on the web page. To replace the encryption key, see
[Stored passwords](../security/SECURITY_SECRETS.md#stored-passwords).

After a change to `.env` on a running server, run `docker compose up -d --wait`.

## Without an admin key

Write these two lines in `.env`, the first with nothing after the `=`:

```text
SHELLY_SECURITY_ADMIN_API_KEY=
SHELLY_SECURITY_ADMIN_AUTH=none
```

The web page then asks for no key, and in the `curl` commands on this page you leave out the `Authorization`
header. Without the first line Compose does not start the server. The encryption key stays as it is.

**Anybody who reaches the server can use it, and can download a backup that holds the saved passwords.** Do this
only where something else decides who reaches it: a sign-in proxy that is the only way in, or a network where you
trust everybody.

- The server refuses requests that another website makes your browser send. A website that points its own name at
  your server's address (DNS rebinding) gets past that check; a sign-in proxy stops it, a closed network does not.
- A proxy in front keeps the `Host` header, or you list the address your browser uses in
  `SHELLY_SECURITY_CORS_ALLOWED_ORIGINS`, such as `https://shelly.example.org`.
- [The Wi-Fi agent](wifi-agent.md) needs [a port of its own](#the-agents-own-port) here; without it the server
  closes the agent's addresses. With that port, **anybody who reaches the first port, 8080, can approve an agent and
  start a provisioning task.**

## Start it

1. Start the server and wait until it is healthy.

   ```sh
   docker compose up -d --wait
   ```

2. If it does not get healthy, read why.

   ```sh
   docker compose logs shelly-manager
   ```

## Sign in

**Decide this before you type the key.** With the settings above, the page is open to your network over plain
HTTP, so the key crosses that network unencrypted. Docker also opens a published port past a host firewall
such as ufw ([Docker's page](https://docs.docker.com/engine/network/packet-filtering-firewalls/)).

- To encrypt the connection, set up [HTTPS](#https) first.
- To answer on this computer only, add `PUBLISH_ADDRESS=127.0.0.1` to `.env` and run
  `docker compose up -d --wait`. With Docker Engine older than 28.0.0, computers on the same network segment
  can still reach it ([Docker's page](https://docs.docker.com/engine/network/port-publishing/)).

Then open `http://<your computer>:8080`, or `http://localhost:8080` on the computer itself. With HTTPS, open
the `https://` address that your certificate or your proxy covers instead. With an admin key, the page asks for
it, and the browser keeps it until you choose **Forget key** or the server refuses it.

## Find your devices

The server finds devices by scanning the networks in `SHELLY_DISCOVERY_NETWORKS`, or without that line those of the
[Admin page](ui-guide.md#admin-page-search-for-devices-and-log): when you ask, and every 15 minutes
[by itself](ui-guide.md#search-by-itself) while the switch on the Devices page is on.

On the web page, open **Devices** and press **Search for devices**. To search from a shell instead:

1. In bash or zsh, run this, paste your admin key and press Enter. Nothing shows, and the key stays out of your
   shell's history.

   ```sh
   read -rs key
   ```

2. Start a search.

   ```sh
   printf 'Authorization: Bearer %s\n' "$key" | curl -X POST -H @- http://localhost:8080/api/v1/discover; unset key
   ```

3. Wait a moment, then open **Devices** on the web page and press **Refresh**.

You can also add a device by its address with **Add Device**.

## HTTPS

Put a reverse proxy in front, or let the server speak HTTPS itself.

**A reverse proxy** on the same computer: set `PUBLISH_ADDRESS=127.0.0.1` and point the proxy at port 8080.
The proxy must pass WebSocket connections on. If it changes the `Host` header, add the address you open in the
browser: `SHELLY_SECURITY_CORS_ALLOWED_ORIGINS=https://shelly.example.org`. Then run
`docker compose up -d --wait`: until then the port stays open as before.

**HTTPS in the server:** make a folder `tls` with `tls.crt` and `tls.key`, readable by user 10001. Add a file
`compose.override.yaml`, which an upgrade does not replace:

```yaml
services:
  shelly-manager:
    volumes:
      - ./tls:/app/tls:ro
```

Then add both lines to `.env` and run `docker compose up -d --wait`:

```text
SHELLY_SERVER_TLS_CERT_FILE=/app/tls/tls.crt
SHELLY_SERVER_TLS_KEY_FILE=/app/tls/tls.key
```

[HTTPS in the server](../security/TLS-CONFIGURATION.md#https-in-the-server) says what the files must hold.
The `curl` commands on this page then take `https://`, a name that your certificate covers and, for your own
certificate authority, `--cacert`.

## The agent's own port

[The Wi-Fi agent](wifi-agent.md) can have a port of its own, 8081. It takes the agent's requests and nothing else:
no web page and no approval. Port 8080 keeps the web page and the API, and approval happens there. So port 8080 can
stand behind a sign-in proxy that the agent does not pass. Without an admin key, the agent works only this way.

Do these steps with your admin key set, also when you want to run without one: that comes after them. Where you run
without a key now, first set one and take `SHELLY_SECURITY_ADMIN_AUTH=none` out.

1. Set up [HTTPS in the server](#https). The agent's task carries your Wi-Fi password, and both ports use this
   certificate. It must cover the name or address that the agent uses, and the one your proxy connects to if the proxy
   checks it. A proxy then speaks `https://` to port 8080. Over plain HTTP, the agent key and the Wi-Fi password cross
   your network readable.
2. Make the agent's key, another one than the admin key. The agent gets the same value.

   ```sh
   openssl rand -hex 32
   ```

3. Write these lines in `.env`, in this order, with that key. `strict` is what lets you take the admin key out
   later: without it, a server with this port and no key does not start.

   ```text
   SHELLY_SECURITY_AGENT_API_KEY=<the agent's key>
   SHELLY_SECURITY_AGENT_ENROLMENT=strict
   SHELLY_SERVER_AGENT_PORT=8081
   ```

4. Publish the port in `compose.override.yaml`. Keep the `volumes` lines that the file already holds:

   ```yaml
   services:
     shelly-manager:
       ports:
         - "8081:8081"
   ```

5. Run `docker compose up -d --wait`.
6. Point [the agent](wifi-agent.md) at `https://<your computer>:8081`.

**Then, to run without an admin key**, close the web page's port before you take the key out:

1. Let only your sign-in proxy or the people you trust reach the web page's port: 8080, or your `PUBLISH_PORT`.
   With a proxy on the same computer, add `PUBLISH_ADDRESS=127.0.0.1` to `.env` and run `docker compose up -d --wait`.
   That moves the web page's port only, so port 8081 stays open to your network.
2. From a computer that must not get in, try both: that port on the server's own address does not answer, and your
   proxy, if you have one, asks for a sign-in.
3. Only then write the two lines of [Without an admin key](#without-an-admin-key) and run
   `docker compose up -d --wait`.

## Where your data is

The volume `shelly-manager_data` is `/data` in the container. Its name comes from `compose.yaml`, not from
your folder, so a second server on the same computer needs `COMPOSE_PROJECT_NAME=<another name>` in its
`.env` ([Docker's rules](https://docs.docker.com/compose/how-tos/project-name/)).

| Path | What it holds |
|---|---|
| `/data/shelly.db` | the database: your devices and settings |
| `/data/exports` | your backups and exports |

A new container keeps the volume. Losing the volume loses all of it, so keep copies of your backups elsewhere.

## Back up

1. On the web page, open **Backups** (in an older version **Export & Import**, then **Backup Management**) and
   make a backup. Keep the Output Directory that the form proposes, `./data/backups`. Leave **Include passwords**
   on, where the form has it: a backup without them brings no password back after [Go back](#go-back).
2. Copy the backups to the folder `backups` beside `compose.yaml`. A backup holds your data, so the folder is
   for you alone.

   ```sh
   mkdir -p backups && chmod 700 backups
   docker compose cp shelly-manager:/data/exports/. ./backups
   ```

   A backup made on the web page is then in `backups/data/backups`.

## Upgrade

**An upgrade of the database cannot be undone, so back up first.** Read the notes of the release.

**Coming from v0.7.0-beta.10 or older?** Do [that section](#from-v070-beta10-or-older) instead of these steps.
From v0.7.0-beta.1 or older, do [this one](#from-v070-beta1-or-older): the folder you make there has the
encryption key.

1. [Back up](#back-up).
2. Download the Compose file of the new version, as in [Make the folder](#make-the-folder) step 2.
3. Set `TAG` in `.env` to the new version, and look at what Compose would run. It must name that version: a
   `TAG` exported in your shell wins over `.env`.

   ```sh
   docker compose config --images
   ```

4. Get the image and start it.

   ```sh
   docker compose pull
   docker compose up -d --wait
   ```

`curl http://localhost:8080/api/v1/version` shows the version that runs.

### From v0.7.0-beta.10 or older

The server does not start without an encryption key, and every older server must be stopped before the new one
starts. Upgrade like this:

1. [Back up](#back-up), with PostgreSQL or MySQL with the database's own tools. The backup holds your stored
   passwords readable: keep it where nobody else can read it.
2. If you have no encryption key, make one with `openssl rand -base64 32`. Keep a copy of it somewhere else. Add
   it to `.env`:

   ```text
   SHELLY_SECURITY_ENCRYPTION_KEY=<the key>
   ```

3. Stop the server, and every other server and command that uses this database.

   ```sh
   docker compose stop
   ```

4. Do steps 2 to 4 of [Upgrade](#upgrade). They start the new server.
5. Look in the log for `Stored passwords are now encrypted with key`.

   ```sh
   docker compose logs shelly-manager
   ```

   Where the line is not there (log level `warn` or `error`, or an earlier start did the work), reload the Devices
   page, and look again half a minute after your devices show: there is neither "Passwords are stored readable" nor "The list of passwords to
   enter again could not be loaded". By then the page has its answer or has given up.

### From v0.7.0-beta.1 or older

Those images keep backups and exports inside the container, and a new container does not have them. If you
ran one in another way than on this page, these steps bring its devices and settings into this installation,
with a backup. This works with SQLite. Keep the downloaded file until the new server shows your devices.

1. [Make the folder](#make-the-folder) and run the commands below in it.
2. On the old web page, open **Backups** (in an older version **Export & Import**, then **Backup Management**).
   Make a backup, download it, and put the file into a folder `backups` there, which only you may open
   (`mkdir -p backups && chmod 700 backups`).
3. Stop the old container, which frees its port. `<container>` is its name.

   ```sh
   docker stop <container>
   ```

4. Start the new server once, which makes the volume, and stop it.

   ```sh
   docker compose up -d --wait
   docker compose stop
   ```

5. Copy your backup in and restore it, with the name of the downloaded file in place of `<file>`. The `chmod`
   lets the server's user read the copy; the folder `backups` keeps others out.

   ```sh
   chmod 644 "backups/<file>"
   docker compose cp "backups/<file>" shelly-manager:/data/exports/
   docker compose run --rm shelly-manager ./shelly-manager restore "/data/exports/<file>"
   ```

6. Start the server.

   ```sh
   docker compose up -d --wait
   ```

## Go back

This puts back what you had before the upgrade, with the backup you made before it. Everything written after that
backup is lost. It works with SQLite; for another database see [PostgreSQL or MySQL](#postgresql-or-mysql).

The old version restores the backup itself, so go back to v0.7.0-beta.1 or later: v0.7.0-beta.0 cannot do it.

1. Stop the server, and every other server and command that uses this database. Stop a
   [Wi-Fi agent](wifi-agent.md) too, wherever it runs: a restored database holds again the set-ups that waited at
   the backup, and an agent runs them. Cancel them under **Earlier set-ups** (in an older version the
   **Provisioning Tasks** page) before you start it again.

   ```sh
   docker compose stop
   ```

2. Find your backup and note its full path. The old version's Backups page may not list it.

   ```sh
   docker compose run --rm shelly-manager find /data/exports -name '*.sqlite*'
   ```

   A backup that is only on your computer goes in first. Put it into the folder `backups` beside `compose.yaml`,
   which only you may open (`mkdir -p backups && chmod 700 backups`). Then run `chmod 644 "backups/<file>"`, so
   that the server's user can read the copy, and `docker compose cp "backups/<file>" shelly-manager:/data/exports/`.

3. Set `TAG` in `.env` back to the old version. Where that release has its own `compose.yaml`, download it.
   Then check the version, as in [Upgrade](#upgrade) step 3. A release that does not know
   `SHELLY_SECURITY_ADMIN_AUTH` needs an admin key: before you go back to one, write a key in
   `SHELLY_SECURITY_ADMIN_API_KEY`. (`v0.7.0-beta.0` would start without one, open to everybody.) A release that
   does not know `SHELLY_SERVER_AGENT_PORT` has no [port for the agent](#the-agents-own-port) and serves it on port
   8080, only where an admin key is set; the agent keeps its own key. Take the `8081` line out of
   `compose.override.yaml`, set a key and take `SHELLY_SECURITY_ADMIN_AUTH=none` out, and point the agent at an
   address of port 8080 that it reaches without a sign-in. Where there is none, stop the agent.

   ```sh
   docker compose config --images
   ```

4. Move the upgraded database aside and restore your backup, with its path in place of both `<path>`. Nothing
   is deleted. Where you gave the database another name than `shelly.db`, use that name.

   ```sh
   docker compose run --rm shelly-manager sh -c 'ls "<path>" && mkdir /data/upgraded && mv /data/shelly.db* /data/upgraded/ && ./shelly-manager restore "<path>"'
   ```

   It says `Restored`. `File exists` means that an earlier try made `/data/upgraded`: look in it before you go
   on. Where your database is already in it, run only `./shelly-manager restore "<path>"` in the same way. It may
   then say `already holds this backup`.

5. Only after one of these two answers, start the server: without a restore it would start with an empty database.

   ```sh
   docker compose up -d --wait
   ```

Once the old version shows your devices, you can delete `/data/upgraded`.

## Remove

Stop and remove the server. Your data stays in the volume.

```sh
docker compose down
```

To delete the database, the backups and the exports too:

```sh
docker compose down --volumes
```

## PostgreSQL or MySQL

The steps above use SQLite. For another database, add its settings to `.env`:

| Line in `.env` | What it holds |
|---|---|
| `SHELLY_DATABASE_PROVIDER` | `postgresql` or `mysql` |
| `SHELLY_DATABASE_DSN` | the connection text |
| `SHELLY_DATABASE_USERNAME`, `SHELLY_DATABASE_PASSWORD` | PostgreSQL only: the login, kept out of the connection text |

See [PostgreSQL](../development/postgresql-configuration.md) and
[MySQL](../development/mysql-provider-usage.md). MySQL must be 8.0.17 or later, with InnoDB tables;
MariaDB is refused. Back up your database with its own tools, and make such a dump before every upgrade. A dump
holds your data: run `umask 077` before you make it and write a new file, so that only you can read it. A file
that is there already keeps its own permissions.

To go back after an upgrade, stop the server and a Wi-Fi agent, as in step 1 of [Go back](#go-back). Load that
dump into an **empty** database, name that database in `.env`, then do step 3 there and start the server.
