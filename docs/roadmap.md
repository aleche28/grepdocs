# GrepDocs Roadmap

Phased, not dated — each phase is a scope milestone, not a calendar commitment. Phases are
intended to run roughly in order but security/architecture work is interleaved into the phase
that needs or exposes it, rather than pushed into a separate "hardening" track. Source material:
`docs/api.md` (target API shape), GitHub issues labeled `tech-debt` (open review findings),
`docs/requirements.md` / `docs/user-stories.md` (product spec).

Each phase is a GitHub milestone named like its heading (e.g. "Phase 3 — Sync engine"), and its
tasks are issues in that milestone (tracked on the "GrepDocs Roadmap" project). Two cross-cutting
tracks, "Observability" and "Multi-instance", are milestones of their own, named without a number
so the phases keep theirs. Work that belongs to no phase or track has no milestone.

Order: the API and the sync engine come first, then a thin read-only UI (Phase 4) so the product
is usable as early as possible, then a self-hosted release (Phase 5) so others can run it. Every
phase after that ships its API and its UI together. The read-only UI does not wait for
tracked-file selection because sync already copies every Markdown file of the tracked branch; file
selection narrows that set later.

Distribution: GrepDocs is MIT-licensed and ships first as a release that people run and configure
themselves. A hosted cloud instance comes later (see "Explicitly deferred"). It runs the same
image as self-hosters do, and anything that differs between the two is a configuration setting,
never a separate build.

## Baseline (today)

Implemented: Google OAuth login, session management (Redis-backed), GitHub account linking
through a GitHub App (several accounts per provider per user; tokens encrypted at rest, refreshed
automatically, and revoked on unlink/re-link), GitHub repository discovery for a linked account,
repository tracking (CRUD + branch listing), on-demand repository sync of Markdown files into
stored documents, self-service user endpoints. No automatic sync, document API, tracked-file
selection, search, groups, commit-back, or UI yet. Unit tests cover sessions, auth middleware,
providers, credentials, response envelopes, the session model, the sync worker pool, the sync
error mapping, and DB-free router helpers. CI runs on every PR and push to `main`: tidy, vet,
build and race-enabled tests, golangci-lint (with formatting), and govulncheck (also weekly);
Dependabot proposes Go module and action updates.

## Phase 1 — Foundation

Goal: remove the one-account-per-provider ceiling and put a real provider abstraction under it,
since both the multi-account work and any future non-GitHub provider need the same seam. Token
encryption rides along because multi-account multiplies the number of tokens at rest.

Status: **done** — migration `000004`
moves the unique key to `(user_id, provider, provider_user_id)` and adds `label`;
`UpsertExternalGitAccount` makes relinking idempotent; account-scoped reads take `?account_id=`;
GitHub access now sits behind the `providers` package (`Provider` interface + `Registry`), with
provider failures normalized to `ErrInvalidToken`/`ErrRateLimited` and mapped to `403`/`429`;
provider tokens are encrypted at rest with AES-256-GCM behind the `secrets.Cipher` interface.
The session/`RequireAuth`/provider unit tests landed; the rest of the seed tests (#94: the OAuth
callback integration test, which needs a DB seam) and CI moved to "Ongoing, not phase-bound"; CI has
since landed.

- **Schema**: `external_git_accounts` currently enforces `UNIQUE(user_id, provider)`
  (`database/migrations/000002_create_external_git_accounts_table.up.sql:12`). New migration
  changes this to `UNIQUE(user_id, provider, provider_user_id)`. Add a user-editable label/alias
  column (e.g. `label`) so a person can tell "personal" and "work" GitHub accounts apart once a
  UI exists.
- **Linking flow**: `GetExternalGitAccountByUserIDAndProvider` (`database/queries.sql:37`) and the
  callback's upsert-by-`(user_id, provider)` logic assume a single account per provider. Rework to
  key on `(user_id, provider, provider_user_id)` so re-running `/accounts/{provider}/login` adds a
  new account instead of overwriting the existing one when the OAuth identity differs.
