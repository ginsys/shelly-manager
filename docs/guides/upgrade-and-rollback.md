# Upgrading and rolling back

How to move a running install to the next release, and back. It names no version: the releases are
listed on the project's GitHub releases page, and the version of what you run is shown as below.

## What a release gives you

| What | Where |
|---|---|
| A tag, `vX.Y.Z` or `vX.Y.Z-alpha.N`, `-beta.N`, `-rc.N` | the GitHub releases page; every release is marked pre-release for now |
| Two images with that tag | `ghcr.io/ginsys/shelly-manager:<tag>` and `ghcr.io/ginsys/shelly-provisioner:<tag>` |
| The Kubernetes package, signed with cosign | `oci://ghcr.io/ginsys/shelly-manager/deploy:<tag>` |
| The Kubernetes files, to apply [without Flux](kubernetes-without-flux.md), from the first release after v0.7.0-beta.1 | the release's `shelly-manager-kubernetes-<tag>.tar.gz`, with `SHA256SUMS` |
| The server as a program for Linux, from the first release after v0.7.0-beta.2 | the release's `shelly-manager_<tag>_linux_amd64.tar.gz` and `..._linux_arm64.tar.gz`, with `SHA256SUMS` |
| The provisioner as a program for a host | the release's `shelly-provisioner_<tag>_linux_amd64.tar.gz` and `..._linux_arm64.tar.gz`, with `SHA256SUMS` |
| The notes | the changelog section of that tag |

Each image also keeps a tag made of its build date and commit, and the tag `latest`. **`latest` is the
newest build of `main`, and a release never moves it.** Do not use it to upgrade to a release, and
never to roll back.

To see which version you run: `shelly-manager --version`, or `GET /api/v1/version` (see
[the README](../../README.md#version)). The `VERSION` file in the repository is the *next* release, not
the one you run.

## Before you upgrade

1. **Read the notes of the release.** A change that repairs or refuses an existing database is named in
   its `Changed` or `Fixed` entry.
2. **Look at the size of the step.** While the project is below 1.0, a step to a new minor version
   (the middle number of `vX.Y.Z` changes) is where a breaking change lands. That is a changed or removed `/api/v1` route,
   a database change that needs the start-up repair or refuses start-up, a new archive format
   version, or a removed or renamed configuration key. A step from one `alpha.N` to the next is not
   meant to break anything.
3. **Take a backup of the database.** Create it in the web UI (Backups; in an older version Export & Import, then Backup Management)
   or with the export API, as [the export and import guide](export-import-system.md) and
   [the UI guide](ui-guide.md) describe. Include the passwords, or a rollback brings none back. Keep the
   backup's file name: a rollback needs it. The rollback below works for SQLite only. For PostgreSQL or MySQL,
   make a dump with the database's own tools.
4. **Have the encryption key ready.** A managed installation does not start without one. Your install guide says
   how to make it and where it goes; see also [Stored passwords](../security/SECURITY_SECRETS.md#stored-passwords).

## Upgrade

Pin the new tag for **both** images, in the place your install keeps it.

| Install | Where the tag is set |
|---|---|
| Docker Compose, the server | `TAG` in the `.env` beside `compose.yaml`; follow [the Docker guide](docker.md#upgrade) |
| The program on Linux | the folder that the link `/opt/shelly-manager/current` points at; follow [the Linux guide](linux.md#upgrade) |
| The repository's `deploy/docker-compose/`, for working on the code | the `TAG` variable, read by `docker-compose.yml` and `docker-compose.prod.yml` for the server image |
| Docker Compose, the agent (`deploy/docker/agent/compose.yaml`) | the `TAG` variable, on the machine that runs the agent |
| Kubernetes with Flux | the tag of your OCIRepository, as [the Kubernetes guide](kubernetes-upgrade-and-recovery.md) describes; follow that page for this install |
| Kubernetes without Flux | the release's files that you download; follow [Upgrade](kubernetes-without-flux.md#upgrade) of that guide for this install |
| The provisioner on a host | download the archive of the tag and `SHA256SUMS`, run `sha256sum -c --ignore-missing SHA256SUMS`, unpack the archive and replace the `shelly-provisioner` binary |

Then stop the old manager and start the new one (on a rolling update, scale it to 0 first). This is not for
Kubernetes, where your guide says when to stop the server. An older manager
does not take the upgrade lock, and with SQLite it still has the file open. At start the new one upgrades the
database, and **an upgrade cannot be undone**: this is why the backup comes first. Read
[the database upgrade guide](database-upgrade.md) for how the upgrade runs and what the repair does.

**If the manager refuses to start,** read its error, which names the upgrade step that failed, and the table in
[When startup refuses](database-upgrade.md#when-startup-refuses). On SQLite and PostgreSQL the failed step leaves
the database as it was before that step: fix the cause and start again, or, if no step was recorded in the
`schema_steps` table, pin the previous tag against that database. MySQL keeps the part of the step that was done,
and the next start repeats the step. This page gives no way back from that state.

## Roll back

Follow Go back of your install: [Docker](docker.md#go-back), [Linux](linux.md#go-back),
[Kubernetes with Flux](kubernetes-upgrade-and-recovery.md#go-back) or
[without Flux](kubernetes-without-flux.md#go-back).

For another install with SQLite the way is the same. It goes back to v0.7.0-beta.1 or later, the first with the
`restore` command:

1. Stop the manager, and every other command that uses this database. Stop a Wi-Fi agent too, and cancel the old
   set-ups before you start it again: a restored database holds again those that waited at the backup. Check that
   your backup file from before the upgrade is there.
2. Move the database file that your configuration names, with the files beside it (`shelly.db*` with the usual
   name), into a new folder on the same volume. Delete nothing.
3. Pin the previous tag for both images, as above.
4. Run the **previous** version's `shelly-manager restore <backup file>`, as
   [the export and import guide](export-import-system.md#restoring-with-the-server-stopped-sqlite) describes.
5. Only after `Restored`, or `already holds this backup`, start the manager.

Everything written after the backup is lost.

**Pinning the previous tag alone is not a rollback** after the upgrade that encrypts the passwords: an older
manager refuses that database, and v0.7.0-beta.0 does not even notice the change. So restore the backup.
