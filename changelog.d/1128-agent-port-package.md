Added
- The Kubernetes package can give the Wi-Fi agent a port and a Service of its own (`agentPort.enabled`), and then
  runs the agent with `adminAuth: none` too; the Docker, Linux and no-Flux guides say how to do the same. A port
  number with a fraction in the settings file now stops the start. Fixes ginsys/shelly-manager#1128.
