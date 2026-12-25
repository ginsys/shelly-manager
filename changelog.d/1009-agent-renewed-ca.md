Fixed
- The Wi-Fi agent takes a renewed certificate authority from the file of `SSL_CERT_FILE` without a restart.
  The certificate it started with stays trusted until it restarts. Fixes ginsys/shelly-manager#1009.
