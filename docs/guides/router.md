# The router

The server can read the DHCP address reservations of an OPNsense router (Kea, IPv4). It sends only read requests
and changes nothing on the router. Set the router up, then press **Test** under Admin, on the Router card.

## What the router needs

- An API key and secret of a user on the router.
- For that user, two rights and no other. **Services: DHCP: Kea(v4)** lets the key read reservations; OPNsense has
  no smaller right that does. **System: Deny config write** makes the router refuse to save a change of its
  settings made with this key. Remove the second right for a server that is to make reservations
  ([issue 1134](https://github.com/ginsys/shelly-manager/issues/1134)).
- The key can still start, stop and restart Kea, for every network the router serves, and delete IPv4 leases, so
  keep it as safe as a password of the router.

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
address before its first, the server does not start.

Keep the key and secret in the environment or in files, not in the settings file: see
[secrets](../security/SECURITY_SECRETS.md). With Docker Compose, mount the certificate file into the server's
container.

On Kubernetes, give `routerSecret` and `settings.router`: see [the parameters](kubernetes-parameters.md).

## What a device shows

The page of a device has a line **Reservation**, and the list of devices a column with the same words. The server
asks the router each time one of them is loaded and stores nothing. A reservation counts when it is in the set
`network` and names the device's hardware address.

| Shown | Meaning |
| --- | --- |
| An address | The router reserves this address for the device. |
| another address than the device has | The reserved address is not the one the server knows for the device. |
| another host name: a name | The reservation and the device both have a host name, and the two differ. |
| No reservation | The router has none for this device in the set network. |
| Not set up | The server has no router. The list then has no column. |
| The router does not answer | The server got no answer from the router. |
| Could not read the router. See Test under Admin. | The server reached the router and could not read the reservations. Test and the server's log say more. |
| Could not read the reservations. | The server gave no answer about them. The list then has no column. |

The list says the last three once, above the table. Where the router does not answer or cannot be read, the column
shows `-`.

## What could be reserved

`GET /api/v1/devices/{id}/reservation` reads the router and says what it holds for one device and what could be
saved. It saves nothing.

- **The address the device has** is the one of the lease of its hardware address, else the one in the device list.
- **A new reservation** gets that address where it lies in the range and is free, else the lowest free address of
  the range. Free means: no reservation, no lease of another hardware address that has not run out, no declined
  lease that has not run out, and not the address of another device in the list. A device with a fixed address that
  is not in the list is not seen.
- **An existing reservation** keeps its own address, also outside the range.
- **The host name** is the one the device reports. A name with other signs than letters, digits, `-`, `_` and dots
  counts as not known. With no name, a new reservation has none and an existing one keeps its own.
- **The description** is the device's name, its description, its first host name and its model, without the empty
  ones, cut at 255 bytes.
- **A reservation of the device in another network** of the router is named and left as it is.

Nothing can be saved where the device list has no hardware address for the device, where Kea is switched off, does
not run or uses its own configuration file, and, for a new reservation, where the range leaves the network or meets
a pool.

With a reservation, the answer says whether it is **in effect**: `yes` where the running Kea marks the device's
lease as reserved and the lease holds that address, else `unknown`, because the router has no call that says it.
It also says whether the device **uses** the address.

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
