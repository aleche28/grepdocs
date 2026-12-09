# Backend architecture

Moved from `AGENTS.md`. Read it before changing the request pipeline, sessions, the DAL, token
encryption, or response envelopes.

## Request pipeline

`main.go` wires everything; there is no DI container. The only service is `credentials.Service`
(see `docs/agents/git-providers.md`), built once in `main.go` and injected into the routers that call providers.

Startup and commands: `main` hands the arguments to `run` (`cli.go`). With none it calls `serve`,
which applies pending migrations (`database.Migrate`, unless `MIGRATE_ON_STARTUP=false`) before
building anything else, then serves until a shutdown signal or a server error. `migrate`,
`migrate version` and `migrate force <v>` check their arguments before reading the environment, and
read only `DATABASE_URL` (`config.LoadDatabase`); a usage error exits with 2. `healthcheck` reads
no configuration: it calls `GET /api/health/ready` on `127.0.0.1` at `serverPort` and exits 1 with
the reason (the dependencies a 503 names, or why the server did not answer) unless it gets a 200.
It is the image's `HEALTHCHECK`, since distroless has no shell or curl. The migrations are
embedded with `go:embed` in `database/database.go`, so a new file ships with the next build.

Configuration is read in one place: `main.go` loads `.env` when there is one, then calls
`config.Load(os.Getenv)` (or `config.LoadDatabase` for the `migrate` commands), which validates
every setting and reports all invalid ones at once, naming the variable but never its value. No
other package reads the environment: a router that needs a setting (for example `FRONTEND_URL`)
takes it as a constructor argument. A new setting goes in `config.Config`, `config/config_test.go`,
`src/api/.env.example` and `docs/configuration.md` in the same change (and `deploy/.env.example`
if operators are expected to set it).

```
http.Server (explicit timeouts, graceful shutdown on SIGINT/SIGTERM)
  └─ chi router (newRouter)  RequestID / ClientIP / Logger / Recoverer; unknown paths → JSON 404
      ├─ /api                CORS (FRONTEND_URL only; answers preflights) / CrossOrigin (CSRF: 403 cross_origin)
      │   ├─ /health         routers.HealthRoutes — GET /live, GET /ready (public; no session: probes send no cookie)
      │   └─ sm.Handle       session middleware, in a chi Group — loads/creates session, writes cookie, saves on the way out
      │       │              RateLimit "api" (RATE_LIMIT_API, per user or per IP before sign-in)
      │       ├─ /auth          routers.AuthRoutes             (public: Google OAuth login/callback, logout; RateLimit "auth", per IP)
      │       ├─ /users         routers.UserRoutes             (RequireAuth)
      │       ├─ /providers     routers.ProvidersRoutes        (RequireAuth)
      │       ├─ /accounts      routers.ExternalAccountsRoutes (RequireAuth)
      │       ├─ /repositories  routers.RepositoriesRoutes     (RequireAuth)
      │       └─ /docs          routers.DocsRoutes             (public; not mounted in production)
      └─ /*                  webui — the embedded UI build, only when the binary has one; no session
```

`middleware.ClientIP(cfg.TrustedProxies)` replaces `r.RemoteAddr` with the client's IP address,
without a port, before `Logger` logs it and the rate limits key on it: the connection's address, or the right-most
`X-Forwarded-For` address that is not a trusted proxy when the connection comes from one
(`TRUSTED_PROXIES`). Read the client IP from `r.RemoteAddr`, never from the header, and never use
chi's `middleware.RealIP`: it trusts the header from anyone.

`CORS` and `CrossOrigin` (`middleware/cors.go`) wrap all of `/api`, before routing (chi would
answer a preflight `405`) and before the sessions (a refused request writes no session). The UI is
same-origin in every supported setup (embedded, or behind the Vite proxy), so CORS headers only
matter when the UI is served from its own origin; `CrossOrigin` is `http.CrossOriginProtection`
trusting `FRONTEND_URL`, and is what stops another site (a sibling subdomain included, which
`SameSite=Lax` lets the cookie through from) from sending state-changing requests. Its refusal is
`cross_origin`, not `forbidden`: the UI reads `forbidden` as a linked account to re-link.

