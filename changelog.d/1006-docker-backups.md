Fixed
- With Docker, backups and exports are kept on the data volume and survive a new container: the image
  and the Compose files put them in `/data/exports`. Before you upgrade, copy what an older container
  holds out with `docker cp <container>:/app/data ./shelly-old-data`: the new container does not have
  it, and the web page does not restore a backup from its old place (use `shelly-manager restore
  <file>` with the server stopped). The image setting wins over `export.output_directory` in a
  configuration file that you mount; `sync.export_base_dir` still wins over both. Refs
  ginsys/shelly-manager#1006.
