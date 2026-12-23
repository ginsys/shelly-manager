# Repository Guidelines

## Project Structure & Module Organization
- `cmd/shelly-manager`, `cmd/shelly-provisioner`: CLI entry points and main binaries.
- `internal/...`: application packages (API, configuration, database, discovery, metrics, notification, opnsense, plugins, service, shelly, sync, testutil).
- `configs/*.yaml`: runtime configuration examples; `.env.example` for environment variables.
- `deploy/`: Docker, Docker Compose, Helm, and Kubernetes manifests.
- `ui/`: New SPA (Vue 3 + Quasar) replacing the legacy UI.
- `bin/`: build output; `data/`: local data like `shelly.db` (ignored).
- `ARCHITECTURE.md`: the code map, the main flows, the rules the code keeps and its boundaries. Keep ARCHITECTURE.md current: a PR that changes the map, a flow, a rule or a boundary updates it.

Note: For ongoing work and acceptance criteria, see GitHub Issues and Milestones.

## Build, Test, and Development Commands
- `make build`: build both binaries to `bin/`.
- `make run` / `make run-provisioner`: run manager/provisioner locally.
- `make test`: fast test pass; `make test-all`: full suite.
- `make test-coverage-ci`: coverage + race, writes `coverage.html`.
- `make test-ci`: replicates CI (deps, coverage, threshold check, lint, frontend type-check ratchet, vitest). Run before commits.
- `make lint`: formatting, vet, golangci-lint.
- `make typecheck-check`: frontend `vue-tsc` baseline ratchet (see `ui/typecheck-baseline.json`).
- `make fix`: `gofmt` + `goimports` + `golangci-lint` fixes; `make dev-setup`: init local dev (hooks).
- Docker: `make docker-build`, `make docker-run`, `make docker-stop`.

## Coding Style & Naming Conventions
- Go code is formatted by `gofmt` and `goimports` (tabs/standard Go style).
- Lint with `golangci-lint`; fix via `make fix`.
- Package names: lower-case, short; exported identifiers use PascalCase, unexported camelCase.
- Files: tests end with `_test.go`; platform-specific files use suffixes (e.g., `_linux.go`).
- Architecture: maintain dual-binary separation (server vs. provisioner), structured logging, robust error handling.
 - Tooling versions: `go`, `golangci-lint` and `node` are pinned via `mise.toml`; run `mise install` to match local with CI. The frontend checks (`make typecheck-check test-vitest`) run on that `node`, so an environment that installs only the mise tools can run them too.

## Testing Guidelines
- Frameworks: `go test` with `testify` assertions.
- Minimum coverage gate: 27.5% (`make test-coverage-check`, included in `make test-ci`).
- Name tests `TestXxx` and place alongside code under `internal/...` or `cmd/...`.
- Run `make test-ci` before pushing; inspect `coverage.html` locally when needed.

## Commit & Pull Request Guidelines
- Create feature branches from `main` for all changes. Branch naming: `<type>/<issue>-<short-description>` (e.g., `fix/74-partial-updates`, `feat/80-refresh-button`).
- Open PRs against `main` and link the relevant GitHub Issue (e.g., `Closes #74`).
- Follow Conventional Commits with concise subjects (≤72 chars) and precise scopes.
  - Good: `feat(ui/export): add history slice`, `test(api): add pagination tests`
  - Avoid stuffing multiple changes in a single subject. Use short bullets in body.
  - Keep types/scopes focused: ui/export, ui/import, ui/metrics, docs/tasks, etc.
- PRs must: describe changes, link issues, include tests for behavior, pass `make test-ci` locally, and update `docs/` when touching APIs/architecture.
- A PR that makes a code decision carries a Code shape section: the choice, the option rejected and why, and whether `ARCHITECTURE.md` changed.
- For UI changes in `ui/`, attach screenshots or brief GIFs.
- Roadmap: link the GitHub Issue or Milestone that the change supports.
- See `CONTRIBUTING.md` for full branching strategy and PR workflow.

### Feature Completion & Commit Hygiene
- Ship features as complete units. Include code, tests, docs, and wiring before committing the feature.
- When you modify APIs or behaviors, update in the same commit/PR:
  - API docs in `docs/` (and `docs/README.md` index),
  - Root `README.md` usage notes where relevant,
  - a changelog fragment, `changelog.d/<issue>-<slug>.md` (format: `changelog.d/README.md`; never
    add an entry to `CHANGELOG.md`, and keep the two oldest headings as `changelog.d/README.md` says),
  - Any config examples in `configs/*.yaml`.
- Avoid follow‑up “forgot docs/tests” commits. If necessary during review, squash before merge.
- Keep unrelated refactors out of feature commits. Submit them separately with clear scope.

## Agent Gates (A1–A5)

Process rules for AI agents (Claude Code, Codex, and any other) working in this repo.
They constrain *how* work is done and are independent of any particular tool, harness or
machine — everything below is checkable by anyone with a clone of this repository.

- **A1 — Verify before planning.** Every factual claim about existing code, schemas,
  endpoints, config keys or counts carries a `file:line` actually read in that session.
  Anything uncitable goes in an explicit `ASSUMPTIONS` list, never stated as fact.
  Recompute every number from source — a figure carried over from an earlier draft is not
  verified. Never cite your own uncommitted change as evidence of an existing convention;
  check the base branch.
- **A2 — Destructive operations need a proven dry-run, not an asserted one.** Print the
  exact command, then show that the dry-run ran and what it produced. A tool *accepting*
  `--dry-run` is not proof it honoured it — external-dns webhook sidecars accept the flag
  and mutate anyway. If it cannot be proven, say so and stop rather than proceeding.
- **A3 — Stop means stop.** On "stop"/"wait"/"pause": no further edits, no further tool
  calls, one-line acknowledgement only.
- **A4 — No merge-ready claim without per-item evidence.** Read this checklist at the
  *start* of the work, not at review time — that is the failure this gate exists to
  prevent. For this repo:
  - `make test-ci` passes locally (see "Build, Test, and Development Commands") — quote
    the output, not just "tests pass"
  - coverage ≥ 27.5% (`make test-coverage-check`)
  - screenshot or GIF attached for any `ui/` change
  - docs, root `README.md`, a changelog fragment (`changelog.d/`) and `configs/*.yaml` updated in
    the same commit
  - PR links its issue; branch is `<type>/<issue>-<short-description>`
- **A5 — Re-read your own diff before claiming done.** Classes that have actually
  recurred here: stale-request races in async UI code (a late response rendering over a
  newer selection), non-idempotent migrations — prove idempotency by running twice —
  cross-test contamination from undisposed resources, and `$?` misuse around
  `if ! cmd`. Report what you checked, not that you checked.

Note on the type-check ratchet: `ui/typecheck-baseline.json` is `{}`; the real ratchet
lives in `ui/scripts/typecheck-baseline/` and the count is computed at runtime. A
baseline number quoted from a plan or issue is not verifiable statically — run
`make typecheck-check`.

## Security & Configuration Tips
- Do not commit secrets. Use `.env` and `configs/*.yaml`; see `.env.example` for keys (server, DB path, discovery, OPNSense, WiFi defaults).
- Prefer Docker Compose for local runs that touch networks: `make docker-run`.
- When adding integrations, ensure handlers/middleware in `internal/api` are covered by security tests.
 - Expose new endpoints behind authentication and document security controls in `docs/`. The exceptions are the health checks (`/livez`, `/healthz`, `/readyz`, `/version`), which answer without a key.
