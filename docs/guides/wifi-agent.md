# Run the Wi-Fi agent in a container

A new Shelly device is its own Wi-Fi access point. To give it your Wi-Fi settings, a machine with a Wi-Fi card
must be near it. The Shelly Manager server can run anywhere, for example in a cluster; the provisioning agent
runs on that machine, in a container. This page runs it with Docker Compose; where that machine is a node of your
cluster, the Kubernetes package [can run it as a pod](kubernetes.md#the-wi-fi-agent) instead.

The agent does not configure Wi-Fi itself. It asks the machine's NetworkManager, over D-Bus, to scan, to join
the device's network and to leave it. What the agent then does is in
[Provisioner status and Wi-Fi scanning](provisioner-status.md).

## What the machine needs

- Linux 5.7 or newer, with Docker and Docker Compose. Docker must not be rootless or remap user ids
  (`userns-remap`): the machine has to see the container's uid 10001 as uid 10001.
- NetworkManager 1.42 or newer, running, with polkit. The setup was tried with the NetworkManager of Debian 12
  (1.42) and Debian 13 (1.52), without a Wi-Fi card: that the agent joins a device's network is untried.
- One Wi-Fi card that nothing else needs. The agent takes it off whatever network it is on. Read "Name the Wi-Fi
  card" in [the status guide](provisioner-status.md) before you choose it.
- The card within reach of the new devices.
- A network path to the server that does not use that card, such as a cable. The agent reports to the server
  while the card is on a device's network.

## 1. Make the agent's user

The agent runs as uid 10001 in its container, and the machine's D-Bus answers only a user it knows. So the
machine needs a user with that uid before the agent starts:

```sh
sudo useradd --system --uid 10001 --no-create-home --shell /usr/sbin/nologin shelly-agent
```

`useradd` warns that 10001 is above the range for system users; that is expected. If uid 10001 is taken on the
machine, this setup does not fit it.

Without the user, the agent cannot read the card. `nmcli` in the container says:

```text
Error: Could not create NMClient object: The connection is closed.
```

## 2. Allow that user to use NetworkManager

Copy [50-shelly-agent.rules](../../deploy/docker/agent/50-shelly-agent.rules) to the machine:

```sh
sudo install -m 0644 50-shelly-agent.rules /etc/polkit-1/rules.d/50-shelly-agent.rules
```

It allows the user `shelly-agent` three NetworkManager actions: scan, connect, and change the system's
connections.

`scripts/test-wifi-agent-container.sh --rule` checks this on a NetworkManager of its own, for Debian 12 and 13.
CI does not run that part: run it by hand after a change to the rule, the image or the Compose file.

**The rule cannot name one card.** NetworkManager does not tell polkit which card or profile an action is for.
So this user, and with it whoever controls the agent's container, can change every network connection of the
machine, including the one you reach it by. Use a machine where that is acceptable.

The container runs without extra privileges and needs no AppArmor or SELinux option on Debian, where this was
tried. A system whose AppArmor or SELinux filters D-Bus needs its own rule.

## 3. Put the files on the machine

Make a directory, and copy [compose.yaml](../../deploy/docker/agent/compose.yaml) into it. Two of the files
below are secrets. Run `umask 077` in your shell first, so that no other user of the machine can read them from
the moment they exist. In the same directory:

1. `agent-api-key`: the server's agent key, the value of its `SHELLY_SECURITY_AGENT_API_KEY`. Not the admin key.
2. `agent-seed`: the agent's own key material, a secret. Make it with:

   ```sh
   docker run --rm --network none ghcr.io/ginsys/shelly-provisioner:latest ./shelly-provisioner seed > agent-seed
   ```

3. A `.env` file with the two settings Compose asks for:

   ```sh
   SHELLY_API_URL=https://shelly.example.org
   SHELLY_NETWORK_INTERFACE=wlan1
   ```

   `nmcli device status` on the machine lists the card names.

Give the two secret files to the agent's user and nobody else:

```sh
sudo chown 10001 agent-api-key agent-seed
sudo chmod 0400 agent-api-key agent-seed
```

The image must be one that holds `nmcli`: the `latest` image, or that of a release made after this setup was
added. `TAG` in `.env` picks another tag.

For a server with a certificate from your own certificate authority, put its certificate in `ca.crt` and
uncomment the two lines for it in `compose.yaml`. The agent must be able to read that file, which is no secret:
`chmod 0644 ca.crt`.

When you renew the CA, write the new certificate into the same file, for example with `cp new-ca.crt ca.crt`:
the running agent takes it at its next request. A file that you move over `ca.crt` does not reach the container;
run `docker compose up -d --force-recreate` then. The agent keeps trusting the certificate it started with until
it restarts, so after the key of your CA leaked, run `docker compose up -d --force-recreate` as well.

## 4. Start it and approve it

The Compose file starts the agent in `strict` enrolment: it signs in with its own key, and the server lets it
in only after you approve that key. Set the server to `strict` too, so that the agent key alone lets nobody in.
The server then needs `SHELLY_SECURITY_AGENT_ENROLMENT=strict` and an admin key
(`SHELLY_SECURITY_ADMIN_API_KEY`); without the key it does not start, unless `SHELLY_SECURITY_ADMIN_AUTH=none`
says there is none.

The server can also give the agent a port of its own, so that the web page's port can stand behind a sign-in proxy:
[with Docker](docker.md#the-agents-own-port), [on Linux](linux.md#the-agents-own-port) or
[on Kubernetes](kubernetes.md#the-agents-own-port). `SHELLY_API_URL` then names that port. A server without an admin
key takes an agent only this way, and there **anybody who reaches the web page's port can approve an agent.**

With a server [installed with Docker](docker.md), add these lines to its `.env`, then run
`docker compose up -d` in its folder:

```text
SHELLY_SECURITY_AGENT_API_KEY=a-second-long-random-key
SHELLY_SECURITY_AGENT_ENROLMENT=strict
```

On the agent's machine, start the agent and read its log:

```sh
docker compose up -d
docker compose logs agent
```

The log shows the agent's fingerprint. Compare it with the one the server shows as pending (the **Wi-Fi agents**
card on the web UI's **Admin** page), then approve it. [Enrolling by key](provisioner-status.md#enrolling-by-key) has the
details.

## 5. Check the card

```sh
docker compose exec agent ./shelly-provisioner status
```

The lines are explained in [the status guide](provisioner-status.md). This command scans with the card.

If the log says `The Wi-Fi card cannot be used`, the `problem` field says why. For a card that cannot be read:
check that NetworkManager runs and that the user of step 1 exists.

## 6. Set up new devices in the web page

A session gives new devices the agent sees the Wi-Fi of one template, one device at a time. It needs a
template for all models that fits every device, with a Wi-Fi name and password; mark it as the
[base template](ui-guide.md#a-base-template-for-every-new-device) and the page chooses it for you.

1. On the web page, open **New devices**. Under **Set up new devices**, check the template and its Wi-Fi name.
2. To decide for each device, tick **Ask before each device**. Where the server has a [router](router.md), you can
   tick **Reserve an address for each device**. Press **Start session**.
3. Power a new device near the machine. Its own network has a name that starts with `shelly`, such as
   `shelly1-AABBCC`. The list on the page shows what happens to it.
4. Press **Stop session** when you are done. A session also ends after 30 minutes with nothing to set up.

**While a session runs, every new Shelly in range gets your Wi-Fi password, also a neighbour's,** unless the
session asks before each device. Somebody nearby who imitates a Shelly network can get it too.

**A session that asks** shows each new device as "Waiting for you" until you press **Set up** or **Skip**. Only a
device that you press **Set up** on gets your Wi-Fi password, so press it for a device you just powered on.
**Skip** leaves the device alone for this session, and **Set up** on a skipped one takes that back. A device that
waits for your press does not keep the session running.

**For one device you can change the name, the template, the Wi-Fi network and its password, or the login.** Press
**Change for this device**, type what differs, and press **Set up**. An empty field is as in the template, with
these limits: a Wi-Fi network that you type needs its password; a login needs a password, from you or from the
template; and a login that has no name, here or in the template, is `admin`. The Wi-Fi and the login that you type
become the device's own settings, so a later send of a template does not put the template's values back. A typed
password is not shown again. Where the setup fails or the device is not seen, what you typed is removed and the row says so: **Try again**
then uses the template as it is, and **Look again** sends nothing.

**A session that reserves addresses** tries to reserve an address on the router for each new device, as a rule before
the device gets your Wi-Fi. Where it saves a new reservation, the DHCP service of the router restarts for a moment.
Each row says how it ended; see
[what it does on the router](router.md#reserving-for-each-new-device-of-a-session).

The agent looks for new devices when it has nothing else to do, about every 15 seconds. It writes to no device
that is already in your device list; **Set up again** overrides that for one device. A device that reads
"Failed" or "Not known" is left alone until you press **Try again**. An agent from before sessions gets no work
from one.

| In the list | What it means |
|---|---|
| Waiting | The device's network was seen; the agent has not started on it. |
| Waiting for you | The session asks before each device, and you have not pressed **Set up** or **Skip**. |
| Skipped | You pressed **Skip**. |
| Not set up | The session ended before the agent started on it. |
| Setting up | The agent has it now. |
| Waiting for it on your network | The device took the Wi-Fi settings. The server waits to see it. |
| Sending the settings | It was seen, and gets the settings of the template. |
| Configured | The settings were sent and read back. **Open device** goes to its page. |
| Some settings did not arrive | The reason is beside it. Send them from the page of the device. **Open device** goes there; a setup that a newer one replaced has no such link. |
| Not seen on your network | Not found within 5 minutes. Check the Wi-Fi password, and that the server can reach that network. **Look again** searches once more, also after the session ended. Where the setup was not known to have worked, **Try again** runs it once more while the session runs. |
| Failed | The reason is beside it. |
| Not known | The device may have the settings and have left its own network: **look on your home network first**. |
| Already in your list | Nothing was written to it. |

Until its settings have arrived, a new device has no login, so anybody on your network can open it.

**A device that got the Wi-Fi is finished by the server**, also after you stopped the session or it ended. The
server searches `discovery.networks` for it, so it must reach the network the device joins. Where it finds the
device, it adds it to the device list, assigns it the session's template and sends it the settings, the login
last. It does not send the Wi-Fi the device has just joined. A device reads **Configured** only when the settings
were read back from it; a setting for a part its model does not have is left out, and the reason beside
**Configured** names it ([what a model lacks](ui-guide.md#settings-a-device-cannot-take)). A device that was in the list already keeps its own templates, and they win over the
session's. Where you set a device up again, only the newest setup sends to it. With `discovery.automatic: false`
the server searches for nothing: search on the Devices page within 5 minutes.

**Name the new devices** under **Devices set up lately**, on the same page. It lists the devices that the server
found after their setup, of this session and of earlier ones. They stand in the order in which a session first saw
their own network, the latest first. Type a name and press **Save** or Enter. The name is kept in Shelly Manager;
the device and its host name stay as they are. A device that was not seen is not listed until **Look again** finds
it. A session that ended 30 days ago is removed, but the last session is kept; a device leaves this list when no
kept session holds it.

The page does not do these; a task for one device through the [API](../api/api-overview.md) does
(`POST /api/v1/provisioning/tasks`, type `provision_named_device`): an open Wi-Fi network, and a setup of one
named network without a session. Such a task also works with an agent from before sessions. A session needs a
server with an agent key and an admin key (or `admin_auth: none` with a port of its own for the agent); where one
is missing, the page says which.

For each device the agent asks for its generation, model and hardware address and reports them to the server
**before it writes anything**. Then it sends the Wi-Fi settings and asks for a restart. It gives the device no
name and no login. Each setup is also a task, listed under **Earlier set-ups** on New devices and named after the device's network.
If the report does not reach the server, no settings are sent to the device, and the task reads `failed` once
the agent can send that result. A step that fails after the device took the Wi-Fi settings reads `failed` and
says to look on your network; a restart request that gets no answer is not such a failure, because the device
may have joined your network before it answers. A task reads "Not known" in the API as `failed`, with
`not_known` in its result.

What the task says when the device did not take something:

- **A setting other than the login** (a device name that a task created through the API gives, for example):
  the Wi-Fi settings are still sent. The
  message goes on with "Not set on the device:" and names each one, with the reason: the device refused it, it
  gave no answer (it may be set), or its generation is not supported.
- **The login** (the agent of a session sends none; a task created through the API, and the `provision` command, can):
  if the device refuses it, or is of the second generation or later, the task reads `failed`, no Wi-Fi settings
  are sent and the device keeps its own network. If the device gave no answer to the login, it may have taken
  it: reset the device before you try again. A task with `enable_auth: true` needs `auth_user` and `auth_password` as
  text; the API refuses any other form with `400`, and the agent fails a task that has another form of
  `enable_auth` before it sends anything to the device. A run with an empty user or password, such as `provision
  --enable-auth` without `--auth-password`, ends before anything is written to the device.

A task that you cancel stays canceled. An agent that already has it finishes its run, and what it reports is
shown in the task's result.

**A result can come late.** While the agent cannot send it, the task can read as still running (`assigned` or
`in_progress` in the API), also when the device is set up. The agent keeps the result and sends it at a later
poll, and the task then reads `completed` or `failed`. An agent that is restarted before that loses the result;
when it comes back under the same id, its next poll ends the task as "Not known".
A result that the server
rejects for good (for example, because the task is no longer this agent's) is not sent again. In both cases, if the
task stays as it is, look for the device, then cancel the task. If you set a task to `pending` again before its old
result arrives, the server refuses the old result and the agent runs the task again.

The server keeps the password only until the task ends, and no answer to you, in the web page or through the
API, shows it. A
task whose password was removed cannot be made pending again: create a new one. An agent gets a task with a password only when
its poll carries the agent's own token, and the same holds for a task for one new device. Update server and agent together: the server gives a task for one new
device only to an agent that reports the device first, and the task page says that the agent needs an update.