- **API surface**: `GET /accounts` returns the full list (already list-shaped per `docs/api.md`);
  `GET /accounts/{provider}/repositories` and `POST /repositories` already take/accept an
  `account_id` — confirm every account-scoped read is disambiguated by account, not provider.
  `DELETE /accounts/{id}` enforces ownership and cascades cleanup.
- **Provider abstraction**: extract a `providers` interface (exchange code, list
  repositories, refresh token) out of the inline GitHub calls in
  `routers/external_git_accounts.go`. Multi-account and a future Bitbucket/GitLab provider both
  need this seam — build it once here rather than duplicating inline GitHub-shaped code per
  provider later. **Done** — `providers` package with a `Registry`; GitHub lives behind it. Token
  refresh is modeled as an optional `Refresher` capability rather than a method on every provider,
  since GitHub OAuth App tokens don't refresh (this changes with the Phase 2 GitHub App migration).
  GitHub implements it since that migration (Phase 2).
- **Token encryption**: `access_token`/`refresh_token` are plaintext today. Add
  at-rest encryption (app-level AEAD or KMS envelope) before the number of stored tokens grows
  with multi-account. **Done** — app-level AES-256-GCM in the `secrets` package, keyed by a
  base64 `TOKEN_ENCRYPTION_KEY` validated at startup; ciphertext is versioned (`v1:`) and
  base64-encoded for safe storage in the existing `TEXT` columns. KMS envelope remains a future
  swap behind `secrets.Cipher`.
