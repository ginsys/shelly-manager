Removed
- The Kustomize files under `deploy/kubernetes/kustomize/` and the Helm and Kurel READMEs are gone. An
  installation made with them keeps running and is not converted; new installations use the Flux ResourceSet,
  as `docs/guides/kubernetes.md` describes, with its parameters, upgrade, backup and a restore Job for
  SQLite. Refs ginsys/shelly-manager#958.
