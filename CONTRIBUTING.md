# Contributing Guide

Thanks for your interest in contributing! This document summarizes the local workflow, quality gates, and commit hygiene used in this repository.

## Contributing from outside the project

### Before you open a pull request

- Pick an issue that is open and that nobody works on. For anything bigger than a small repair, ask in the issue first.
- Keep one pull request open at a time.
- Run `make test-ci` and give the result in the pull request. If you cannot run it, say why, and leave the test box in
  the pull request's checklist unchecked. This also covers the places below that ask for a run before a commit or a
  push.
- By opening a pull request you state that you may give us this work under the project's licence, Apache 2.0
  ([LICENSE](LICENSE)).

### Changes written with AI

You may use AI tools. We use them too. We ask three things:

1. Name the tool, and say what you checked yourself.
2. Make sure that you understand the change. We ask one question about it, and we expect an answer in your own words.
3. Do not send changes to the build, CI, dependencies, logins or permissions. Open an issue instead. We write such a
   change ourselves and give you credit for the idea.

We ask the same when a change looks automated and does not say so. If we get no answer in 14 days, we close the pull
request. Reply on it when you have time, and we open it again.

### How we review

A maintainer reads every change from outside: first its security, then whether it fits the design, is correct and
tested, keeps existing users working, and can be maintained by us. The checks start only after a maintainer allows
them. A new push needs a new look. We may ask for changes, or make the repair ourselves with credit to you.

### How an accepted change lands

GitHub cannot merge a pull request from a fork here: `main` requires a Code Quality result, and GitHub makes none for a
fork. We put your commit on a branch of ours, with your name on it, and close your pull request with a link to ours.

## Local Dev & Tests

- Install tool versions pinned by `mise.toml` (Go, golangci-lint and Node 24; optional but recommended):
  - `mise install`
- Useful commands (same as CI):
  - `make test-ci` — deps → race+coverage → coverage gate → lint → frontend type-check ratchet → vitest (run before every commit)
  - `make test` / `make test-extra` — fast tests / full tests (network included)
  - `make lint` — gofmt, vet, golangci-lint
  - `make typecheck-check` — frontend `vue-tsc` baseline ratchet (`ui/typecheck-baseline.json`); lock in fixes with `cd ui && npm run typecheck:update-baseline`
  - `make ui-dev` / `make ui-build` — SPA dev/build (see `ui/README.md`)

## Documentation site

The documents are published from `main` at <https://ginsys.github.io/shelly-manager/>. The source stays ordinary
Markdown that reads well on GitHub.

- `make site` tests the site hooks and builds the site into `site/`; `make site-serve` serves it locally. Both need
  `python3` 3.11.5 or newer with `venv`, and install the pinned tools into `.venv-site/`.
- The menu is the `nav` list in `mkdocs.yml`. A new page under `docs/` goes into it, or under `exclude_docs` when it
  is not for the site. A Markdown file outside `docs/` becomes a page through `docs-map.yaml`.
- The build fails on a page that is not in the menu, a link to a file the repository does not have and a broken
  anchor. A link to a repository file that is not a page points at GitHub on the site.
- CI builds the site on every pull request (job `site`), and `Build Binary` fails with it.

## Branching & Pull Requests

All changes go through feature branches and pull requests against `main`.

### Branch Naming

Use the format `<type>/<issue>-<short-description>`:

- `fix/74-partial-updates`
- `feat/80-refresh-button`
- `docs/84-frontend-audit`
- `refactor/91-handler-cleanup`
- `test/95-database-coverage`
- `chore/99-dependency-update`

Types: `fix/`, `feat/`, `docs/`, `refactor/`, `test/`, `chore/`

### Workflow

From outside the project you cannot push a branch here. Fork the repository, clone your fork and add this repository as
the remote `upstream`. In the steps below, pull from `upstream main` instead of `origin main`, push to `origin` (your
fork), and give `gh pr create` the option `--repo ginsys/shelly-manager`.

1. Create a branch from `main`:
   ```bash
   git checkout main
   git pull origin main
   git checkout -b feat/80-refresh-button
   ```
2. Make changes, commit with conventional commits
3. Run `make test-ci` before pushing
4. Push and open a PR against `main`:
   ```bash
   git push -u origin feat/80-refresh-button
   gh pr create --base main
   ```
5. PR must pass CI checks before merge
6. After merge, delete the feature branch:
   ```bash
   git checkout main
   git pull origin main
   git branch -d feat/80-refresh-button
   ```

### PR Guidelines

- Link the GitHub Issue in the PR body (e.g., `Closes #80`)
- Keep PRs focused — one issue per PR
- Unrelated refactors go into separate PRs

### Handling Dependabot PRs

Use `@dependabot` commands in PR comments:

| Command | Effect |
|---------|--------|
| `@dependabot close` | Close PR, prevent recreation |
| `@dependabot ignore this dependency` | Ignore permanently |
| `@dependabot ignore this major version` | Ignore major updates |
| `@dependabot rebase` | Rebase the PR |
| `@dependabot recreate` | Recreate from scratch |

When deferring an update: comment `@dependabot close` with an explanation of why.

## Commit & PR Guidelines

We use Conventional Commits with concise subjects and precise scopes.

- Subject:
  - Keep ≤72 characters
  - Use a precise scope (examples below)
  - Don’t pack multiple features into a single subject — move detail to the body
- Body:
  - Short bullets for what/why
  - Reference issues if applicable

Examples

- `feat(ui/export): add history slice`
  - API clients, store, page
  - Tests for client
- `test(api): add pagination tests for devices`
- `docs(frontend): update Phase 7 progress and next steps`

Common scopes

- `ui/export`, `ui/import`, `ui/metrics`, `ui/admin`, `ui/stats`
- `api`, `service`, `database`
- `docs/frontend`, `docs/api`, `ci`, `chore`

## PR Requirements

- Describe the change and the rationale (what/why)
- Include tests for new behavior
- Update docs when touching APIs/architecture (docs/), and add a changelog fragment
- Pass `make test-ci` locally. From outside the project, if you cannot run it, say why
- Keep changes focused; unrelated refactors go into separate PRs

### Changelog fragments

Do not add an entry to `CHANGELOG.md`. Add one file, `changelog.d/<issue>-<slug>.md`, holding your entry, so two PRs
never conflict on it. The format is in `changelog.d/README.md`. A release assembles the fragments into
`CHANGELOG.md`.

- The `changelog-fragment` CI check fails a PR that adds no fragment, or that adds a line to `CHANGELOG.md`.
  It is the shared check of ginsys/.github. There is no local command for it.
- A change that needs no entry (CI, tests, docs only) takes the PR label `no-changelog`. The release
  pull request that the Release workflow opens carries the assembled `CHANGELOG.md`
  (`docs/development/RELEASING.md`). The check skips it, and it skips Dependabot and Renovate branches.

## Security & Secrets

- Never commit secrets. Use `.env` and `configs/*.yaml`; see `.env.example`.
- Admin-only endpoints are protected with the admin key; see `docs/SECURITY_SECRETS.md`.

## UI Notes

- SPA uses Vue 3 + Pinia + Quasar + ECharts; tests use Vitest and Playwright.
- Dev runtime config (`/app-config.js`) is served by the Go server in dev; see `ui/README.md`.

## Questions

If you need feedback on direction, ask in the issue before investing heavily. If there is no issue yet, open one or
start a discussion.