- **Tests (started here not deferred; #94, #100)**: first unit tests for session
  lifecycle and `RequireAuth` are in (`session/manager_test.go`, `middleware/middleware_test.go`), alongside
  provider HTTP/pagination tests against `httptest` (`providers/github_test.go`) and response
  envelope tests (`httpx`). The OAuth callback integration test with a fake provider is still open —
  it needs a DB seam (handlers hold a concrete `*pgxpool.Pool`) or a test Postgres. CI is **Done**
  (see "Ongoing, not phase-bound").

## Phase 2 — Repository tracking

Status: **done** — the
`repositories` table (migration `000005`) backs `POST/GET/PATCH/DELETE /api/repositories` and
`GET /repositories/{id}/branches`; GitHub accounts link through a GitHub App with expiring tokens
that `credentials.Service` refreshes and revokes. The sync engine, planned here at first, is now
Phase 3. Known gaps carried forward: handler and locked-refresh tests need a DB seam (#94, #100,
ongoing); a re-link racing a refresh can leave the rotated token unrevoked (accepted as rare);
`GET /api/accounts` did not flag accounts that need re-linking (done in Phase 4).

- `POST/GET/PATCH/DELETE /api/repositories`, `GET /repositories/{id}/branches`. **Done.**
- Track a repo from a linked account **or** by public `owner`/`name` (no account needed for public
  GitHub repos, per `docs/api.md`). **Done.**
- **GitHub App migration + token refresh — before the sync engine.** **Done** — see
  the per-item notes below. Replace the GitHub OAuth App with a GitHub App using expiring user
  tokens (8h access, 6-month single-use refresh token), so stored tokens stop being non-expiring,
  full-`repo`-scope credentials. The sync engine design depends on this (who owns the token, that
  it expires mid-job, that refresh rotates it), so it lands first:
  - Register a GitHub App (token expiration on; *Contents: read & write*, *Metadata: read*;
    authorization requested during installation so link + install is one flow; webhooks off for
    now). Add `docs/howto/setup-github-app.md` and a `GITHUB_APP_SLUG` for the install link.
    **Done** — the OAuth App scopes and `AccessTypeOffline` were dropped from the provider.
  - Store the provider's real `token_expires_at` (NULL when none) instead of the synthetic
    1-year expiry in `providerCallback`. Any max-age/re-consent policy, if wanted, is explicit and
    separate from the provider expiry. **Done.**
  - Move token resolution out of the HTTP handlers (`repoAccessToken` and the inline check in
    `external_git_accounts.go`) into a transport-agnostic function returning typed errors, so the
    sync engine can reuse it. **Done** — `credentials.Service` (`ResolveAccount`, `ForAccount`,
    `ForRepository`).
  - GitHub implements `providers.Refresher`. Refresh on (near-)expiry and persist via
    `UpdateExternalGitAccountTokens` (currently generated but never called; check its
    `COALESCE` refresh-token param isn't a non-nullable `string`). Serialize refreshes per
    account (`SELECT … FOR UPDATE`) — refresh tokens are single-use, so concurrent refreshes
    lock the account out. A failed refresh means "needs re-link". **Done** — only a rejected
    refresh token means re-link (and clears the stored tokens); other failures are `500`s.
  - Surface "app not installed" distinctly from "not found" (empty repo list, private-repo `404`)
    so the UI can link to the install page. **Done differently** — `ListRepositories` keeps
    `/user/repos` (a GitHub App user token already lists only installed repositories) and checks
    `/user/installations` only when the list is empty: no installation is `403 app_not_installed`
    with `details.install_url`; a token-backed private-repo `404` carries the same link.
  - Revoke tokens at GitHub (`DELETE /applications/{client_id}/token`) on unlink and when a
    re-link replaces a stored token. **Done** — best-effort, after the database change; revoking
    a live access token also revokes its refresh token, and an expired one is first refreshed so
    its refresh token cannot survive.
  - Existing OAuth-App-linked accounts must re-link (different client id). **Done** — documented in
    `docs/howto/setup-github-app.md`.

## Phase 3 — Sync engine

Goal: copy the Markdown files of each tracked branch into the database, on demand, with a status
the user can see. Everything after this phase reads documents from the database, not from the
provider.

Status: **done** — `POST /repositories/{id}/sync` queues a background sync (`syncqueue` +
`reposync`) that stores the tracked branch's Markdown files in `documents` (migration `000007`).
The state machine is in `docs/sync-engine.md`. Known gaps carried forward: `reposync` tests need a
DB seam (#100); a sync can stay `running` until restart (#98, replaced by #198 in
"Multi-instance"); public repositories tracked without
an account sync anonymously and can hit the unauthenticated rate limit (#99).

- `documents` table, GitHub branch/tree/blob methods, and the `reposync` job. **Done** — no clone:
  the sync reads the branch, the recursive tree, and changed blobs through the provider API, and
  stores `*.md` files in `documents`, diffed by blob SHA and committed in one transaction. It
  records `synced_commit`/`last_sync_at`/`sync_status`, and a stable `sync_error` code on failure
  (see `docs/api.md` → Sync status and errors). The failure and finalize writes are scoped to
  their run by `sync_started_at`.
- Bounded worker pool for sync jobs, started in `main.go` and drained on graceful shutdown.
  **Done** — `syncqueue`.
- `POST /repositories/{id}/sync`: mark the repository `queued` and enqueue a job; the client polls
  `GET /repositories/{id}`. **Done** — the database stays the source of truth; a full queue is
  `503` with `Retry-After`.
- `sync_error` on the repository DTO. **Done.**
- Recovery after a restart: the queue lives in memory, so queued jobs are lost on shutdown and
  repositories can stay `queued`/`running`. Re-enqueue or reset them at startup. **Done** — they
  are re-enqueued at startup (single server only).
- Tests that need no database: worker pool, error-code mapping. **Done.**
- Not in this phase: automatic sync (`auto_sync` on app open, GitHub push webhooks) — see
  "Explicitly deferred".

## Phase 4 — Read-only MVP

Goal: the first usable product. A user signs in, links GitHub, tracks repositories, syncs them, and
browses and reads their documentation in a browser. This is the first point a real browser origin
exists.

Status: **done** — `GET /documents`, `GET /documents/{id}` and `/raw` are implemented,
`GET /accounts` flags accounts that need re-linking (`needs_relink`), and `POST /auth/logout` ends
the session. `src/ui` is a Vite + React + TypeScript app with routing (placeholder pages), an API
client that reads the error envelope, a shared TanStack Query client, and its own CI job; locally it runs
beside the API through the Vite dev-server proxy. Signing in with Google returns the user to the
page they wanted (`?redirect=` on `/auth/google/login`), an auth guard protects every signed-in
page, and logout clears the client cache. Every signed-in page sits in an app shell (navigation,
current user, sign out), and pages show API errors through one shared component. The linked
accounts page is done: it lists accounts by provider with their GitHub login, links, re-links and
unlinks them, offers the GitHub App install link, and reports every linking outcome the API
redirects with; the UI has Vitest tests with MSW. The track page lists a linked account's
repositories with a client-side filter and tracks one on its default branch, or a public repository
by `owner/name`. The repositories page lists tracked repositories with their sync status and a
readable message for every `sync_error`, starts a sync and polls until it ends, changes the
branch and `auto_sync`, untracks, and syncs the `auto_sync` repositories once per page load. A
repository's page shows its documents as a tree beside the selected one, says why there are none
from the sync status, and refetches them when a sync succeeds. The selected document shows
beside the tree, rendered as GitHub Flavored Markdown (sanitized, in the browser) or as its source,
with its branch, synced commit and a link to the file on GitHub; relative links between synced
documents stay in the app. CORS + rate limiting (#64) and sending Google sign-in failures back to
the UI (#119; the GitHub linking half is done) moved to Phase 5: they gate other people using
GrepDocs, not reading documentation.

- **Document API (read only)**: `GET /documents` (metadata, filter by `repo_id`) and
  `GET /documents/{id}` + `/raw`, with the repository and branch the document comes from. No
  draft fields yet. **Done.**
- `GET /api/accounts` flags accounts that need re-linking, so the UI can offer a "Re-link" action.
  **Done** — `needs_relink`, computed from the stored tokens by `credentials.Service.NeedsReauth`
  with the same rules as `ForAccount`. It cannot see a token revoked at the provider while still
  valid, so the UI should also offer re-linking on the `403` such a token causes.
- **Linked accounts page**: the API and the UI page (`docs/prd/067-linked-accounts.md`).
  **Done** — API: `provider_login` (migration `000008`, written on
  every link and re-link, no backfill); `GET /providers` with each provider's `install_url`;
  `GET /accounts/{provider}/login?account_id=N` re-links that account, with GitHub's account picker
  and a login hint, and the callback stores nothing (and revokes the new token) when another
  identity comes back; every callback outcome and login failure is a `307` to
  `/settings/accounts?result=…|error=…`, which also covers the GitHub half of #119. UI:
  `/settings/accounts` with link, re-link (also offered on `needs_relink`), unlink behind a
  confirmation that names the repositories it affects, the install link, and a banner for each
  linking outcome; plus the UI test setup (Vitest, Testing Library, MSW).
- **CORS + rate limiting (#64)**: moved to Phase 5, since it is mandatory before anyone else uses
  the UI.
- **Logout that ends the session**: `POST /auth/logout` deletes the session from Redis and sends
  only the clearing cookie; a request-scoped `Destroyed` flag stops `Handle` from saving the
  session again or re-sending its cookie. **Done.**
- **UI (`src/ui`, React)**: Google login with an auth guard and logout (**done**); app shell
  (**done**); linked accounts (**done**, see above); track a repository (**done** —
  `docs/prd/068-track-repository.md`: pick an account, filter its repositories client-side, mark
  the ones already tracked, track on the default branch, or a public repository by `owner/name`;
  choosing the branch moved to the repositories page); repositories page (**done** —
  `docs/prd/069-repositories-page.md`: sync status and `sync_error` messages with their action,
  trigger and polling, branch and `auto_sync` changes, untrack, and auto-sync on opening, run by
  the UI; API follow-ups #142–#145); document tree (**done** — `docs/prd/070-document-tree.md`:
  built from `GET /documents`, directories first in natural order, the selected document's
  directories open, an empty state per sync status, refetched when a sync succeeds); document
  viewer (**done** — `docs/prd/071-document-viewer.md`: rendered client-side with react-markdown
  and GitHub's sanitizing allow-list, or raw with `?view=raw`; path, branch, synced commit and a
  GitHub link; relative links to synced documents open in the viewer, other relative links and
  images point at GitHub at the synced commit); visual design pass (**done**: design tokens with
  light and dark themes, base controls, self-hosted fonts and icons, the app shell, a docs-site
  layout for the repository and document pages, restyled management pages with status pills and
  row menus, a real login page, and consistent empty and loading states on every page). The
  project itself is **done** (routing, API client, query client, lint/format, CI), and so is every
  screen of this phase.
- A documented way to run the API and the UI together locally (dev-server proxy, so the session
  cookie stays same-origin). **Done** — `make run` + `make ui-dev`, README "Run the API and the UI
  together".
- Not in this phase: deployment (Phase 5), a server-side `GET /documents/{id}/rendered`, filters
  and pagination on `GET /accounts/{provider}/repositories`.

## Phase 5 — Self-hosted release

Goal: the first release, `v0.1.0`, that someone other than the developer can run and configure on
their own server: a versioned container image, a `docker-compose.yml` with Postgres and Redis, a
configuration reference, and upgrade notes. Each operator registers their own Google OAuth client
and GitHub App (`docs/howto/`). The same image later runs the hosted cloud instance.

Status: **configuration + UI served from the API binary + image + migrations at startup + sign-in
failures sent to the UI + health probes + sign-in restriction + trusted proxy + CORS and rate
limiting + image built, scanned and published in CI done** —
every setting is read and validated at startup and documented in `docs/configuration.md`; the API
embeds the UI build and serves it at every path outside `/api`; the root `Dockerfile` builds both
into one distroless image; the binary applies its embedded migrations when it starts, and has a
`migrate` command for running them as a separate step; a failed Google sign-in lands on the UI's
login page with a message instead of a JSON error; liveness and readiness probes under
`/api/health`, and a `healthcheck` command that the image's `HEALTHCHECK` runs; `ALLOWED_EMAIL_DOMAINS`
and `ALLOWED_EMAILS` restrict who can sign in; the client IP is read from `X-Forwarded-For` only
behind a trusted proxy (`TRUSTED_PROXIES`); only `FRONTEND_URL` may call the API from another
origin, other sites' state-changing requests are refused, and every `/api` request is rate
limited (`RATE_LIMIT_AUTH`, `RATE_LIMIT_API`); every PR builds, scans and starts the image, and
every push to `main` publishes it to GHCR for amd64 and arm64, signed and with an SBOM (`make image`
builds it locally). Still open in this phase: the release workflow (#168) and the self-hosting
guide (#169).

- **Carried over from Phase 4**: CORS + rate limiting and Google sign-in failures sent back to the
  UI. CORS + rate limiting is **done** — CORS headers go only to `FRONTEND_URL`, with credentials,
  and its preflights are answered before routing; `http.CrossOriginProtection` trusting
  `FRONTEND_URL` refuses a browser's `POST`/`PATCH`/`DELETE` from any other origin
  (`403 cross_origin`). Requests are counted in Redis in fixed one-minute windows: every `/api`
  request per signed-in user, or per client IP without a session (`RATE_LIMIT_API`, default 300),
  and `/api/auth` also per IP (`RATE_LIMIT_AUTH`, default 30), IPv6 by `/64`; over a limit,
  `429 too_many_requests` with `Retry-After`. A Redis error lets requests through. Sign-in
  failures are **done** — every failure of the
  Google callback (and of starting the flow) redirects to `FRONTEND_URL/login?error=<code>`
  (`access_denied`, `invalid_state`, `login_failed`, `server_error`), keeping the page the user set
  out for as `redirect`; the login page explains the code in a `Banner`. The callback now
  regenerates the session ID before storing the user in it.
- **One image**: a multi-stage distroless Dockerfile whose API binary serves the UI build,
  so an operator runs one origin on one port and the session cookie stays same-origin. A
  readiness endpoint checking Postgres and Redis for compose health checks and Kubernetes
  probes. Serving the UI is **done** — `webui` embeds `src/api/webui/dist` with `go:embed`
  (`make ui-embed` copies the Vite build there; the Dockerfile does the same from a Node
  stage), serves hashed assets as immutable and `index.html` for every other path outside `/api`,
  outside the session middleware; unknown `/api` paths are a JSON `not_found`. Without a build the
  binary serves the API only, so Go builds never need Node. The image is **done** — the root
  `Dockerfile` builds the UI with Node and a static Go binary (`CGO_ENABLED=0`), both on the build
  platform with Go cross-compiling, and runs it on `distroless/static-debian13:nonroot` (pinned by
  digest) with `ENV=production`; `.dockerignore` is an allow list of `src/api` and `src/ui`
  without `.env` files or local builds. The health probes are **done** — `GET /api/health/live`
  checks no dependency (it replaces `/api/ping`), and `GET /api/health/ready` pings Postgres and
  Redis concurrently and answers within 2s, `200` or `503` naming what failed; both are served
  outside the session middleware, so a probe writes no session to Redis. The image has no shell,
  so its `HEALTHCHECK` runs `grepdocs healthcheck`, which calls the readiness probe on the
  loopback and exits 1 with the reason.
- **Migrations at startup**: **Done** — `database` embeds the migrations with `go:embed` and
  applies the pending ones when the API starts, before it serves (`MIGRATE_ON_STARTUP`, default
  on), so an image upgrades its own database; a Postgres advisory lock lets instances starting
  together take turns. A dirty database, or one newer than the binary, stops startup with the fix
  to apply. `grepdocs migrate` runs them as a separate step, `migrate version` prints the version
  and `migrate force <v>` clears a dirty one; they read only `DATABASE_URL`. Tested against
  Postgres in CI. Migrations stay forward-only and never edited
  (`docs/howto/database-migrations.md`).
- **Restrict who can sign in**: allowed email domains and/or addresses. Without it,
  anyone with a Google account who can reach an instance can sign in and use the operator's GitHub
  App. Empty means open sign-up, which is what the cloud instance will use. **Done** —
  `ALLOWED_EMAIL_DOMAINS` and `ALLOWED_EMAILS` (comma-separated; a wildcard or an empty list is a
  startup error) are checked in the Google callback before the user is loaded or created: the
  email must be verified and in `ALLOWED_EMAILS`, or its domain exactly one of
  `ALLOWED_EMAIL_DOMAINS`, ignoring case. A refused account lands on `/login?error=not_allowed`
  and no user row is written. Narrowing the list does not end existing sessions (#185), and a
  refused user cannot yet pick another Google account (#186); neither blocks the release.
- **Trusted reverse proxy**: a setting naming the proxies whose `X-Forwarded-For` the API trusts
  for the client IP. **Done** — `TRUSTED_PROXIES` (addresses and CIDR ranges);
  `middleware.ClientIP` sets `RemoteAddr` to the right-most `X-Forwarded-For` address that is not a
  trusted proxy, only on connections from one, before the request log and the per-IP rate limits.
- **Configuration**: every setting read in `main.go`, validated at startup with a clear
  error, and documented in one reference. The env vars are the operator's interface. **Done** —
  `config.Load` is the only reader of the environment and reports every invalid setting at once;
  `docs/configuration.md` is the reference.
- **Image in CI**: **Done** — `.github/workflows/image.yml` builds the image on every PR, push to
  `main` and weekly. It scans it with Trivy (failing on fixable HIGH and CRITICAL findings), starts
  it against Postgres and Redis until its `HEALTHCHECK` passes and it serves the UI, and builds
  linux/amd64 and linux/arm64. On `main` only, a separate job, the one with write permissions,
  pushes both platforms to `ghcr.io` tagged `sha-<short>` and `main` with an SBOM and provenance,
  and signs the digest with cosign (keyless). `make image` builds the same image locally.
- **Release workflow** (#168): semver starting at `0.x`; a version tag publishes the image from
  `image.yml` with version tags, and a changelog is generated from the conventional commits.
- **Self-hosting guide** (#169): `docker-compose.yml` for the app with Postgres and Redis, the
  configuration reference, setting up the Google OAuth client and the GitHub App for one's own
  instance, generating and keeping `TOKEN_ENCRYPTION_KEY`, running behind a reverse proxy, and
  upgrade notes per release.
- Not in this phase: the hosted cloud instance, sign-in providers other than Google, a Helm chart,
  shared accounts across users (see "Explicitly deferred"). Structured JSON logs (#125) moved to
  "Observability", next.

## Observability

Goal: an operator can see what an instance is doing (logs, metrics and traces) in the backend of
their choice. Planned right after Phase 5. Everything goes through OpenTelemetry with OTLP export,
and is off unless configured, so a self-hoster who sets nothing gets today's behaviour. The
backend side (Collector, Grafana, dashboards, alerts) is out of scope here: it goes in a separate
deployment-examples repository.

- **OpenTelemetry setup** (#197): one SDK setup shared by the three signals, the configuration,
  and the rules every signal follows (no tokens or emails recorded, bounded metric labels). Decide
  whether the SDK reads the standard `OTEL_*` variables itself, an exception to "only
  `config.Load` reads the environment".
- **Logs** (#125): JSON on stdout with `slog`, carrying the trace and span IDs, also sent over OTLP
  when export is on.
- **Traces** (#199): HTTP requests by route, Postgres queries by sqlc name, Redis, calls to GitHub
  and Google, token refreshes; each sync is its own trace, linked to the request that queued it.
- **Metrics** (#200): HTTP, the sync engine (duration, outcome, queue depth, busy workers), GitHub's
  remaining rate limit, sign-ins, the Postgres pool, the Go runtime.
- **Docs and a local stack** (#201): `docs/observability.md` listing every signal, and an opt-in
  `grafana/otel-lgtm` container for development.

## Multi-instance

Goal: run more than one instance against one database, for rolling updates without downtime and
for surviving the loss of a node. Not tied to a phase. Until it lands, run exactly one instance
(in Kubernetes: one replica with the `Recreate` strategy).

- **Postgres-backed sync queue with leases** (#198): the blocker. The in-memory queue and the
  startup reset assume one server. Workers claim queued repositories from Postgres, renew a lease
  while they run, and any instance reclaims an expired one. Replaces #98. Needs a PRD first: it
  changes the transitions and invariants in `docs/sync-engine.md`.
- **Shutdown for Kubernetes** (#202): readiness answers 503 on SIGTERM, running syncs get a grace
  period, and a `SHUTDOWN_TIMEOUT` setting.
- **Configurable sync concurrency** (#203): workers and job timeout as settings, since they
  multiply with the number of instances.
- **Kubernetes deployment example** (#204): likely in the deployment-examples repository.

## Phase 6 — Tracked file selection

- `GET`/`PUT /repositories/{id}/tracking` (include/exclude patterns). The default stays "every
  Markdown file".
- Sync applies the rules and removes documents that no longer match; changing the rules resets
  the sync state, like changing the branch does.
- `GET /repositories/{id}/tree` file browsing, applying the tracking rules.
- UI: choose tracked files from the file tree.

## Phase 7 — Editing & commit-back

- `PUT /documents/{id}` writes a draft (never pushed); `DELETE /documents/{id}/draft` reverts;
  `GET /documents/{id}/diff` compares the draft with upstream.
- Storage decision: draft content in Postgres vs. a blob store — pick based on expected doc size
  and how `diff` will be computed.
- `POST /repositories/{id}/commits`: atomic push of selected drafts with a user message. `409` on
  upstream drift since last sync, `422` on a referenced file with no draft.
- `GET /repositories/{id}/commits` history.
- UI: Markdown editor with live preview; review changes and commit, explaining a `409`.

## Phase 8 — Search

- `GET /api/search` full-text search across tracked documents, with `repo`/`provider` filters
  (`group` once Phase 10 lands) and snippet highlighting.
- Start with Postgres full-text search (`tsvector`) kept up to date by sync; revisit only if
  scale/relevance needs outgrow it.
- UI: search box and results page.

## Phase 9 — Agent access

Goal: let an LLM agent (Claude, Codex, a custom documentation agent) answer from the user's
tracked documentation through GrepDocs, so it needs no clone and no access to the repositories
themselves. It comes after Search because search is what keeps an agent's context small across
many repositories, and after tracked file selection because that is how the user chooses what the
agent sees. Shape to be decided in a PRD when the phase starts.

- **Agent credentials**: personal access tokens (read-only, stored hashed, revocable) so a
  non-browser client can authenticate (#158); UI to create and revoke them (#159). MCP's OAuth
  authorization flow for remote connectors can follow once tokens prove the tools useful (#162,
  "Later").
- **MCP server**: an endpoint in the API (streamable HTTP) over the same DAL and per-user scoping
  as the REST API, with read-only tools to list repositories and documents, read a document (or a
  section of it) (#160), search, and grep (#161). Results carry provenance (repository, path,
  synced commit, link) so the agent can cite sources and tell when a document may be stale.
- Document content is untrusted (prompt injection): tools stay read-only in this phase. Agent
  tools that write drafts (never commits) are a later follow-up on top of Phase 7.
- Depends on rate limiting (#64, Phase 5). Agents can connect to a local API or to a self-hosted
  instance; the hosted cloud instance is in "Explicitly deferred".

## Phase 10 — Groups

- `GET/POST/PATCH/DELETE /groups`, repo assignment endpoints.
- Wire `group` filters into `/documents`, `/repositories`, `/search`.
- UI: manage groups and filter by group.
- Agent tokens scoped to a group, so an agent sees only part of the tracked documentation (#163).

## Ongoing, not phase-bound

Small items that don't need their own phase — pick up opportunistically whenever touching the
adjacent code, rather than batching into a dedicated cleanup pass:

- **Session write amplification (#92)** — `Handle` persists every request including
  anonymous ones; only persist on mutation. The logout fix already skips saving a destroyed
  session; a "changed" flag next to it would cover the rest.
- **`username` column (#93)** — defaults to `''`, never populated; decide if it's a real
  product feature (fits naturally with Phase 1's account labels) or drop it.
- **Test coverage (#94, #100)** — grow alongside each phase rather than as a standalone
  effort. Still missing: a DB seam (or test Postgres) for handler tests and the OAuth callback
  integration test.
- **CI** — **Done** — `ci.yml` (tidy, vet, build, race tests; golangci-lint with gofumpt/gci and
  gosec, errorlint, noctx and others), `security.yml` (govulncheck on PRs, `main` and weekly), and
  Dependabot for Go modules and actions. `make ci` runs the same checks locally.
- **Split `reposync.sync` (#103)** — the function is over the cognitive-complexity limit and
  suppressed with `nolint:gocognit`; break it into named steps when next touching the sync engine,
  keeping the invariants in `docs/sync-engine.md`.
- **Spec-first API (#107)** — a hand-written `openapi.yaml` served with Swagger UI at
  `/api/docs` outside production comes first; then generate the chi server from it with
  oapi-codegen so handlers can't drift from the spec. Best done before Phase 6 and 7 add most of
  the new endpoints, so they are written against the generated interfaces from the start.

## Explicitly deferred

These live in the "Later" milestone.

- **Bitbucket / GitLab providers** — Phase 1's provider abstraction sets this up, but no phase is
  committed yet. Revisit once the interface has been proven with GitHub plus multi-account in
  production use.
- **Automatic sync** (#90) — honor `auto_sync` by syncing when the user opens the app and/or on
  GitHub push webhooks. The "on opening" half is done in the UI (Phase 4, repositories page);
  what remains is a server-side sync (webhooks or a schedule).
- **Several sign-in identities per user** (e.g. email + GitHub merged into one account) — an
  external proposal, not yet planned.
- **Hosted cloud instance** — GrepDocs run by its maintainer for people who don't want to host it,
  like Grafana Cloud or Langfuse Cloud next to their self-hosted editions. It runs the Phase 5
  image; anything cloud-only (open sign-up, later quotas or billing) is a configuration setting,
  not a fork. Per-user scoping, which already keeps every user's data private, is what makes one
  instance safe to share between tenants.
- **Sign-in providers other than Google** — generic OIDC, so self-hosters whose company is not on
  Google Workspace can sign in through their own identity provider.
- **Rotating `TOKEN_ENCRYPTION_KEY`** (#205) — versioned keys, so the key can change without
  every user linking GitHub again. Needed before a hosted instance, and by operators whose policy
  requires rotation.
- **Multi-user / shared accounts** — out of scope. This roadmap's multi-account work is
  multiple accounts *per user*, not accounts shared across users; `docs/api.md` treats users as
  private with no collaboration model, and revisiting that is a bigger product decision than this
  roadmap covers. A team running one self-hosted instance feels this first: every teammate tracks
  and syncs the same repositories separately.
