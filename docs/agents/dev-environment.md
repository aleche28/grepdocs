# Dev environment

Moved from `AGENTS.md`. Read it when touching the dev container, the Makefile, or local infra.

Makefile caveats:

- `make fmt` rewrites files; `make fmt-check` and `make tidy-check` only print a diff and fail.
- The `ui-*` targets need `node_modules`, and so does `make ci` (it runs `ui-ci`): run
  `make ui-install` once, and again after `package-lock.json` changes. Only CI installs on its own.
- `make image` builds the release image (`IMAGE`, default `grepdocs:dev`) and needs Docker: run it
  on the host or in the Docker variant of the dev container; in the default one it stops with that
  message. `make ci` does not build the image; `image.yml` does in CI.
- `make run` applies pending migrations before it serves (unless `MIGRATE_ON_STARTUP=false`), so
  `make migrate-up` is optional. After `make migrate-down`, the next `make run` re-applies them.
- `make migrate-*` parses `DATABASE_URL` out of `src/api/.env` with `sed` and requires the
  `postgres://` URL form (the golang-migrate CLI cannot read pgx keyword/value strings; the API
  can). Override on the command line with `make migrate-up DATABASE_URL=...`.

Prerequisites beyond Go and Docker: `golang-migrate` (for `make migrate-*` only), `sqlc`, and `golangci-lint` on `PATH` (see
README), and Node.js at the version in `src/ui/.nvmrc` for the UI. govulncheck needs no install: it is a `tool` directive in `go.mod`, run with `go tool`.
The dev container (`.devcontainer/`) has all of them, at the versions pinned in its `Dockerfile`.

Dev container rules worth preserving:

- It layers `.devcontainer/docker-compose.yml` on the root `docker-compose.yml`, whose fixed
  `name: grepdocs` makes the container and `make infra-up` share containers and volumes. Do not add
  `container_name` back: fixed names break that sharing.
- Inside it, `DATABASE_URL` and `REDIS_ADDR` are set by compose to the service names (`postgres`,
  `redis`). This relies on `godotenv.Load` not overriding set variables and on the Makefile's
  `DATABASE_URL ?=`; switching to `godotenv.Overload` would break it.
- Ports 3000 and 5173 use `requireLocalPort`: the OAuth redirect URLs and `FRONTEND_URL` name them.
- Vite binds `127.0.0.1` (`vite.config.ts`), not the default `localhost`: Node resolves that to
  `::1`, and the forwarded port connects over IPv4, so the UI hangs. Servers in the container must
  listen on IPv4 loopback or on all addresses (the API listens on `:3000`).
- `devcontainer-lock.json` pins the features by digest; Dependabot updates it with the features.
- Claude Code is installed by `post-create.sh` and keeps its state in the `claude-config` volume
  through `CLAUDE_CONFIG_DIR`; the Dockerfile creates `/home/vscode/.claude` so the volume starts
  owned by `vscode`, like the Go cache volumes. The `anthropic.claude-code` extension shares that
  directory, so its login survives a rebuild too. Keep the native installer rather than the
  `claude-code` dev container feature: the feature needs npm at build time, when the image has
  only nvm, and would install a second, outdated Node (details in `post-create.sh`).
- `gh`'s login lives in the `gh-config` volume (`~/.config/gh`), so it survives a rebuild; the
  Dockerfile creates that directory and chowns all of `~/.config` to `vscode` for the same reason as
  above. With no keyring in the container, the token sits in plain text in `hosts.yml`, readable by
  agents, and now outlives the container until `gh auth logout` or the volume is removed: the docs
  recommend a fine-grained token scoped to the repositories, not the broad OAuth login.
- The default container has no Docker CLI or socket and is not privileged, on purpose: agents run
  in it with auto-approved tool calls, and either would give them root on the host. Never mount the
  host's `/var/run/docker.sock` or add `docker-outside-of-docker`.
- `.devcontainer/docker/devcontainer.json` is the opt-in variant with the `docker-in-docker`
  feature, for building and testing images (Phase 5). It is **privileged** (the feature sets it),
  and `vscode` has passwordless sudo, so anything in it is effectively root on the host: its own
  daemon keeps it off the host's socket, nothing more. Use it only for that work and switch back.
  It must match `.devcontainer/devcontainer.json` except for `name` and that feature; each config
  has its own `devcontainer-lock.json`. It uses Docker CE (`"moby": false`: Moby has no trixie
  packages), with Docker and Compose pinned in the feature options and bumped by hand; buildx
  cannot be pinned.
- Both configs share the compose project, so switching between them recreates the `dev` container.
  The variant's daemon keeps its data in two volumes per config ID, `dind-var-lib-docker-*` and
  `dind-var-lib-containerd-*`, that pile up across rebuilds. Remove the unused ones from the host
  with `docker volume ls -q --filter dangling=true --filter name=dind-var-lib- | xargs -r docker volume rm`.
- `make infra-*` refuses to run when `GREPDOCS_DEV_CONTAINER` is set (by
  `.devcontainer/docker-compose.yml`): in the Docker variant it would start a second, empty
  Postgres/Redis/pgAdmin on the container's `localhost`, while the app uses the compose services.
  Run it on the host.
Health check: <http://localhost:3000/api/health/live> returns `live`; `/api/health/ready` also
pings Postgres and Redis.

Interactive API docs (Swagger UI) are at <http://localhost:3000/api/docs>, mounted only when `ENV`
is not `production`. Sign in first at <http://localhost:3000/api/auth/google/login>: requests from
the page carry the browser's session cookie, so no cookie copying is needed.

Infra (`make infra-up`) starts Postgres on `5432`, Redis on `6379`, pgAdmin on `8080`. The server
needs both Postgres and Redis, and exits at startup if `DATABASE_URL` is unset. Their data lives in
named volumes (`grepdocs_pgdata`, `grepdocs_cache`): `make infra-down` keeps it, `docker compose
down -v` deletes it. Postgres 18+ images mount the volume at `/var/lib/postgresql`, not `.../data`.
