# GrepDocs

GrepDocs is a centralized tool to search, browse, and edit documentation across multiple git repositories, with rendered Markdown, full-text search, and direct commits back to source control.

This repository contains the **backend API** (`src/api`, Go) and the **web UI** (`src/ui`, React +
TypeScript, built with Vite). The UI is being built in Phase 4 of `docs/roadmap.md`.

To run GrepDocs on your own server, follow [`docs/howto/self-hosting.md`](docs/howto/self-hosting.md):
Docker Compose with the release image, Postgres, Redis and Caddy for HTTPS (`deploy/`). The rest of
this file is about developing it.

## Dev container (recommended)

`.devcontainer/` builds an environment with Go, Node, and every tool below at the versions CI uses,
and starts Postgres, Redis and pgAdmin next to it. You need only Docker and VS Code with the Dev
Containers extension (or any client that reads `devcontainer.json`).

1. Open the repo in VS Code and run **Dev Containers: Reopen in Container**. The first build takes a
   few minutes; `.devcontainer/post-create.sh` then installs Node (from `src/ui/.nvmrc`), creates
   `src/api/.env` if missing, installs the Go and UI dependencies, and installs Claude Code.
2. Fill in `src/api/.env` (see step 2 of the quick start below). Leave `DATABASE_URL` and
   `REDIS_ADDR` as they are: inside the container they are overridden to reach the `postgres` and
   `redis` services by name.
3. In the container's terminal: `make run` (it applies pending database migrations when it starts),
   and `make ui-dev` in a second one.

Ports 3000 and 5173 are forwarded to the same ports on your machine, because the OAuth redirect URLs
and `FRONTEND_URL` name them; if either is taken locally, forwarding fails instead of picking
another port. Postgres, Redis and pgAdmin are published by compose as usual. Do not also run
`make run` or `make ui-dev` on the host at the same time.

Claude Code is available both as `claude` in the container's terminal and as the VS Code extension.
Sign in once in either: they share their login and settings, which live in the `claude-config`
volume, so rebuilding the container keeps them.

The GitHub CLI (`gh`) is installed too: run `gh auth login` once, and the `gh-config` volume keeps
the login across rebuilds. Its token is stored in plain text and readable by anything running in the
container, Claude Code included, so prefer a fine-grained personal access token limited to the
repositories you work on (`gh auth login --with-token`) over the default OAuth login.

The container and `make infra-up` share one compose project (`grepdocs`), so they use the same
containers and the same database. GitHub Codespaces works through VS Code desktop, which forwards to
`localhost`; the browser-based editor uses `*.app.github.dev` URLs, which the OAuth apps do not allow.

For building and testing Docker images, **Reopen in Container** also offers
`GrepDocs (Docker-in-Docker)` (`.devcontainer/docker/`). It is privileged, so anything running in
it, Claude Code included, is effectively root on your machine: use it only for that work, then
switch back to the default `GrepDocs` config.

To run the container on a remote Linux machine over SSH while editing locally, see
`docs/howto/remote-dev-container.md`.

To work on the host instead, install the prerequisites below.

## Prerequisites

- **Go 1.26+** — `go.mod` pins `toolchain go1.27.4`, which the `go` command downloads automatically
- **Docker** (for Postgres, Redis, and pgAdmin via `docker-compose.yml` at the repo root)
- **golang-migrate** — only for `make migrate-*`, as the API applies migrations itself; install with `go install -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest`
- **sqlc** — install with `brew install sqlc` or `go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest`
  (if `sqlc`/`migrate` are not found, ensure `$(go env GOPATH)/bin` is on your `PATH`)
- **Node.js 26** (the version in `src/ui/.nvmrc`; `nvm use` picks it up) and npm — for the UI
- **golangci-lint** v2 — install with `brew install golangci-lint` (needed for `make lint`); CI uses
  the `GOLANGCI_LINT_VERSION` in `.devcontainer/Dockerfile`, so keep your local install on the same
  one (the same file pins sqlc and golang-migrate)

## Quick start

