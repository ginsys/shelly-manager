# Secrets Management and Secure Configuration

This guide shows how to configure sensitive settings with environment variables and Kubernetes Secrets (or mounted secret files), and how to enable safe export downloads.

## Environment Variables (12-factor)

The app supports environment overrides via `SHELLY_` prefix and dot→underscore mapping. Sensitive fields also support the `_FILE` convention (value read from file).

Supported secret keys (value or `_FILE`):
- SHELLY_SECURITY_ADMIN_API_KEY
- SHELLY_SECURITY_AGENT_API_KEY (the manager's agent key)
- SHELLY_SECURITY_METRICS_API_KEY (opens the Prometheus address, nothing else)
- SHELLY_SECURITY_ENCRYPTION_KEY and SHELLY_SECURITY_ENCRYPTION_KEY_OLD (the key of the stored secrets and the one it replaces: 32 random bytes in base64, `openssl rand -base64 32`. A server start with a key encrypts what is stored, and the database then needs that key: keep a copy outside the server. See the [design](../development/SECRETS_AT_REST_DESIGN.md))
- SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD
- SHELLY_ROUTER_API_KEY and SHELLY_ROUTER_API_SECRET (the key of the OPNsense router; see the [router guide](../guides/router.md))
- SHELLY_API_KEY (provisioner agent: send it the agent key, never the admin key)
- SHELLY_PROVISIONING_AGENT_SEED (provisioner agent: the seed that makes its signing key; 64 hexadecimal characters. `shelly-provisioner seed` prints a new one, so its output belongs in the secret store and nowhere else. The agent never logs, prints or sends it, and it has no flag. The manager reads the variable too, because both programs share one table, and uses it nowhere.)

`SHELLY_SECURITY_AGENT_API_KEY` also takes the `_FILE` form. Kubernetes can keep using `secretKeyRef`.

The Configuration card of the Admin page (`GET /api/v1/admin/configuration`) says of a secret only `set` or `not set`, and where it came from: never the value, a part of it or its length.

A plain variable that has a value wins over its `_FILE` form. An empty value counts as not set, for the variable and for the file content: an empty variable falls through to the `_FILE` form, and with neither a value nor a readable, non-empty file the key from the config file stays. So a Compose file that always sets `SHELLY_SECURITY_ADMIN_API_KEY=${ADMIN_API_KEY:-}` or `SHELLY_SECURITY_AGENT_API_KEY=${AGENT_API_KEY:-}` can carry the `_FILE` line beside the plain line. The shipped `deploy/docker/server/compose.yaml` is not such a file: it needs the plain admin key, or an empty one with [`security.admin_auth: none`](#without-an-admin-key). A `_FILE` variable that is set to a path the process cannot read (a typo in a mount path, a missing Docker secret, a directory) stops the start-up with an error that names the variable and the path, because an empty admin key would leave every guarded route open. A plain variable with a value is used before the file is looked at, so it hides an unreadable file, and an unset or empty `_FILE` variable is not an error.

Two keys, two jobs. The admin key opens every guarded route (but see [the agent's own port](#the-agents-own-port)). The agent key opens only the six routes the provisioner agent calls (register, poll tasks, update task status, report discovered devices, report a session scan, health), so a leaked agent key cannot reach the admin-only configuration, device or admin routes, and cannot create tasks. On its own it opens register and health only: each agent gets its own token when it registers, and poll, task status, session scan and report need that token, so one agent cannot read another agent's tasks or mark them done. In the default `open` enrolment mode (see below), a holder of the agent key can still register a new agent id and claim tasks nobody was assigned, and can take over an id that has been silent for 5 minutes, so treat the agent key as a secret too: a task carries its configuration (any Wi-Fi settings or device credentials in it). Use two different values. While the admin key is empty, the agent key has an effect only on [the agent's own port](#the-agents-own-port).

**Strict enrolment closes what the agent key still allows.** The agent key can register a new keyless agent id, claim tasks nobody was assigned and take over an id silent for 5 minutes. Setting `security.agent_enrolment` (`SHELLY_SECURITY_AGENT_ENROLMENT`) to `strict` ends all three for a keyless agent: the manager refuses a register without a public key (with `403`, or `400` when it carries a `signature` that is not empty), and the token of any agent that is not approved by its key authorizes nothing. In `strict` the agent key alone creates no keyless id, issues no token and opens no claim, so a leaked agent key lets nobody in; only the admin key holder can approve an agent (with `security.admin_auth: none`, anybody who reaches the server's own port). A holder of the agent key can still ask to enrol by key, which leaves a `pending` row (a soft limit of 20 at a time; concurrent registrations can exceed it) that works only once the admin key holder approves its fingerprint. `strict` needs an admin key and refuses to start without one, except with [`security.admin_auth: none`](#without-an-admin-key), which closes the agent routes unless [the agent has its own port](#the-agents-own-port). The default is `open`, which behaves as above. See the API overview, "Strict enrolment".

**The metrics key.** `security.metrics_api_key` (`SHELLY_SECURITY_METRICS_API_KEY` or `_FILE`) is the only key that opens `GET /api/v1/metrics/prometheus`; neither the admin key nor the agent key does, and the metrics key opens nothing else. Prometheus sends it as `Authorization: Bearer <key>`. With no metrics key the address is open, as before. A key equal to the admin or agent key, or one that starts or ends with a blank or holds a line end or another control character, stops the start-up. The final newline of a key file is fine; a file written with CRLF keeps the CR and is refused. An unset or empty value is no key.

## Stored passwords

The server stores the passwords of your devices, templates and notification channels encrypted with
`SHELLY_SECURITY_ENCRYPTION_KEY`. In the install files the key stands beside the admin key. Keep a copy of it
outside the server: without it the encrypted passwords cannot be read, in the database or in a backup of it. A
[managed deployment](#managed-deployment) does not start without the key. Another installation starts without one
and stores them readable, unless its database is already encrypted: such a database never starts without its key.

- **To replace the key:** stop every server and every running command. Set the new key, and the present one as
  `SHELLY_SECURITY_ENCRYPTION_KEY_OLD`. Start one server. Its log says `Passwords encrypted again with key` (at
  the log level `info`). Then take the old key out and restart the server, so that it no longer holds that key.
  Keep the old key as long as you keep backups that were made with it.
- **If the key is lost:** stop every server and every running command. Set a new key, with no old one, and start
  one server. It refuses, and its log names the id of the lost key.
  The next step removes what only the lost key opens, which are the stored passwords and other secrets: set-up
  tasks that are not finished fail, and stored export files made with that key stay closed. Set
  `SHELLY_SECURITY_ENCRYPTION_KEY_OLD=lost:<id>` and start again: the server removes them, says so and stops. Take
  that line out and start it again. The Devices page lists what you have to type again.

After a change of these lines, recreate or restart the server: Compose `docker compose up -d`, systemd
`sudo systemctl restart shelly-manager`. The development Compose file (`deploy/docker-compose`) takes the two
values from `ENCRYPTION_KEY` and `ENCRYPTION_KEY_OLD` in your `.env`.

On Kubernetes, follow [Replace the encryption key](../guides/kubernetes-upgrade-and-recovery.md#replace-the-encryption-key).

## Managed deployment

Set `security.managed_deployment` (`SHELLY_SECURITY_MANAGED_DEPLOYMENT=true`) when the installation is set up from outside, for example by Kubernetes. Off is the default. When it is on:

- The server does not start without an admin key (unless [`security.admin_auth` is `none`](#without-an-admin-key)), with one that no request header can carry (the rule of the metrics key above), without an [encryption key](#stored-passwords), nor with `SHELLY_SECURITY_VALIDATION_TEST_MODE=true`.
- `POST /api/v1/admin/rotate-admin-key`, `POST /api/v1/metrics/enable` and `POST /api/v1/metrics/disable` answer `403` (`MANAGED_DEPLOYMENT`; the rotation answers `FORBIDDEN` with `security.admin_auth: none`) and change nothing. Change the secret or `metrics.enabled` where the server gets it, and restart.
- `GET /api/v1/metrics/prometheus` is closed (`403`) until a metrics key is set.
- An empty `security.cors.allowed_origins` allows no other origin, for HTTP and for the live metrics connection. The server's own page still works, as long as the browser's `Origin` host equals the `Host` header the server receives. Behind a proxy that replaces `Host`, list the public origin.
- MySQL must be 8.0.17 or later; MariaDB is refused. The server checks before it reads or changes the schema.

## The agent's own port

`server.agent_port` (`SHELLY_SERVER_AGENT_PORT`, default `0`: none) opens a second listener for the provisioner agent, with the host and the TLS certificate of the first. Point the agent's `api.url` at it.

- It answers only the six routes of the agent. Every other path and method answers `404`, and the first port refuses those six with `403`, unless an earlier check refuses first, for example `401` for a body with no key where an admin key is set, or `415` for a content type the server does not take.
- Nobody is the administrator there. Only the agent key opens it, and the admin key counts for nothing.
- It has the protections of the first port and its own request-limit counters.
- The start needs `security.agent_api_key`, a value that a request header can carry, that the server's header check lets through (a random key of letters and digits does) and that differs from the admin key, and a port that differs from `server.port`. With `security.admin_auth: none` it also needs `security.agent_enrolment: strict`.

With `security.admin_auth: none` the port switches provisioning on. The routes under `/api/v1/provisioner/` and `/api/v1/provisioning/` on the first port open, behind the other-website check, so **anybody who reaches the first port can approve an agent and create tasks**. An agent gets in only with the agent key and that approval.

## Without an admin key

`security.admin_auth` (`SHELLY_SECURITY_ADMIN_AUTH`) is `key` by default. `none` runs the server with no admin key, and **anybody who reaches it can use it**. Do this only where something else decides who reaches it: a sign-in proxy that is the only way in, or a network where you trust everybody.

The server does not start with `none` beside an admin key, with `SHELLY_SECURITY_VALIDATION_TEST_MODE=true`, or with a `security.cors.allowed_origins` entry that is not one origin. Any other word than `key` or `none` stops the start too. With `none`:

- Anybody who reaches the server can download a backup, and a backup holds the saved passwords: those of devices and templates, and the Wi-Fi password of a provisioning task that has not ended.
- The routes of the Wi-Fi agent (`/api/v1/provisioner/`, `/api/v1/provisioning/`) answer `403`, unless [the agent has its own port](#the-agents-own-port). The key rotation answers `403`.
- On the other `/api/v1` routes, `GET` included, a request that another website makes a browser send answers `403`, unless its origin is in `security.cors.allowed_origins`. `GET /api/v1/version` and `GET /api/v1/metrics/prometheus` are not checked. A request with no `Sec-Fetch-Site` and no `Origin` header passes, as from a script, or from a browser that reads over plain HTTP.
- A proxy in front must keep the `Host` header, or the address the browser uses must be in `security.cors.allowed_origins`.
- A website that points its own name at the server's address (DNS rebinding) gets past the check. A sign-in proxy stops it; a closed network does not.
- An empty `security.cors.allowed_origins` allows no other origin, as in a managed deployment.

Other relevant config keys:
- SHELLY_EXPORT_OUTPUT_DIRECTORY (safe download base directory)

Example (Docker Compose `.env`):

```
ADMIN_API_KEY=use-a-strong-long-random-secret
AGENT_API_KEY=use-a-different-strong-random-secret
EXPORT_OUTPUT_DIR=/data/exports
```

Compose files pass these through as:

```
environment:
  - SHELLY_SECURITY_ADMIN_API_KEY=${ADMIN_API_KEY}
  - SHELLY_SECURITY_AGENT_API_KEY=${AGENT_API_KEY:-}
  - SHELLY_EXPORT_OUTPUT_DIRECTORY=${EXPORT_OUTPUT_DIR}
  # SMTP (prefer using *_FILE mounted from Docker secrets)
  - SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD=${SMTP_PASSWORD:-}
  # Provisioner agent: sends the agent key (the admin key if AGENT_API_KEY is unset)
  - SHELLY_API_KEY=${AGENT_API_KEY:-${ADMIN_API_KEY:-}}
```

### Docker secrets / mounted files (`*_FILE`)

For Docker/Compose or Kubernetes mounts, point `*_FILE` env vars to file paths:

```
environment:
  - SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD_FILE=/run/secrets/smtp_password
  - SHELLY_SECURITY_ADMIN_API_KEY_FILE=/run/secrets/admin_key
  - SHELLY_SECURITY_AGENT_API_KEY_FILE=/run/secrets/agent_api_key
volumes:
  - ./secrets:/run/secrets:ro
```

## Kubernetes Secrets

Create a Secret:

```
kubectl create secret generic shelly-manager-secrets \
  --from-literal=ADMIN_API_KEY="use-a-strong-long-random-secret" \
  --from-literal=AGENT_API_KEY="use-a-different-strong-random-secret"
```

Reference it in a Deployment (Kustomize/Helm overlays):

```
env:
  - name: SHELLY_SECURITY_ADMIN_API_KEY
    valueFrom:
      secretKeyRef:
        name: shelly-manager-secrets
        key: ADMIN_API_KEY
  - name: SHELLY_SECURITY_AGENT_API_KEY
    valueFrom:
      secretKeyRef:
        name: shelly-manager-secrets
        key: AGENT_API_KEY
  - name: SHELLY_EXPORT_OUTPUT_DIRECTORY
    value: /data/exports
  - name: SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD
    valueFrom:
      secretKeyRef:
        name: shelly-manager-secrets
        key: SMTP_PASSWORD
```

Note: You can also mount secrets as files and use the `*_FILE` variant, but `secretKeyRef` to env is simplest in Kubernetes.

## Config File (configs/shelly-manager.yaml)

Relevant keys for reference (can be overridden by env):

```
security:
  admin_api_key: ""
  agent_api_key: ""
export:
  output_directory: ""

notifications:
  email:
    smtp_password: ""
```

## Security Tips

- Never commit secrets to git. Use `.env` (local), K8s Secrets/Secret Store in production.
- Rotate admin keys periodically and restrict who can access them.
- Prefer a dedicated exports directory (e.g., `/data/exports`) and ensure container permissions are appropriate.

### Admin Key Rotation API

Rotate the in-memory admin key without restarts:

```
curl -X POST http://localhost:8080/api/v1/admin/rotate-admin-key \
  -H "Authorization: Bearer $OLD_ADMIN_KEY" \
  -H "Content-Type: application/json" \
  -d '{"new_key": "REDACTED_NEW_KEY"}'
```

Notes:
- Requires current admin key via `Authorization: Bearer ...` or `X-API-Key`.
- Rotates key for protected HTTP routes and the metrics WebSocket. All of them share one key, so the switch is a single step: from the moment the call returns, the old key is refused everywhere and the new one is accepted everywhere. Each check reads the key once, so it sees either the old key or the new one. A few provisioner routes check more than once in one request (the agent-or-admin guard, then whether the caller may act for any agent). A rotation that lands between those checks can change the outcome of the later one, so such a request may be refused, or may skip an action that needs the admin key, and a retry gives the answer for the new key.
- For persistence across restarts, update your secret source (K8s Secret, Docker secret, `.env`).
- In a managed deployment the call answers `403`. A new key equal to the metrics key answers `400`.
- Keys for the live metrics connection that were given before the change no longer open it. Changing back to the earlier admin key while such a key is still within its 30 seconds makes an unused one work again. A connection that is already open stays open.
- The database keeps a hash of each such key, made with the admin key. Somebody who can read the database and has a connection key from a gateway log can test guesses of the admin key offline, so use a long random admin key. A used key's hash is removed at once; an unused one is removed by a later request for a key, once it has ended.
- The agent key is not touched by this call, so agents keep working. There is no API to rotate it: change the secret source and restart the manager and the agents. With `server.agent_port` set, a new admin key equal to the agent key is refused with `400`.
