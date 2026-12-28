Added
- `server.agent_port` (`SHELLY_SERVER_AGENT_PORT`) gives the Wi-Fi agent a port of its own, where only the
  agent's requests are answered and nobody is the administrator. With it, a server without an admin key
  (`security.admin_auth: none`) can provision devices, given an agent key and strict enrolment. The agent's
  `api.url` then points at that port. A wrong enrolment setting no longer has its value printed at start. The
  Kubernetes package and the Docker files follow. Refs ginsys/shelly-manager#1128.
