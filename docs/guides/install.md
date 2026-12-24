# Choose how to install

Shelly Manager is one server with a web page. There are four ways to install it. All four need a computer or a
cluster that reaches your Shelly devices over HTTP.

| Way | For whom | What you need |
|---|---|---|
| [Docker](docker.md) | a home server or a NAS that runs containers. Take this one if you are not sure | Docker with Docker Compose 2.24.0 or newer |
| [Program on Linux](linux.md) | a Linux computer without Docker | systemd, an `x86_64` or `aarch64` processor, `sudo` |
| [Kubernetes with Flux](kubernetes.md) | a cluster that Flux already manages from a Git repository | Flux 2.8 and Flux Operator 0.53.0, or newer |
| [Kubernetes without Flux](kubernetes-without-flux.md) | a cluster where you apply files with `kubectl` | Kubernetes and `kubectl` 1.27 or newer |

To set up new devices over their own Wi-Fi network, add [the Wi-Fi agent](wifi-agent.md) later, on a computer
with a Wi-Fi card.

[Upgrade and roll back](upgrade-and-rollback.md) says what each way does for a new version.