```bash
# 1. Start infra (Postgres, Redis, pgAdmin): postgres:5432, redis:6379, pgadmin:8080
make infra-up

# 2. Create your local environment file
cp src/api/.env.example src/api/.env
#    ... then fill in your OAuth client IDs/secrets (see docs/howto/setup-google-auth.md)
#    ... and generate a token-encryption key: openssl rand -base64 32

# 3. (Re)generate the data-access layer from SQL (needed only on schema/query changes)
make sqlc-generate

# 4. Run the API server: it applies pending database migrations, then listens on :3000 (routes
#    under /api)
make run

# 5. In a second terminal: install the UI dependencies, then run the UI dev server on :5173
make ui-install
make ui-dev
```

Check the server is up: <http://localhost:3000/api/health/live> should return `live`, and
<http://localhost:3000/api/health/ready> `{"status":"ready"}` once Postgres and Redis answer.

### Run the API and the UI together

Open the UI at <http://localhost:5173>. The Vite dev server proxies `/api` to the API on `:3000`
(`src/ui/vite.config.ts`), so the browser only ever talks to one origin: the session cookie works
and no CORS is involved. Sign in at <http://localhost:5173/api/auth/google/login>.

- The OAuth callbacks (`GOOGLE_REDIRECT_URL`, `GITHUB_REDIRECT_URL`) stay on `:3000`. The cookie the
  callback sets on `localhost:3000` is also sent to `localhost:5173`, because cookies are not
  separated by port.
- After login and after linking an account, the API redirects to `FRONTEND_URL`, which defaults to
  `http://localhost:5173`. The dev server refuses to start on another port, so the two stay in step.

### Serve the UI from the API

A release runs the UI and the API on one origin: the API binary embeds the UI build and serves it at
every path outside `/api`. To try that locally:

1. `make ui-embed` builds the UI and copies it to `src/api/webui/dist`, where `go:embed` picks it up.
2. Set `FRONTEND_URL=http://localhost:3000` in `src/api/.env`, then `make run`.
3. Open <http://localhost:3000>. The OAuth callbacks already point at `:3000`.

The copy is a snapshot of the UI at the time you ran it: use `make ui-dev` while changing the UI.
`make ui-embed-clean` removes it, and the API then serves only `/api` again, as it does in a fresh
clone. Go builds and tests never need a UI build.

### Try the API in the browser

Outside production (`ENV` is not `production`), the API serves Swagger UI at
<http://localhost:3000/api/docs>, built from the hand-written spec in
`src/api/openapi/openapi.yaml`.

1. Sign in at <http://localhost:3000/api/auth/google/login>. After Google, you are redirected to
   `FRONTEND_URL` (the UI); the session cookie is set even if the UI is not running.
2. Open <http://localhost:3000/api/docs> and use "Try it out": requests go to the same origin, so
   the browser sends the session cookie with them.

The OAuth routes (`/auth/google/*`, `/accounts/{provider}/login|callback`) redirect to Google or
GitHub, so open them in a browser tab rather than from Swagger UI.

## How it works

The server reads its configuration from environment variables, loading `src/api/.env` (via
godotenv) first when it exists; every setting is in `docs/configuration.md`. The main session store
is Redis; sessions are plain `Set-Cookie` based. Database access is generated by sqlc from
`schema` migrations + `database/queries.sql` into `src/api/dal/` — never edit generated files
by hand.

The API checks every setting at startup (`src/api/config`) and stops, naming each missing or
invalid one, before it serves anything. The database/Redis state is kept in Docker named volumes (see
`docker-compose.yml`): `make infra-down` keeps it, `docker compose down -v` deletes it. Credentials
come from environment variables or defaults, so `docker compose up -d` also works without a `.env`
file.

## Daily development

