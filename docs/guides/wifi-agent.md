# Run the Wi-Fi agent in a container

A new Shelly device is its own Wi-Fi access point. To give it your Wi-Fi settings, a machine with a Wi-Fi card
must be near it. The Shelly Manager server can run anywhere, for example in a cluster; the provisioning agent
runs on that machine, in a container.

The agent does not configure Wi-Fi itself. It asks the machine's NetworkManager, over D-Bus, to scan, to join
the device's network and to leave it. What the agent then does is in
[Provisioner status and Wi-Fi scanning](provisioner-status.md).

## What the machine needs

- Linux 5.7 or newer, with Docker and Docker Compose.
- NetworkManager 1.42 or newer, running, with polkit. The setup was tried with the NetworkManager of Debian 12
  (1.42) and Debian 13 (1.52), without a Wi-Fi card: that the agent joins a device's network is untried.
- One Wi-Fi card that nothing else needs. The agent takes it off whatever network it is on. Read "Name the Wi-Fi
  card" in [the status guide](provisioner-status.md) before you choose it.
- The card within reach of the new devices, and a network path to the server.

## 1. Make the agent's user

The agent runs as uid 10001 in its container, and the machine's D-Bus answers only a user it knows. So the
machine needs a user with that uid before the agent starts:

```sh
sudo useradd --system --uid 10001 --no-create-home --shell /usr/sbin/nologin shelly-agent
```

If uid 10001 is taken on the machine, this setup does not fit it.

Without the user, the agent cannot read the card. `nmcli` in the container says:

```text
Error: Could not create NMClient object: Could not connect: Unexpected lack of content trying to read a line.
```

## 2. Allow that user to use NetworkManager

Copy [50-shelly-agent.rules](../../deploy/docker/agent/50-shelly-agent.rules) to the machine:

```sh
sudo install -m 0644 50-shelly-agent.rules /etc/polkit-1/rules.d/50-shelly-agent.rules
```

It allows the user `shelly-agent` three NetworkManager actions: scan, connect, and change the system's
connections.

**The rule cannot name one card.** NetworkManager does not tell polkit which card or profile an action is for.
So this user, and with it whoever controls the agent's container, can change every network connection of the
machine, including the one you reach it by. Use a machine where that is acceptable.

The container runs without extra privileges and needs no AppArmor or SELinux option on Debian, where this was
tried. A system whose AppArmor or SELinux filters D-Bus needs its own rule.

## 3. Put the files on the machine

Make a directory, and copy [compose.yaml](../../deploy/docker/agent/compose.yaml) into it. In the same
directory:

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
uncomment the two lines for it in `compose.yaml`.

## 4. Start it and approve it

The Compose file starts the agent in `strict` enrolment: it signs in with its own key, and the server lets it
in only after you approve that key. Set the server's `SHELLY_SECURITY_AGENT_ENROLMENT` to `strict` too, so that
the agent key alone lets nobody in.

```sh
docker compose up -d
docker compose logs agent
```

The log shows the agent's fingerprint. Compare it with the one the server shows as pending (the web UI's
Provisioning Agents page), then approve it. [Enrolling by key](provisioner-status.md#enrolling-by-key) has the
details.

## 5. Check the card

```sh
docker compose exec agent ./shelly-provisioner status
```

The lines are explained in [the status guide](provisioner-status.md). This command scans with the card.

If the log says `The Wi-Fi card cannot be used`, the `problem` field says why. For a card that cannot be read:
check that NetworkManager runs and that the user of step 1 exists.