`RateLimit` (`middleware/ratelimit.go`) counts requests in fixed one-minute windows in Redis
(`RedisCounter`, one Lua script per request, sharing the session store's `*redis.Client`), keyed by
scope and by `UserOrIPKey` or `IPKey`; IPv6 clients are keyed by their `/64`. Over the limit it
answers `429 too_many_requests` with `Retry-After`; `rate_limited` stays the git provider's limit,
which the UI explains as such. A Redis error lets the request through (logged). `newRouter`
applies the API limit right after the sessions, because `UserOrIPKey` reads the session; a route
group that needs a limit of its own mounts with `r.With(limit)`, as `/auth` does in `main.go`.

The UI build is embedded with `go:embed` from `src/api/webui/dist`, which `make ui-embed` fills from
`src/ui/dist` (an embed pattern cannot leave the module). Only a committed `.gitkeep` is there
otherwise, so Go builds and tests never need Node; the binary then serves the API only. `webui`
serves hashed `assets/` as immutable, every other file and `index.html` with `no-cache`, and
`index.html` for any other path so the UI's router handles it — except a missing `assets/` file,
which is a 404 rather than HTML a browser would try to run as a script.

Each `routers.*Routes(...)` constructor builds a handler struct holding `*pgxpool.Pool` and
`*session.SessionManager`, then returns a `chi.Router` (`DocsRoutes` has no dependencies). Handlers
are receiver methods; they open a `dal.New(h.dbPool)` query set per request and always pass
`r.Context()` to DB and outbound calls.

## Sessions (`src/api/session`, `src/api/models/session.go`)

Hand-rolled, deliberately — do not swap in `scs` or another library unilaterally (there is a TODO in
`main.go` about it, but it is a decision, not a chore).

- `SessionManager.Handle` wraps every request: reads the cookie, loads from the store, attaches the
  `*models.Session` to the request context under a private key, and saves it after the handler runs.
- `sessionResponseWriter` exists so the `Set-Cookie` header is always written *before* any status
  code or body, regardless of what the handler does.
- `RedisSessionStore` is the only store; it relies on Redis TTL, so `NeedsGC()` returns false and the
  GC goroutine never starts. Idle (1h) and absolute (12h) expirations are enforced both in the
  manager (`isValid`) and via the Redis TTL.
- Session helpers live on the model: `SetUserID` also flips `Authenticated`; `GetOAuthStateToken`
  and `GetUIRedirectPage` are **single-use reads** that delete the key as a side effect.
- `middleware.RequireAuth(sm)` rejects unauthenticated requests and stashes the user ID in the
  request context; handlers read it with `middleware.CurrentUserID(r)`, never from the session.

## Data access (`src/api/dal`) — generated, never hand-edited

Two steps, in this order:

1. Write a migration in `src/api/database/migrations/` as `NNNNNN_name.up.sql` + `.down.sql`.
   Never edit an existing migration — add a new one (see `000003`, which fixes `000002`).
   `sqlc.yaml` uses the migrations folder as its schema source, so the migration *is* the schema.
2. Add or change a query in `src/api/database/queries.sql` (`-- name: Foo :one|:many|:exec`), then
   run `make sqlc-generate`. Schema and query changes are invisible to Go code until you do.

`.agents/skills/migration-generator/SKILL.md` documents a naming/scaffolding convention for new
migration files (sequence numbering, column/type syntax, automatic indexes and down-migrations).
Most agents will not auto-load it — read it directly when generating a migration, and follow its
rules: never modify existing migrations, and never run migrations or `sqlc generate` on the user's
behalf, which includes starting the API (it migrates at startup); write the files and tell them the
commands. A migration file never contains `BEGIN`/`COMMIT`: each file already runs in one
transaction, which is what makes a failed migration leave no change behind
(`docs/howto/database-migrations.md`).

sqlc overrides map `timestamptz` to `time.Time` / `*time.Time` rather than `pgtype` wrappers.

## Token encryption (`src/api/secrets`)

Provider `access_token`/`refresh_token` are encrypted at rest with app-level AES-256-GCM; the DB
only ever sees base64 ciphertext prefixed `v1:`. The `secrets.Cipher` interface is the seam — a
KMS-envelope implementation can replace `AESGCMCipher` without touching call sites. `config.Load`
reads `TOKEN_ENCRYPTION_KEY` (base64, 32 bytes), validates it at startup, and the API **fatals** if it is
missing, malformed, or the wrong length.

Rules:

- Never commit a key. Generate with `openssl rand -base64 32` and keep it in `.env`; the key must
  stay stable or every stored token becomes unreadable.
- Encrypt before every write to `external_git_accounts` and decrypt after every read. Writes happen
  in `providerCallback` (link/re-link) and `credentials.Service` (refresh); reads go through
  `credentials.Service`, the only decrypt site. `secrets` is not wired into the DAL automatically,
  so new write paths must not forget this, and new read paths should get tokens from `credentials`
  instead of decrypting themselves.
- Keep the `v1:` prefix on ciphertext; it is what makes format/key rotation possible.
- Unit tests live in `secrets/aesgcm_test.go` (round-trip, tamper, wrong key, malformed input).

## HTTP responses (`src/api/httpx`)

Every response goes through `httpx`. Never use `http.Error` or hand-rolled JSON encoding.

- `WriteJSON(w, status, data)`
- `WriteError(w, status, code, message)` — emits `{"error":{"code","message"}}`, where `code` is one
  of the stable `httpx.Code*` constants and is the machine-readable discriminator. The UI mirrors
  them by hand in `ApiErrorCode` (`src/ui/src/api/client.ts`): add a code to both in one change.
- `WriteErrorWithDetails(w, status, code, message, details)` — same envelope plus an optional
  `details` object, omitted when `details` is empty. `WriteError` calls it with `nil`.
- `WriteInternalError(w, err)` — logs the real error server-side and returns a generic `internal`
  envelope. Internal error strings must never reach the client.

Handlers build response DTOs explicitly (mostly inline `map[string]any`; `providerDTO` is a typed
struct). Token fields from
`external_git_accounts` must be stripped at the DTO layer — see `listExternalAccounts`.

## What the Go tests cover

Unit tests cover sessions, auth
middleware, providers, credentials, response envelopes, the session model, and the `syncqueue`
worker pool (on `testing/synctest`, so its timeouts run on a fake clock). `routers` tests cover
only code that needs no database (`writeProviderError`, `installDetails`, ID parsing, `isValidRedirectPath`, the docs routes,
`GET /providers`, the linking redirect helpers, and the linking-flow paths that end before a DB call); other handlers and
`reposync` stay untested because they hold a concrete `*pgxpool.Pool`, so there is no DB seam yet.

`database` (migrations at startup and the `migrate` command) has unit tests on a fake
`migrateRunner`, and tests against a real Postgres in `database/postgres_test.go`: an empty
database, every earlier version, instances migrating at once, dirty then `force`, a newer schema,
and a failing migration rolling back as a whole. Those need `TEST_DATABASE_URL`, a `postgres://`
URL of a role that may create databases; each test creates and drops its own `grepdocs_test_*`
database. Unset, they are skipped locally and fail in CI. From the dev container, the local infra
is at host `postgres`:

```sh
TEST_DATABASE_URL='postgres://grepdocs:password@postgres:5432/postgres?sslmode=disable' make test
```

On the host, use `localhost` instead of `postgres`.

`middleware`'s CORS, cross-origin and rate limit tests run on a fake counter; `RedisCounter`'s
tests (`middleware/ratelimit_test.go`) need a Redis at `TEST_REDIS_ADDR` (`host:port`), and are
skipped without it locally and fail without it in CI, like the Postgres ones. Each uses keys of its
own under `ratelimit:test:` and deletes them, so the local Redis is fine:

```sh
TEST_REDIS_ADDR=redis:6379 make test
```