| Task                  | Command                            |
| --------------------- | ---------------------------------- |
| Start infra           | `make infra-up`                    |
| Stop infra            | `make infra-down`                  |
| Create `.env`         | `make env`                         |
| Run the API           | `make run`                         |
| Build the module      | `make build`                       |
| Apply migrations      | `make migrate-up`                  |
| Rollback migrations   | `make migrate-down`                |
| New migration         | `make migrate-new NAME=create_foo` |
| Regenerate DAL / sqlc | `make sqlc-generate`               |
| Format / vet          | `make fmt` / `make vet`            |
| Lint / vuln scan      | `make lint` / `make vuln`          |
| Lint the OpenAPI spec | `make openapi-lint`                |
| Every check CI runs   | `make ci`                          |
| Tidy dependencies     | `make tidy`                        |
| Install UI deps       | `make ui-install`                  |
| Run the UI (`:5173`)  | `make ui-dev`                      |
| Build the UI          | `make ui-build`                    |
| Embed the UI in API   | `make ui-embed`                    |
| UI format / lint      | `make ui-fmt` / `make ui-lint`     |
| UI checks CI runs     | `make ui-ci`                       |

`make ci` runs every check that CI runs (tidy, vet, golangci-lint with formatting, the OpenAPI
linter, govulncheck, build, race-enabled tests, and for the UI Prettier, ESLint, `npm audit` and the
build): run it before pushing, after `make ui-install` once. GitHub Actions runs the same checks on every PR
(`.github/workflows/ci.yml`, `security.yml`), and Dependabot proposes Go module, npm and action
updates weekly.

Editors: formatting is gofumpt, so enable it in gopls (`"formatting.gofumpt": true` and
`"formatting.local": "grepdocs/api"` in VS Code; `gofumpt = true` and `["local"] = "grepdocs/api"` in
Neovim), or saves will disagree with `make fmt`.

## Project layout

```
docker-compose.yml     # Postgres + Redis + pgAdmin (repo root)
deploy/                # Production compose file, Caddyfile and .env template (self-hosting guide)
.devcontainer/         # Dev container: image with pinned tools, compose overlay, post-create script
Makefile               # Wraps the common workflows
.github/               # CI workflows (ci.yml, security.yml) + Dependabot config
src/api/               # Backend API (Go module grepdocs/api)
  .golangci.yml        # golangci-lint linters and formatters
  main.go              # Entry point, routes mounted under /api
  openapi/             # Hand-written OpenAPI spec, served with Swagger UI at /api/docs
  .env.example         # Template of every env var (reference: docs/configuration.md)
  config/              # Reads and validates the configuration at startup
  database/            # SQL migrations (src/api/database/migrations) + queries.sql
  dal/                 # Generated by sqlc — do not edit by hand
  routers/             # HTTP routes: auth, users, external git accounts, repositories, docs
  session/             # Custom Redis-backed session management
  secrets/             # At-rest token encryption (AES-256-GCM)
  models/              # Domain models
src/ui/                # Web UI (React + TypeScript, Vite)
  vite.config.ts       # Dev server on :5173, proxies /api to the API
  src/api/             # apiFetch (API client, error envelope) + the shared TanStack Query client
  src/pages/           # One component per route
  src/router.tsx       # Route table (React Router)
docs/                  # Requirements, user stories, how-to guides
```

## Documentation

- `AGENTS.md` — development conventions and commands for tooling/agents
- `docs/requirements.md`, `docs/user-stories.md` — product spec
- `docs/configuration.md` — every environment variable the API reads
- `docs/howto/self-hosting.md` — running GrepDocs on your own server with Docker Compose and HTTPS
- `docs/howto/setup-google-auth.md` — Google OAuth setup
- `docs/howto/setup-github-app.md` — GitHub App registration, credentials, and installation
- `docs/howto/database-migrations.md` — migrations: writing them, how the API applies them at
  startup, the `migrate` command, and fixing a dirty database
- `docs/howto/use-sqlc.md` — sqlc schema/query generation
- `docs/howto/remote-dev-container.md` — dev container on a remote machine over SSH
- `docs/howto/release.md` — cutting a release: the release PR, versions, and the published image

## Attribution & Credits

GrepDocs is open-source software released under the MIT License.

You are free to use, modify, and distribute this project, including for commercial purposes.
If you use GrepDocs or significant portions of its code in your own projects, attribution is appreciated.

**Suggested attribution:**

- Mention **GrepDocs** as the original project
- Link back to this repository

Example:

> "This project uses code from GrepDocs (https://github.com/aleche28/grepdocs)"

Attribution is not legally required beyond the MIT License terms, but it helps support and acknowledge the work behind the project.