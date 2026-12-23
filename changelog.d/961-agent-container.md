Changed
- The Wi-Fi provisioning agent runs in a container on a machine outside the cluster, with its own Compose file and polkit rule under `deploy/docker/agent/` (see `docs/guides/wifi-agent.md`); the server's Compose files no longer start it, and the image is now based on Debian 12, has `nmcli` and has no health check. Refs ginsys/shelly-manager#961.
