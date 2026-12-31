# The router

The server reads the DHCP address reservations of an OPNsense router (Kea, IPv4). On request it also saves the
reservation of one device, or of each new device of a session, and puts the router's saved settings into effect. It
deletes nothing on the router. Set the router up, then press **Test** under Admin, on the Router card.

Optional, and only for OPNsense: everything else works without a router.

## What the router needs

- An API key and secret of a user on the router.
- For that user, the right **Services: DHCP: Kea(v4)**. It lets the key read and save reservations and restart
  Kea; OPNsense has no smaller right that lets it read.
- For a server that is only to read, also the right **System: Deny config write**. It makes the router refuse to
  save a change of its settings made with this key, so a server that is to save reservations must not have it.
  Version v0.7.0-beta.7 only reads: take this right from a key made for it before anybody saves with that key.
- The key can change and delete everything of Kea's IPv4 settings and leases, and start, stop and restart Kea,
  for every network the router serves, so keep it as safe as a password of the router.

The calls are those of the API of OPNsense 26.7.11.

## What the server needs

- A network path to the router's web port, over HTTPS.
- The certificate of the authority that signed the router's web certificate, in a PEM file. For a self-signed web
  certificate, that is the certificate itself. The certificate must name the host or address of `url` as a subject
  alternative name. There is no switch that turns the check off.

## Settings

Set all seven or none. With only some of them set, the server does not start and names the missing ones.

| Setting (`router:`) | Environment variable | What it holds |
| --- | --- | --- |
| `url` | `SHELLY_ROUTER_URL` | `https://host` or `https://host:port`, with no path after it (a final `/` is fine) |
| `api_key` | `SHELLY_ROUTER_API_KEY` or `_FILE` | the API key |
| `api_secret` | `SHELLY_ROUTER_API_SECRET` or `_FILE` | the API secret |
| `ca_file` | `SHELLY_ROUTER_CA_FILE` | path of the PEM file, as the server sees it |
| `network` | `SHELLY_ROUTER_NETWORK` | the Kea subnet, such as `192.0.2.0/24` |
| `range_start` | `SHELLY_ROUTER_RANGE_START` | first address to choose reservations from |
| `range_end` | `SHELLY_ROUTER_RANGE_END` | last address |

The range must lie in the network and outside the address pools that the router's Kea hands out. With its last
address before its first, the server does not start. The range must not hold the router's own address: where `url`
is that address as an IP address, it is neither proposed nor saved, but from a host name in `url` the server does
not know it.

Keep the key and secret in the environment or in files, not in the settings file: see
[secrets](../security/SECURITY_SECRETS.md). With Docker Compose, mount the certificate file into the server's
container.

On Kubernetes, give `routerSecret` and `settings.router`: see [the parameters](kubernetes-parameters.md).

## What a device shows

Where the server has a router, the list of devices marks what the router holds, and the page of a device has a line
**Reservation**. The server asks the router each time one of them is loaded and stores nothing. A reservation counts
when it is in the set `network` and names the device's hardware address.

In the list, a mark `✓` at the address says that the router reserves that address for the device, and a mark at the
host name says that the reservation holds that host name. Upper and lower case make no difference.

The list shows this once the reservations are read; the line with the `✓` then stands above the table.

| In the list | Meaning |
| --- | --- |
| `✓` at the address or the host name | The router holds the same. |
| Reserved: an address | The router reserves this address, and it is not the one in the list. |
| On the router: a name | The reservation holds this host name, and it is not the one in the list. |
| No mark and no line under the value | The router holds nothing for this value. |

Until the first read is done, and where the reservations cannot be read, the list marks nothing. A failed read is said
once, above the table. While the list reads the reservations again, it keeps the
marks of the read before.

The line on the page of a device shows one of these:

| Shown | Meaning |
| --- | --- |
| An address | The router reserves this address for the device. |
| another address than the device has | The reserved address is not the one the server knows for the device. |
| another host name: a name | The reservation and the device both have a host name, and the two differ. |
| No reservation | The router has none for this device in the set network. |
| The router does not answer | The server got no answer from the router. |
| Could not read the router. See Test under Admin. | The server reached the router and could not read the reservations. Test and the server's log say more. |

Where the read fails without an error of the router, the page of a device has no such line, and the list says
**Could not read the reservations.** above the table.

## Reserving an address

**Reserve an address** on the page of a device shows what would be saved, with the hardware address of the device.
You can change the address; the host name and the description come from what Shelly Manager knows of the device. For
a reservation that exists, the dialog shows old and new and marks what differs. Nothing is saved until you press
**Save the reservation** or **Change the reservation**.

Saving then tries to put the reservation into effect. That restarts the DHCP service of the router for a moment, and
also applies what somebody saved on the router and did not apply yet. **Put into effect** does only this step, without
a save; the dialog offers it where the reservation of the device may not be in effect.

The dialog then shows apart whether the reservation is **saved on the router**, **in effect** and **used by the
device**. When putting it into effect fails, **Try again** does only that step. Where it is not known whether the
router saved or applied something, the dialog says so and sends nothing more: wait, press **Read again** or open the
dialog again, and only then send it a second time. After a save the dialog does not show the change as in effect until
an apply succeeds. Where it is not known how an apply ended, **In effect** says **Not known** until an apply succeeds.
After a reload of the web page, the dialog only says what the router says.

## Reserving for each new device of a session

