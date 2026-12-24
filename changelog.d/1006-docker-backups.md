Fixed
- With Docker, backups and exports are kept on the data volume and survive a new container: the image
  and the Compose files put them in `/data/exports`. A new container does not have what an older one
  holds, so before you upgrade from v0.7.0-beta.1 or older, bring your backup over as the section
  "From v0.7.0-beta.1 or older" of `docs/guides/docker.md` says. The image setting wins over
  `export.output_directory` in a configuration file that you mount; `sync.export_base_dir` still wins
  over both, and a restore from the web page now looks in that folder too. Refs
  ginsys/shelly-manager#1006.
