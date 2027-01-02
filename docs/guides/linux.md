# Install Shelly Manager as a program on Linux

This page installs the server from a release archive and runs it as a systemd service. You need no Docker and
no copy of the repository:

| Path | What it holds |
|---|---|
| `/opt/shelly-manager` | the program, one folder for each version you unpacked, and the link `current` |
| `/etc/shelly-manager/environment` | your two keys and your settings; you write it |
| `/var/lib/shelly-manager` | your data: the database, backups and exports |

**The first release after v0.7.0-beta.2 is the first one with this archive.** For v0.7.0-beta.2 and older
releases the download below fails.

The commands use `vX.Y.Z` for the version you install, and `amd64` for the processor. For a 64-bit ARM computer
(`uname -m` shows `aarch64`) write `arm64` in place of `amd64`. The releases are listed on the
[GitHub releases page](https://github.com/ginsys/shelly-manager/releases).

## What you need

- A Linux computer with systemd, with an `x86_64` or `aarch64` processor. The commands were tried on Debian 13.
- That computer must reach your Shelly devices over HTTP.
- `sudo`, `curl` and `openssl`.

## Install the program

1. Make a new folder for the download and go into it.

   ```sh
   mkdir shelly-vX.Y.Z && cd shelly-vX.Y.Z
   ```

2. Download the archive and the checksums, and check the archive. The last command must print `OK`.

   ```sh
   curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/shelly-manager_vX.Y.Z_linux_amd64.tar.gz
   curl -fLO https://github.com/ginsys/shelly-manager/releases/download/vX.Y.Z/SHA256SUMS
   grep ' shelly-manager_vX.Y.Z_linux_amd64.tar.gz$' SHA256SUMS | sha256sum -c -
   ```

   The download has a checksum and no signature.

3. Unpack it straight into `/opt/shelly-manager`. Do not unpack in your home folder and then move the files:
   on some distributions, such as Fedora, a moved file keeps a label that stops the service.

   ```sh
   sudo mkdir -p /opt/shelly-manager
   sudo tar -xzf shelly-manager_vX.Y.Z_linux_amd64.tar.gz --no-same-owner -C /opt/shelly-manager
   sudo chmod -R u=rwX,go=rX /opt/shelly-manager
   ```

4. Point the link `current` at this version.

   ```sh
   sudo ln -sfn shelly-manager_vX.Y.Z_linux_amd64 /opt/shelly-manager/current
   ```

## Configure it

1. Make the user that the server runs as.

   ```sh
   sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin shelly-manager
   ```

2. Make the settings file, readable by root alone. A file that is there already keeps its lines.

   ```sh
   sudo install -d -m 755 /etc/shelly-manager
   sudo touch /etc/shelly-manager/environment
   sudo chown root:root /etc/shelly-manager/environment
   sudo chmod 600 /etc/shelly-manager/environment
   ```

3. Make two keys. Each command prints one. The first is the admin key, which you sign in with. The second is
   the encryption key: the server stores your devices' passwords encrypted with it.

   ```sh
   openssl rand -hex 32
   openssl rand -base64 32
   ```

4. Open the file with `sudoedit /etc/shelly-manager/environment` and write the keys and your networks:

   ```text
   SHELLY_SECURITY_ADMIN_API_KEY=the-first-key-from-step-3
   SHELLY_SECURITY_ENCRYPTION_KEY=the-second-key-from-step-3
   SHELLY_DISCOVERY_NETWORKS=192.168.1.0/24
   ```

   **Keep a copy of the encryption key somewhere else,** such as in a password manager. Without it nobody can
   read the saved passwords, also not from a backup.

5. Install the service file from the archive.

   ```sh
   sudo cp /opt/shelly-manager/current/shelly-manager.service /etc/systemd/system/
   sudo systemctl daemon-reload
   ```

## Settings

Each line in `/etc/shelly-manager/environment` is one setting. These are the ones you are likely to need:

| Line | What it does |
|---|---|
| `SHELLY_DISCOVERY_NETWORKS` | the networks to search for devices, as `192.168.1.0/24`; separate several with a comma. Without it: `192.168.1.0/24`. Leave the line out to set the networks on the [Admin page](ui-guide.md#admin-page-search-for-devices-and-log) instead |
| `SHELLY_SERVER_PORT` | the port that answers. Without it: `8080`. Choose a port above 1023 |
| `SHELLY_SERVER_HOST` | the address on your computer that answers. Without it: all of them |
| `SHELLY_SECURITY_AGENT_API_KEY` | a second key, for [the Wi-Fi agent](wifi-agent.md). Use another value than the admin key |
| `SHELLY_SECURITY_METRICS_API_KEY` | opens the Prometheus address, which is closed without it |

A password that holds a quote or a backslash needs care:
[systemd's rules](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#EnvironmentFile=)
say how it reads the file.

The service file sets three settings itself. A line for one of them in your file wins over it, so do not add
one: `SHELLY_DATABASE_PATH`, `SHELLY_EXPORT_OUTPUT_DIRECTORY` and `SHELLY_SECURITY_MANAGED_DEPLOYMENT`. With the
last one the server runs as a [managed deployment](../security/SECURITY_SECRETS.md#managed-deployment): it does
not start without an admin key, unless you say there is none, or without the encryption key. You change the keys
in your file, not on the web page. To replace the encryption key, see
[Stored passwords](../security/SECURITY_SECRETS.md#stored-passwords).

The file `configs/shelly-manager.yaml` in the program's folder holds the defaults. Do not edit it: an upgrade
brings a new one. A file `/etc/shelly-manager/shelly-manager.yaml` is never read, because the server finds the
one in `configs` first.

After a change to your file on a running server, run `sudo systemctl restart shelly-manager`.

This page writes `localhost:8080`, or port 8080, for the web page. If you set `SHELLY_SERVER_HOST` or
`SHELLY_SERVER_PORT`, use your address and port in their place, in the commands and in the steps.

## Without an admin key

Write `SHELLY_SECURITY_ADMIN_AUTH=none` in your file, with no `SHELLY_SECURITY_ADMIN_API_KEY` line. The web page
then asks for no key, and in the `curl` commands on this page you leave out the `Authorization` header. The
encryption key stays as it is.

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

1. Start the server.

   ```sh
   sudo systemctl start shelly-manager
   ```

2. Check that it answers, after a few seconds.

   ```sh
   curl http://localhost:8080/api/v1/version
   ```

3. If it does not, read why.

   ```sh
   sudo journalctl -u shelly-manager
   ```

## Sign in

**Decide this before you type the key.** With the settings above, the page is open to your network over plain
HTTP, so the key crosses that network unencrypted.

- To encrypt the connection, set up [HTTPS](#https) first.
- To answer on this computer only, add `SHELLY_SERVER_HOST=127.0.0.1` to your file and run
  `sudo systemctl restart shelly-manager`.

Then open `http://<your computer>:8080`, or `http://localhost:8080` on the computer itself. With HTTPS, open the
`https://` address that your certificate or your proxy covers instead. With an admin key, the page asks for it,
and the browser keeps it until you choose **Forget key** or the server refuses it. If your computer has a
firewall, other computers reach the page only when the port is open to them.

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

**A reverse proxy** on the same computer: set `SHELLY_SERVER_HOST=127.0.0.1` and point the proxy at port 8080.
The proxy must pass WebSocket connections on. If it changes the `Host` header, add the address you open in the
browser: `SHELLY_SECURITY_CORS_ALLOWED_ORIGINS=https://shelly.example.org`. Then run
`sudo systemctl restart shelly-manager`: until then the port stays open as before.

**HTTPS in the server:** the user `shelly-manager` must be able to read the certificate and the key. In the
folder that holds your `tls.crt` and `tls.key`:

```sh
sudo install -d -m 750 -g shelly-manager /etc/shelly-manager/tls
sudo install -m 640 -g shelly-manager tls.crt tls.key /etc/shelly-manager/tls/
```

Then add both lines to your file and run `sudo systemctl restart shelly-manager`:

```text
SHELLY_SERVER_TLS_CERT_FILE=/etc/shelly-manager/tls/tls.crt
SHELLY_SERVER_TLS_KEY_FILE=/etc/shelly-manager/tls/tls.key
```

[HTTPS in the server](../security/TLS-CONFIGURATION.md#https-in-the-server) says what the files must hold.
The `curl` commands on this page then take `https://`, a name that your certificate covers and, for your own
certificate authority, `--cacert`.

## The agent's own port

[The Wi-Fi agent](wifi-agent.md) can have a port of its own, 8081. It takes the agent's requests and nothing else:
no web page and no approval. Port 8080 keeps the web page and the API, and approval happens there. So port 8080 can
stand behind a sign-in proxy that the agent does not pass. Without an admin key, the agent works only this way.

Both ports listen on `SHELLY_SERVER_HOST`. With `127.0.0.1`, an agent on another computer cannot reach port 8081:
remove that line for such an agent. Port 8080 then answers your network too.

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

3. Write these lines in `/etc/shelly-manager/environment`, in this order, with that key. `strict` is what lets you
   take the admin key out later: without it, a server with this port and no key does not start.

   ```text
   SHELLY_SECURITY_AGENT_API_KEY=<the agent's key>
   SHELLY_SECURITY_AGENT_ENROLMENT=strict
   SHELLY_SERVER_AGENT_PORT=8081
   ```

4. Run `sudo systemctl restart shelly-manager`.
5. Point [the agent](wifi-agent.md) at `https://<your computer>:8081`.

**Then, to run without an admin key**, close the web page's port before you take the key out:

1. Let only your sign-in proxy or the people you trust reach the web page's port, 8080 or your `SHELLY_SERVER_PORT`,
   with your firewall.
2. From a computer that must not get in, try both: that port on the server's own address does not answer, and your
   proxy, if you have one, asks for a sign-in.
3. Only then write the line of [Without an admin key](#without-an-admin-key), take the
   `SHELLY_SECURITY_ADMIN_API_KEY` line out, and restart.

## Start at boot

```sh
sudo systemctl enable shelly-manager
```

The server now starts with the computer.

## Where your data is

| Path | What it holds |
|---|---|
| `/var/lib/shelly-manager/shelly.db` | the database: your devices and settings |
| `/var/lib/shelly-manager/exports` | your backups and exports |

An upgrade keeps both. Keep copies of your backups on another computer.

## Back up

1. On the web page, open **Backups** (in an older version **Export & Import**, then **Backup Management**) and
   make a backup. Keep the Output Directory that the form proposes, `./data/backups`. Leave **Include passwords**
   on, where the form has it: a backup without them brings no password back after [Go back](#go-back).
2. Copy the backups to a folder of your own.

   ```sh
   mkdir -p ~/shelly-backups
   sudo cp -r /var/lib/shelly-manager/exports/. ~/shelly-backups/
   sudo chown -R "$(id -u)" ~/shelly-backups
   ```

   A backup made on the web page is then in `~/shelly-backups/data/backups`.

## Upgrade

**An upgrade of the database cannot be undone, so back up first.** Read the notes of the release.

**Coming from v0.7.0-beta.10 or older?** Do [that section](#from-v070-beta10-or-older) instead of these steps.

1. [Back up](#back-up).
2. Download, check and unpack the new version, as in [Install the program](#install-the-program) steps 1 to 3.
   The old version's folder stays.
3. Point the link at the new version, take its service file and restart.

   ```sh
   sudo ln -sfn shelly-manager_vX.Y.Z_linux_amd64 /opt/shelly-manager/current
   sudo cp /opt/shelly-manager/current/shelly-manager.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl restart shelly-manager
   ```

`curl http://localhost:8080/api/v1/version` shows the version that runs. If you changed the service file, keep
your changes in a [drop-in file](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html)
(`sudo systemctl edit shelly-manager`), which an upgrade does not replace.

### From v0.7.0-beta.10 or older

The server does not start without an encryption key, and every older server must be stopped before the new one
starts. Upgrade like this:

1. [Back up](#back-up), with PostgreSQL or MySQL with the database's own tools. The backup holds your stored
   passwords readable: keep it where nobody else can read it.
2. If you have no encryption key, make one with `openssl rand -base64 32`. Keep a copy of it somewhere else. Add
   it to your file with `sudoedit /etc/shelly-manager/environment`:

   ```text
   SHELLY_SECURITY_ENCRYPTION_KEY=<the key>
   ```

3. Stop the server, and every other server and command that uses this database.

   ```sh
   sudo systemctl stop shelly-manager
   ```

4. Do steps 2 and 3 of [Upgrade](#upgrade). They start the new server.
5. Look in the log for `Stored passwords are now encrypted with key`.

   ```sh
   sudo journalctl -u shelly-manager
   ```

   Where the line is not there (log level `warn` or `error`, or an earlier start did the work), reload the Devices
   page, and look again half a minute after your devices show: there is neither "Passwords are stored readable" nor "The list of passwords to
   enter again could not be loaded". By then the page has its answer or has given up.

## Go back

This puts back what you had before the upgrade, with the backup you made before it. Everything written after that
backup is lost. It works with SQLite; for another database see [PostgreSQL or MySQL](#postgresql-or-mysql).

The old version restores the backup itself. These steps need its archive, so go back to a release after
v0.7.0-beta.2.

1. Stop the server, and every other server and command that uses this database. Stop a
   [Wi-Fi agent](wifi-agent.md) too, wherever it runs: a restored database holds again the set-ups that waited at
   the backup, and an agent runs them. Cancel them under **Earlier set-ups** (in an older version the
   **Provisioning Tasks** page) before you start it again.

   ```sh
   sudo systemctl stop shelly-manager
   ```

2. Find your backup and note its full path. The old version's Backups page may not list it.

   ```sh
   sudo find /var/lib/shelly-manager/exports -name '*.sqlite*'
   ```

   A backup that lies elsewhere goes into the exports folder first, so that the server's user can read it:
   `sudo install -m 600 -o shelly-manager "<file>" /var/lib/shelly-manager/exports/`.

3. Point the link back at the old version and take its service file. A release that does not know
   `SHELLY_SECURITY_ADMIN_AUTH` needs an admin key: before you go back to one, write a key in
   `SHELLY_SECURITY_ADMIN_API_KEY` in `/etc/shelly-manager/environment`. A release that does not know
   `SHELLY_SERVER_AGENT_PORT` has no [port for the agent](#the-agents-own-port) and serves it on port 8080, only
   where an admin key is set; the agent keeps its own key. Set a key, take `SHELLY_SECURITY_ADMIN_AUTH=none` out,
   and point the agent at an address of port 8080 that it reaches without a sign-in. Where there is none, stop the
   agent.

   ```sh
   sudo ln -sfn shelly-manager_vX.Y.Z_linux_amd64 /opt/shelly-manager/current
   sudo cp /opt/shelly-manager/current/shelly-manager.service /etc/systemd/system/
   sudo systemctl daemon-reload
   ```

4. Move the upgraded database aside, with the backup's path in place of `<path>`. Nothing is deleted. Where your
   database has another name or folder, use it here and in step 5.

   ```sh
   sudo sh -c 'cd /var/lib/shelly-manager && ls "<path>" && mkdir upgraded && mv shelly.db* upgraded/'
   ```

   `File exists` means that an earlier try made the folder `upgraded`: look in it before you go on. Where your
   database is already in it, go on with step 5.

5. Restore your backup, with its path in place of `<path>`. The command runs as the server's user, with your
   settings.

   ```sh
   sudo systemd-run --pipe --wait --quiet \
     --property=User=shelly-manager \
     --property=UMask=0077 \
     --property=WorkingDirectory=/opt/shelly-manager/current \
     --property=Environment=SHELLY_DATABASE_PATH=/var/lib/shelly-manager/shelly.db \
     --property=EnvironmentFile=/etc/shelly-manager/environment \
     /opt/shelly-manager/current/shelly-manager restore "<path>"
   ```

   It says `Restored`, or `already holds this backup` where an earlier try restored it.

6. Only after one of these two answers, start the server: without a restore it would start with an empty database.

   ```sh
   sudo systemctl start shelly-manager
   ```

Once the old version shows your devices, you can delete `/var/lib/shelly-manager/upgraded`.

## Remove

Stop and remove the server. Your data and your settings stay.

```sh
sudo systemctl disable --now shelly-manager
sudo rm /etc/systemd/system/shelly-manager.service
sudo systemctl daemon-reload
sudo rm -r /opt/shelly-manager
```

To delete the database, the backups, the exports, your settings and the user too:

```sh
sudo rm -r /var/lib/shelly-manager /etc/shelly-manager
sudo userdel shelly-manager
```

## PostgreSQL or MySQL

The steps above use SQLite. For another database, add the settings in
[the Docker page's table](docker.md#postgresql-or-mysql) as lines to your file, and restart the server. The web
page's **Backup file** holds all data except the stored export files as a SQLite file, and **Restore** puts a file
from the page's list back while the server runs. That does not help when the database itself is lost: back it up
with its own tools, and make such a dump before every upgrade. A dump holds your data: run `umask 077` before
you make it and write a new file, so that only you can read it. A file that is there already keeps its own
permissions.

To go back after an upgrade, stop the server and a Wi-Fi agent, as in step 1 of [Go back](#go-back). Load that
dump into an **empty** database, name that database in your file, then do step 3 there and start the server.
