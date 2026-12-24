Added
- Kubernetes manifests under `deploy/kubernetes` and a Flux Operator ResourceSet that installs the
  server from them: SQLite, PostgreSQL (external or CloudNativePG) or MySQL, exposure by HTTPRoute or
  Ingress, TLS inside the cluster and metrics. Refs ginsys/shelly-manager#958.