A [session that sets up new devices](wifi-agent.md#6-set-up-new-devices-in-the-web-page) can reserve an address for
each one: tick **Reserve an address for each device** before you press **Start session**. The box is there where the
server has a router, and is off at first.

The server does this after the agent has read the device's hardware address. The agent waits for it before it writes
to the device, so a device whose reservation is saved and in effect by then asks for that address. Where the router is
slow, the agent goes on before the work ends, and the row can then say to restart the device.

Where the server saves a new reservation, it then puts it into effect. That **restarts the DHCP service of the
router** for a moment, and also applies what somebody saved on the router and did not apply yet. Where that fails, the
row says so.

- The address of a new reservation is chosen as for **Reserve an address**, from the set range. A device that is not
  in the list gets a reservation without a host name. A device that is in the list, set up with **Set up again**, gets
  the host name the server holds for it, where that is a valid host name.
- A device that has a reservation in the set network keeps it as it is, and the router does not restart for it.
  Nothing on the router is changed or deleted, also not when the setup of the device fails.
- Where no address is reserved, the device is set up all the same, and its row says why. Where a save got no answer,
  the server reads the router again; where that does not show the reservation, the row says that it is not known.
- With a slow router and reports of the agent that get lost, the setup can fail before anything is written to the
  device. The server finishes its work on the router all the same, and after **Try again** a reservation that it saved
  is found there.

Each row of the session says how its reservation ended. Where it says **DHCP can be down for the whole network**,
start Kea on the router (**Services**, **Kea DHCP**). Where it says that something is not known, do what the row
says before you reserve again.

## What could be reserved

`GET /api/v1/devices/{id}/reservation` reads the router and says what it holds for one device and what could be
saved. It saves nothing.

- **The address the device has** is the one of the lease of its hardware address, else the one in the device list.
- **A new reservation** gets that address where it lies in the range and is free, else the lowest free address of
  the range. Free means: no reservation, no lease of another hardware address that has not run out, no declined
  lease that has not run out, and not the address of another device in the list; the network and broadcast address
  are never offered, nor is an IP address that `url` names. A device with a fixed address that is not in the list is
  not seen.
- **An existing reservation** keeps its own address, also outside the range.
- **The host name** is the one the device reports. A name with other signs than letters, digits, `-`, `_` and dots
  counts as not known. With no name, a new reservation has none and an existing one keeps its own.
- **The description** is the device's name, its description, its first host name and its model, without the empty
  ones, cut at 255 bytes.
- **A reservation of the device in another network** of the router is named and left as it is.

The router can answer with an empty list of leases where it could not look them up. An address that is in use can
then count as free.

Nothing can be saved where the device list has no hardware address for the device, where Kea is switched off, does
not run or uses its own configuration file, and, for a new reservation, where the range leaves the network or meets
a pool.

With a reservation, the answer says whether it is **in effect**: `yes` where the running Kea marks the device's
lease as reserved and the lease holds that address, else `unknown`, because the router has no call that says it.
This speaks of the address only: after a change of the host name or the description, it stays `yes` although the
change is not applied yet. One rare case also reads `yes` too early: Kea runs a reservation with another address, or with none,
the device's old lease still runs on the address that is saved now, and nobody applied since that save. It also says
whether the device **uses** the address.

## Saving a reservation

Both requests need the admin key, where the server has one.

`PUT /api/v1/devices/{id}/reservation` saves. It takes `shown`, the reservation as it was read, or `null` where
there was none, and `wanted`, the values to save. Only the address can be chosen: host name and description have
to be those of the proposal. A new address has to lie in the range and be free. The server reads the router again
first and saves nothing where something differs; the answer then holds the new state. A change keeps the other
settings of the reservation. Between that reading and the write, somebody can still change the router; the router
itself refuses a second reservation of one address or of one device in one network.

The answer says `saved`: `yes`, `no` or `unknown`. Where the router gives no usable answer, the server reads it
again and sends nothing a second time. It says `yes` where the values are there, and else `unknown`, because the
write can still be on its way: read the reservation again before a second save.

A saved reservation is not yet in effect. `POST /api/v1/dhcp/router/apply` puts into effect what is saved on the
router, also what somebody else saved there and did not apply. It restarts the DHCP service, for every network,
and waits up to 60 seconds; closing the request does not stop it. The answer says `applied` (`yes`, `no` or
`unknown`), where it is not `yes` also `why` (`key_refused`, `no_right` or `failed`), and `service` (`running`,
`stopped` or `unknown`).

Where the router gives no usable answer to the apply, `applied` is `unknown`, because the restart can still be under
way: wait, and read `service` and the reservation again before a second apply. The router gives one state for all
parts of Kea that are switched on (DHCPv4, DHCPv6, name updates), so `stopped` can mean that only another part than
DHCPv4 is down.

**A failed apply can leave DHCP stopped for the whole network.** With `applied` at `no` and `service` at
`stopped`, apply again, or start Kea on the router (Services, Kea DHCP). With `applied` at `unknown`, wait first.
While Kea is stopped, nothing can be saved, and apply still works.

A device takes its new address only when it asks the router again, for example after a restart. Shelly Manager
does not restart it.

## What Test answers

| Answer | What to look at |
| --- | --- |
| Not set up. The server has no router in its settings. | Set the seven settings and restart the server. |
| The router does not answer. | The host and port of `url`, and the network path. |
| The router's certificate does not check out. | `ca_file`, the certificate's dates, and the name it holds. |
| The router refuses the key. | The key and secret. |
| The key may not read the Kea reservations. | The user's right. |
| The router has no Kea network with the set address. | `network`, and the subnets of Kea on the router. |
| The address range does not lie within the network. | `range_start`, `range_end` and `network`. |
| The address range meets an address pool of the router. | The range, and the pools of that subnet. |
| The router's answer cannot be read. | The server's log. The address may not be an OPNsense router. |
| The router answers, the key may read, and the range is free of the router's pools. | Nothing. |

The server's log says more when a test fails. It can name the router's address, and it holds neither the key nor
the secret.

Test reads what OPNsense has stored. It does not notice that Kea is switched off or runs from its own file.
