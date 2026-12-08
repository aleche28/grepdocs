# GrepDocs API Design

Version: v1 (proposal — expected to change during development)
Base path: `/api`

This document is the API contract for GrepDocs. Most of it is a **design proposal**: many
resources below (document drafts, search, groups, and most repository sub-resources) have no route,
handler, or database table yet. Every endpoint and DTO field is marked **Implemented** or **Proposed** so it's clear
what exists today versus what new work should target. Check this file before inventing a route or
response shape — if something is marked Proposed, build it to match this shape rather than
improvising a new one.

---

## Conventions

- **Paths**: kebab-case, lowercase (`/api/accounts`, not `/api/Accounts` or `/api/account_list`).
- **Fields**: `snake_case` in every JSON body, request or response.
- **Auth**: cookie session (Redis-backed session manager). Every route under `/api` requires
  authentication except the two probes under `/api/health` and the three routes under `/api/auth` (login, callback,
  logout). Authenticated routes reject unauthenticated requests with `401 not_authenticated`.
- **Providers**: `provider` is one of `github`, `bitbucket` (later `gitlab`). A syntactically
  invalid value (not in the enum) should return `400 bad_request`. A valid provider with no
  implementation yet (`bitbucket` today) returns `501 not_implemented` — this distinction is
  **Proposed**; the current code returns `501` for any non-`github` value without checking
  whether it's a real provider name.
- **Pagination**: list endpoints are proposed to accept `?page=1&size=50` (defaults `1`/`50`, max
  `size` `100`) and respond with `{ "items": [...], "page": 1, "size": 50, "total": 123 }`. This is
  **Proposed** — the list endpoints implemented today (`GET /api/providers`, `GET /api/accounts`,
  `GET /api/accounts/{provider}/repositories`, `GET /api/repositories`,
  `GET /api/repositories/{id}/branches`, `GET /api/documents`) return a bare JSON array with no
  pagination envelope.
- **Errors**: every error body has the shape below. HTTP status is the coarse signal; `code` is
  the stable, machine-readable discriminator, and error bodies never leak internal error strings
  (`httpx.WriteInternalError` logs the real error server-side and returns a generic message).

  ```json
  {
    "error": {
      "code": "not_authenticated",
      "message": "You must be signed in"
    }
  }
  ```

  Some errors add an optional `details` object with data the client can act on (e.g.
  `install_url`, see External accounts). It is omitted when there is nothing to add, so clients
  must not rely on it being present.

  | Status | `code`             | Meaning                                            |
  | ------ | ------------------ | --------------------------------------------------- |
  | 400    | `bad_request`       | Malformed input (bad body, invalid enum value, ...) |
  | 401    | `not_authenticated` | No valid session                                    |
  | 403    | `forbidden`         | Authenticated, but not the resource owner           |
  | 403    | `app_not_installed` | Provider app not installed for the linked account   |
  | 403    | `cross_origin`      | A browser sent a `POST`/`PATCH`/`DELETE` (or a CORS preflight) from an origin other than the API's or `FRONTEND_URL` |
  | 404    | `not_found`         | Resource does not exist                             |
  | 409    | `conflict`          | Conflicts with the current state (upstream changed, already tracked, sync already in progress) |
  | 429    | `rate_limited`      | Provider rate limit hit                             |
  | 429    | `too_many_requests` | The API's own rate limit on this client; retry after `Retry-After` seconds |
  | 500    | `internal`          | Server error                                        |
  | 501    | `not_implemented`   | Provider or feature not implemented yet             |
  | 503    | `service_unavailable` | Temporarily overloaded; retry after `Retry-After` seconds |

  `rate_limited` and `too_many_requests` are both `429` but call for different messages: the first
  is the git provider's limit (the provider's account, for every user of it), the second this
  client's request budget on the API.

  Endpoints that validate a request body against domain rules (e.g. committing drafts) may need a
  `422`/`validation_failed` pair for "well-formed but semantically invalid" cases — **Proposed**,
  not yet in `httpx`'s code list; add it there first if an endpoint needs it.

- **Cross-origin requests**: Implemented. Only `FRONTEND_URL` may call the API from another
  origin, with credentials: CORS headers go to that origin alone, and a browser's state-changing
  request from any other origin is refused (`403 cross_origin`), see `docs/configuration.md`.
- **Rate limits**: Implemented. Every route under `/api` except `/health` counts against a
  per-minute budget, per signed-in user or per client IP without a session (`RATE_LIMIT_API`), and
  `/auth` also against a per-IP one (`RATE_LIMIT_AUTH`). Over it: `429 too_many_requests` with
  `Retry-After`.

---

## Health

Both run outside the session middleware: a probe gets no cookie.

| Method | Path            | Auth | Status      | Description                                                                                                   |
| ------ | --------------- | ---- | ----------- | ------------------------------------------------------------------------------------------------------------- |
| GET    | `/health/live`  | N    | Implemented | Liveness: returns `live` while the process serves requests; checks no dependency.                             |
| GET    | `/health/ready` | N    | Implemented | Readiness: `200 {"status":"ready"}` when Postgres and Redis answer within 2s, else `503 service_unavailable`. |

## Auth

| Method | Path                     | Auth | Status                          | Description                    |
| ------ | ------------------------ | ---- | -------------------------------- | ------------------------------ |
| GET    | `/auth/google/login`     | N    | Implemented                      | Start Google OAuth login       |
| GET    | `/auth/google/callback`  | N    | Implemented                      | Google OAuth callback          |
| POST   | `/auth/logout`           | N    | Implemented                      | Destroy session                |

**`GET /api/auth/google/login`** redirects the browser to Google's consent screen. It generates a
one-time `state`, stores it in the session, and requests `AccessTypeOffline`.

| Query      | Description                                                              |
| ---------- | ------------------------------------------------------------------------- |
| `redirect` | Optional UI path to land on after sign-in, e.g. `/repositories/3?x=1`     |

`redirect` is stored in the session alongside `state`, so the callback returns the user to the
page they wanted. It must start with `/`, contain no `//`, and be at most 2048 bytes. A missing or
invalid value falls back to `/` instead of failing: the endpoint is a full-page navigation, so an
error body would strand the user on a JSON page. There is deliberately no whitelist of UI paths:
the origin always comes from `FRONTEND_URL`, so a path that passes the check cannot leave it, and a
server-side copy of the UI routes would drift. Arbitrary URLs are never accepted (open-redirect
risk).

**`GET /api/auth/google/callback`** verifies `state` (single-use — read once from the session,
which clears it), exchanges `code`, checks the account against the sign-in allow list,
loads-or-creates the user by Google ID, regenerates the session ID (anti-fixation) before storing
the user in it, and redirects to `FRONTEND_URL` + the stored redirect path (`/` when none was
stored). The path is checked again here as a backstop, and
falls back to `/`.

| Query   | Description                                                  |
| ------- | ------------------------------------------------------------- |
| `state` | Must match the session-stored value                           |
| `code`  | Authorization code from Google; absent when `error` is set    |
| `error` | OAuth error from Google, such as `access_denied` on a cancel  |

**Redirects on failure.** The callback is a full-page navigation, so it never answers with a JSON
envelope: every failure redirects to `FRONTEND_URL/login` with one of these codes, which the login
page explains. They are a stable contract mirrored by the UI (`src/ui/src/api/auth.ts`), built with
`url.Values`, and never carry Google-supplied text; the real error is logged server-side. When the
sign-in started from a page other than `/`, that page is kept as `redirect`, so signing in again
lands there.

| Query                 | When                                                        |
| --------------------- | ------------------------------------------------------------ |
| `error=access_denied` | The user cancelled on Google's consent screen.              |
| `error=invalid_state` | State missing or wrong (expired flow, second tab).          |
| `error=login_failed`  | Google returned an error, no code, or a bad code.           |
| `error=not_allowed`   | The account is outside the sign-in allow list.              |
| `error=server_error`  | Anything else (user info fetch, database, session store).   |

Google's `error` parameter is read before `code`, so a cancel is reported as `access_denied` rather
than as a missing code.

**Sign-in allow list.** When `ALLOWED_EMAIL_DOMAINS` or `ALLOWED_EMAILS` is set
([configuration](configuration.md#who-can-sign-in)), an account signs in only if Google reports its
email as verified and the email is in `ALLOWED_EMAILS` or its domain is exactly one in
`ALLOWED_EMAIL_DOMAINS` (case-insensitive; subdomains are not matched). A refused account is
redirected with `not_allowed` before the user is loaded or created, so no user row is written. With
both unset, any Google account can sign in. `login` uses the same redirect when it cannot start the flow
(`error=server_error`).

**`POST /api/auth/logout`** clears the session cookie and its Redis entry. Idempotent: succeeds
even when there is no session.

## Users

| Method | Path        | Auth | Status      | Description                                   |
| ------ | ----------- | ---- | ----------- | ---------------------------------------------- |
| GET    | `/users/me` | Y    | Implemented | Current user profile                           |
| PATCH  | `/users/me` | Y    | Proposed    | Update own profile (e.g. `username`)           |
| DELETE | `/users/me` | Y    | Proposed    | Permanently delete own account + linked data   |

There is deliberately no `GET /api/users/{id}`: users are private, and no cross-user collaboration
is planned, so only self endpoints exist.

`GET /api/users/me` response (canonical user DTO, matches the current handler exactly):

```json
{
  "id": 42,
  "fullname": "Ada Lovelace",
  "username": "ada",
  "email": "ada@example.com",
  "created_at": "2026-01-01T00:00:00Z"
}
```

`PATCH /api/users/me` body (Proposed) — subset of editable fields:

```json
{ "username": "ada" }
```

## External accounts (linked git providers)

| Method | Path                             | Auth | Status                        | Description                                                    |
| ------ | --------------------------------- | ---- | ------------------------------ | ---------------------------------------------------------------- |
| GET    | `/providers`                      | Y    | Implemented                    | List the providers an account can be linked with                 |
| GET    | `/accounts`                       | Y    | Implemented (no pagination)    | List linked accounts (sanitized, **no tokens**)                  |
| GET    | `/accounts/{provider}/login`      | Y    | Implemented for `github`       | Redirect: start linking, or re-linking with `?account_id=`       |
| GET    | `/accounts/{provider}/callback`   | Y    | Implemented for `github`       | Provider OAuth callback (verify state, store tokens, redirect)   |
| GET    | `/accounts/{provider}/repositories` | Y  | Implemented for `github` (no filtering yet) | Discover repos from a linked account (`?account_id=` disambiguates) |
| DELETE | `/accounts/{id}`                  | Y    | Implemented                    | Unlink account (must own it) and revoke its token                 |

`bitbucket` (and any other non-`github` value) currently returns `501 not_implemented` on all four
provider-scoped routes.

`GET /api/providers` lists the providers an account can be linked with, sorted by `name`. It reads
only server configuration and never contacts the provider:

```json
[{ "name": "github", "display_name": "GitHub", "install_url": "https://github.com/apps/<slug>/installations/new" }]
```

`install_url` opens the page where the user installs the GitHub App or changes which repositories
it can access. It is `null` when the provider has no app, or the server has no `GITHUB_APP_SLUG`.
Since the provider is not contacted, it says nothing about whether the app is installed: that shows
up as `403 app_not_installed` on `GET /accounts/{provider}/repositories` (below).

`GET /api/accounts` item (implemented shape, tokens stripped at the DTO layer):

```json
{
  "id": 3,
  "provider": "github",
  "provider_user_id": "123456",
  "provider_login": "octocat",
  "label": "",
  "linked_at": "2026-03-02T10:11:12Z",
  "last_refreshed_at": "2026-03-02T10:11:12Z",
  "token_expires_at": "2026-03-02T18:11:12Z",
  "refresh_token_expires_at": "2026-09-02T10:11:12Z",
  "needs_relink": false
}
```

`provider_login` is the account's login at the provider (the GitHub username), so a user with two
accounts can tell them apart; `provider_user_id` is the stable numeric ID. The login is stored on
every link and re-link, so a rename on GitHub shows up after the next re-link. It is `null` for
accounts linked before it was recorded, until they are re-linked (there is no backfill).

`token_expires_at` and `refresh_token_expires_at` are the expiries reported by the provider when
the tokens were issued (for a GitHub App: 8 hours and ~6 months). Either is `null` when the
provider reports none, e.g. a GitHub App with token expiration opted out. `last_refreshed_at` is
set whenever stored tokens are replaced, by a refresh or a re-link; it is `null` for an account
that has never been refreshed or re-linked.

Access tokens are refreshed automatically: any request that calls the provider with an account's
token refreshes it first when it expires within 5 minutes, so the expiries above move forward on
their own. There is no refresh endpoint. The account must be re-linked only when the token cannot
be refreshed: the refresh token is missing or past `refresh_token_expires_at`, or the provider
rejects it (e.g. the user revoked the app). A rejected refresh clears the stored tokens, so later
requests fail immediately with `403` instead of contacting the provider again. A refresh that fails
for any other reason (provider outage, network error) returns `500 internal` and the account stays
usable; retrying later is enough.

`needs_relink` is `true` when the account must be re-linked before it can be used again: the
access token is missing or expires within 5 minutes, and it cannot be refreshed (no refresh token,
one past `refresh_token_expires_at`, tokens cleared after a rejected refresh, or a provider that
does not refresh tokens). These are exactly the cases where the server refuses to use the account
without contacting the provider. The flag is computed from the stored tokens, so it cannot see a
token the user revoked at the provider while it was still valid: requests that use it fail with
`403 forbidden`, and the flag turns `true` only once the token has expired and a later request has
had its refresh rejected. Clients should offer re-linking on those `403`s too, not only on the flag.

`DELETE /api/accounts/{id}` unlinks an account and returns `200` with
`{"message": "External account unlinked successfully"}`. An unknown `id` and another user's account
both return `404 not_found`, never `403`, so the response does not reveal that the account exists;
a non-numeric `id` returns `400 bad_request`. Tracked repositories that used the account keep their
rows, with `account_id` set to `null`.

Tokens GrepDocs stops using are revoked at the provider: on unlink, on a re-link that replaces
the stored token (`GET /accounts/{provider}/callback` for an identity already linked), and for a
token issued during a linking flow that then stores nothing (identity mismatch, re-link target
gone, internal error). For GitHub,
revoking a live access token also revokes its refresh token; when the stored access token has
already expired, the server first spends the refresh token on a new pair and revokes that, so no
refresh token outlives the account. Revocation runs after the database change and is best-effort: a
failure is logged server-side and never fails the request, since the account is already unlinked or
re-linked.

`label` exists in the schema so a user can tell multiple accounts for one provider apart (e.g.
"personal" vs "work"). It is read-only for now (always `""`); no write endpoint exists yet.

A user may link more than one account per provider. `GET /api/accounts/{provider}/repositories`
therefore accepts `?account_id=` to select which linked account to read from. The account must
belong to the caller. With exactly one linked account the parameter is optional; with several,
omitting it returns `400 bad_request` rather than guessing.

`GET /api/accounts/{provider}/repositories` returns the account's repositories normalized to a
provider-neutral shape; GitHub pagination is followed internally. **Not yet implemented**: the
`q`/`private`/`type` filters below and the `tracked` marker.

- Each item includes: `provider`, `provider_repo_id` (**string** — Bitbucket uses UUIDs),
  `name`, `full_name`, `html_url`, `is_private`, `default_branch`.
- Filters (Proposed): `?q=`, `?private=true|false`, `?type=owner|member|all`, plus the standard
  pagination params.
- `tracked: true` will be added to each item once repositories can be tracked (Phase 2).

For GitHub the list contains only repositories the GitHub App is installed on. When the list is
empty, the API checks the account's installations: with none, the request fails with
`403 app_not_installed` instead of returning `[]`, so the client can send the user to install the
app. An empty `[]` therefore means the app is installed but no repository is selected.

```json
{
  "error": {
    "code": "app_not_installed",
    "message": "The app is not installed on any of your accounts, install it to grant repository access",
    "details": { "install_url": "https://github.com/apps/<slug>/installations/new" }
  }
}
```

`details.install_url` opens GitHub's install page, which also lets the user add repositories to an
existing installation. It is omitted when the server has no `GITHUB_APP_SLUG` configured.

Failures: `403 app_not_installed` as above, `403 forbidden` when the stored token cannot be used or
refreshed, or the provider rejects it as revoked (the user must re-link the account),
`429 rate_limited` when the provider's rate limit is hit, `501 not_implemented` for a provider that
has no registered implementation.

### Linking and re-linking

`GET /api/accounts/{provider}/login` starts the flow. It is a full-page navigation (the UI links to
it, it does not `fetch` it), and it always asks the provider to show its account picker
(`prompt=select_account` for GitHub), so the user can choose which identity to link even when the
browser is already signed in to one.

- Without parameters it links a new identity, or re-links one already linked (the same identity
  updates its row; see migration `000004`). A second identity adds a second account.
- `?account_id=N` re-links that account. It must be the caller's and of this provider. Its
  `provider_login`, when known, is sent as a login hint (`login=` for GitHub), so the picker
  preselects it. The hint is the login stored at the last link, so it is stale after a rename on
  GitHub; it is only a hint, and the identity check below still decides what is stored. The target is stored in the session next to the state, never read back from the
  callback URL.

Both provider OAuth routes verify a single-use, session-bound `state` value the same way as
Google login — a linking flow using a state cookie instead of the session would be a regression,
not an alternative implementation.

**Identity check on re-link.** When a re-link comes back with a different provider identity than
the target's (the user picked another account in the picker), the callback stores nothing: the
target keeps its tokens, no second account is created, the token just issued is revoked, and the
redirect says `identity_mismatch`. A re-link therefore either refreshes *that* account or changes
nothing. The callback locks the target row and checks it in the same transaction as the write, so one
unlinked while the user was at the provider ends with `account_not_found`, and an unlink cannot
slip in between the check and the write (it waits, then deletes the re-linked account).

**Redirects.** Every outcome of the callback redirects to `FRONTEND_URL/settings/accounts`, never
to a JSON envelope, with these query parameters. They are a stable contract mirrored by the UI,
built with `url.Values`, and never carry provider-supplied text; the real error is logged
server-side.

| Query                                  | When                                                    |
| -------------------------------------- | ------------------------------------------------------- |
| `result=linked&account_id=N`           | A new identity was linked.                              |
| `result=relinked&account_id=N`         | An identity already linked had its tokens replaced.     |
| `error=access_denied`                  | The user cancelled on the provider's consent screen.    |
| `error=invalid_state`                  | State missing or wrong (expired flow, second tab).      |
| `error=link_failed`                    | The provider returned an error, no code, or a bad code or token. |
| `error=identity_mismatch&account_id=N` | A re-link came back with a different identity.          |
| `error=account_not_found`              | The re-link target does not exist or is not the caller's. |
| `error=server_error`                   | Anything else.                                          |

`result=relinked` is sent whenever the identity was already linked, whether or not the flow
started with `account_id`. The provider's `error` parameter is read before `code`, so a cancel is
reported as `access_denied` rather than as a missing code.

`login` uses the same redirects for its own failures: an `account_id` that is not a positive
integer, unknown, another user's or another provider's gives `error=account_not_found` (a `400`
would strand the user on JSON), and an internal error gives `error=server_error`. Only an
unregistered provider still answers `501 not_implemented`, since the UI links only the providers
from `GET /providers`. A session that expired while the user was at the provider still gets a
`401` envelope from the callback (#133).

## Repositories (tracked)

Tracking CRUD, branch listing, and sync are implemented (`repositories` table, migration `000005`;
`documents` table, migration `000007`); tree, tracking rules, and commits are not. Every route is scoped to the caller: another user's
repository `id` returns `404 not_found`, never `403`.

| Method | Path                              | Auth | Status                            | Description                                                    |
| ------ | ---------------------------------- | ---- | --------------------------------- | ---------------------------------------------------------------- |
| GET    | `/repositories`                    | Y    | Implemented (no filters, no pagination) | List tracked repos (filters: `provider`, `group`, `has_draft`)    |
| POST   | `/repositories`                    | Y    | Implemented for `github`          | Track a repository                                                |
| GET    | `/repositories/{id}`               | Y    | Implemented                       | Repo detail incl. sync + branch status                            |
| PATCH  | `/repositories/{id}`               | Y    | Implemented                       | Change tracked branch, `auto_sync`, etc.                          |
| DELETE | `/repositories/{id}`               | Y    | Implemented (untrack only)        | Untrack (removes resolved docs + drafts)                          |
| GET    | `/repositories/{id}/branches`      | Y    | Implemented for `github`          | List branches                                                     |
| POST   | `/repositories/{id}/sync`          | Y    | Implemented for `github`          | Trigger a sync now                                                |
| GET    | `/repositories/{id}/tree`          | Y    | Proposed                          | Browse file tree (`?path=docs/&ref=<sha>`, S3.1)                  |
| GET    | `/repositories/{id}/tracking`      | Y    | Proposed                          | Show include/exclude pattern rules                                |
| PUT    | `/repositories/{id}/tracking`      | Y    | Proposed                          | Set file tracking rules (S3.2/3.3/3.4)                            |
| POST   | `/repositories/{id}/commits`       | Y    | Proposed                          | Push selected drafts back to the repo                             |
| GET    | `/repositories/{id}/commits`       | Y    | Proposed                          | Commit history for this repo                                      |

`DELETE` also deletes the repository's documents (`ON DELETE CASCADE`, migration `000007`); drafts
do not exist yet.

`POST /api/repositories` body — a repository can be tracked from a linked account **or** by public
`owner`/`name` (public GitHub repos need no linked account, per requirements):

```json
{
  "provider": "github",
  "account_id": 3,
  "owner": "acme",
  "name": "docs",
  "tracked_branch": "main"
}
```

- `provider`, `owner`, `name` are required. `provider_repo_id` is not accepted; it is read from
  the provider along with `full_name`, `html_url`, `is_private`, and `default_branch`.
- `account_id` is optional; omit it for a public repository. When given, it must be one of the
  caller's linked accounts for that provider (`404 not_found` otherwise).
- `tracked_branch` defaults to the repository's default branch; when given, it must exist
  upstream (`400 bad_request` otherwise).
- `201` with the repository DTO below; `409 conflict` if the repository is already tracked.

Repository DTO (returned by `GET`/`POST`/`PATCH` and `POST /sync`; `account_id`, `synced_commit`,
`sync_error`, and `last_sync_at` may be `null`):

```json
{
  "id": 12,
  "account_id": 3,
  "provider": "github",
  "provider_repo_id": "123456",
  "owner": "acme",
  "name": "docs",
  "full_name": "acme/docs",
  "html_url": "https://github.com/acme/docs",
  "is_private": false,
  "default_branch": "main",
  "tracked_branch": "main",
  "synced_commit": null,
  "sync_status": "pending",
  "sync_error": null,
  "auto_sync": true,
  "last_sync_at": null,
  "created_at": "2026-09-20T10:11:12Z",
  "updated_at": "2026-09-20T10:11:12Z"
}
```

`PATCH /api/repositories/{id}` body — both fields optional:

```json
{ "tracked_branch": "release", "auto_sync": true }
```

A new `tracked_branch` must exist upstream (`400 bad_request` otherwise), and changing it resets
the sync state (`synced_commit` → `null`, `sync_status` → `pending`, `sync_error` → `null`,
`last_sync_at` → `null`). A sync queued or running for the old branch is discarded without storing
anything; trigger a new one for the new branch.

`auto_sync` is only stored: nothing on the server reads it. The web UI gives it its meaning, "sync
when I open GrepDocs": once per page load, the repositories page triggers a sync for each
`auto_sync` repository that is idle and did not fail for a reason only the user can fix.

### Sync

A sync copies the Markdown files (`*.md`, any case) of the tracked branch into documents. The client
triggers it with `POST /api/repositories/{id}/sync` (no body) and polls `GET /repositories/{id}`
until `sync_status` is `ok` or `failed`. Syncs run in the background on a bounded queue.

- `202` with the repository DTO, `sync_status` set to `queued`.
- `404 not_found` if the repository does not exist or belongs to another user.
- `409 conflict` if a sync is already `queued` or `running`; poll instead of retrying.
- `503 service_unavailable` if the sync queue is full, with a `Retry-After` header (seconds). The
  repository keeps its previous `sync_status`.

Public repositories tracked without a linked account sync anonymously, so they share the
provider's unauthenticated rate limit (60 requests per hour on GitHub). A sync makes one request per
new or changed Markdown file, so a large first sync of such a repository can fail with
`rate_limited` on every attempt. Tracking it through a linked account avoids this.

### Sync status and errors

| `sync_status` | Meaning                                                                 |
| ------------- | ----------------------------------------------------------------------- |
| `pending`     | Never synced, or the tracked branch changed since the last sync          |
| `queued`      | A sync was requested and waits for a worker                              |
| `running`     | A worker is syncing the repository                                       |
| `ok`          | The last sync succeeded; `synced_commit` and `last_sync_at` are updated  |
| `failed`      | The last sync failed; `sync_error` says why                              |

The state diagram and the full list of transitions are in [`sync-engine.md`](sync-engine.md).

`sync_error` is set when `sync_status` is `failed`, keeps its value while a retry is `queued`, and is
`null` otherwise: it is cleared when the retry starts `running` and when the tracked branch changes.
Its value is one of these stable codes, never an error message (details are only in the server logs):

| `sync_error`             | Cause                                                              | What the user can do        |
| ------------------------ | ------------------------------------------------------------------ | --------------------------- |
| `reauth_required`        | The linked account's token was revoked or can no longer be refreshed | Re-link the account         |
| `resource_not_found`     | The repository or the tracked branch no longer exists upstream, or is no longer accessible | Change the tracked branch or untrack |
| `app_not_installed`      | The GitHub App is not installed on the repository                  | Install the app             |
| `rate_limited`           | The provider's rate limit was hit                                  | Retry later                 |
| `truncated_tree`         | The repository tree is too large for the provider to list in full  | None (not supported yet)    |
| `provider_not_supported` | The repository's provider is not configured on this server         | None                        |
| `internal`               | Any other failure                                                  | Retry; report if it persists |

A failed sync changes nothing: documents and `synced_commit` keep their previous values. Files that
cannot be stored do not fail the sync; they are skipped and logged: blobs over 5 MB and files
that are not valid UTF-8 text. A skipped new file is not added, and a skipped changed file keeps
its previous content.

`GET /api/repositories/{id}/branches` returns the branches of the tracked repository; provider
pagination is followed internally (capped, so very large repositories may be truncated):

```json
[
  { "name": "main", "commit": "3f1c9e2…", "protected": true }
]
```

Provider calls on an already-tracked repository (`PATCH` with a new branch, `branches`) use the
linked account's token whenever the repository has an `account_id` or is private; public
repositories tracked without an account are read anonymously. `POST` uses the token of the given
`account_id`, or none. Expiring tokens are refreshed first (see External accounts). Failures:
`403 forbidden` when no usable linked account exists or its token cannot be refreshed or is
revoked (the user must re-link), `409 conflict` when a private repository has no `account_id`
and the caller has several accounts for that provider, `404 not_found` when the provider does not
find the repository, `429 rate_limited` on provider rate limits, `501 not_implemented` for an
unregistered provider. A `404` on a request made with a token cannot tell a missing repository from
a private one the app is not installed on, so it carries `details.install_url` (when configured);
anonymous requests get a plain `404`.

`POST /api/repositories/{id}/commits` body — each file must reference a document that currently
has a draft:

```json
{
  "message": "docs: update README and API reference",
  "files": ["docs/README.md", "docs/api.md"]
}
```

Responses:

- `201` with the created commit (`{ "sha": "...", "web_url": "..." }`).
- `409` if any file changed upstream since the last sync (conflict — user must pull/sync first).
- `422` if a referenced file has no draft.
- Commit is atomic per repository: all selected drafts push in one REST call. A partial upstream
  failure should return per-file status rather than a bare error.

## Documents (tracked doc files)

First-class top-level resource (`/api/documents`) so cross-repository operations aren't buried
under repository routes. Listing and reading are implemented over the `documents` table (migration
`000007`), which a sync fills with the tracked branch's Markdown files; drafts, rendering, and
diffs are not. Every route is scoped to the caller: another user's document `id` returns
`404 not_found`, never `403`.

| Method | Path                            | Auth | Status                                  | Description                                                        |
| ------ | -------------------------------- | ---- | --------------------------------------- | --------------------------------------------------------------------- |
| GET    | `/documents`                     | Y    | Implemented (`repo_id` filter only, no pagination) | List docs across tracked repos (filters: `repo_id`, `group`, `provider`, `has_draft`) |
| GET    | `/documents/{id}`                | Y    | Implemented (no drafts)                 | Doc metadata + current content (draft if present, else upstream)      |
| GET    | `/documents/{id}/raw`            | Y    | Implemented (no drafts)                 | Raw Markdown source                                                    |
| GET    | `/documents/{id}/rendered`       | Y    | Proposed                                | Rendered HTML (server-side Markdown render)                            |
| GET    | `/documents/{id}/diff`           | Y    | Proposed                                | Unified diff: draft vs upstream (empty if no draft)                    |
| PUT    | `/documents/{id}`                | Y    | Proposed                                | Save/edit draft content                                                |
| DELETE | `/documents/{id}/draft`          | Y    | Proposed                                | Discard draft, revert to upstream content                              |

`GET /api/documents` returns documents without `content`, sorted by repository full name, then
path. `repo_id` must be a positive integer (`400 bad_request` otherwise); an ID that is not one of
the caller's tracked repositories returns an empty list, not `404`.

`GET /api/documents/{id}/raw` returns the same `content` as `GET /api/documents/{id}`, unchanged, as
`text/markdown; charset=utf-8` (errors are still the JSON envelope). The content comes from the
repository and is untrusted, so the response always carries `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: sandbox`: a browser never sniffs it as HTML or runs it as a page.
**Proposed**: once drafts exist, it returns the draft if one exists, like `content` above.

Editing a document writes a **draft** that is never pushed on its own; the commit endpoint above
pushes selected drafts back to the repository with a user-provided message.

`GET /api/documents` item (implemented shape):

```json
{
  "id": 9,
  "sha": "3b18e512dba79e4c8300dd08aeb37f8e728b8dad",
  "path": "docs/README.md",
  "synced_at": "2026-03-02T10:11:12Z",
  "repository_id": 2,
  "repository": "acme/docs",
  "provider": "github",
  "branch": "main",
  "upstream_commit": "abcd123..."
}
```

`GET /api/documents/{id}` returns the same fields plus `content` (implemented shape, flat):

```json
{
  "id": 9,
  "...": "same fields as the list item",
  "content": "# GrepDocs\n..."
}
```

- `sha` is the git blob SHA of the stored content.
- `branch` is the repository's tracked branch, and `upstream_commit` its `synced_commit` (the
  commit of the last successful sync, `null` before the first one).
- `content` is the upstream content as of the last successful sync. **Proposed**: once drafts
  exist, `content` is the draft if one exists, else the upstream content.
- **Proposed** fields: `has_draft` (boolean) and `draft_message` (the draft's commit message), on
  both the list item and the detail.

`PUT /api/documents/{id}` body:

```json
{ "content": "# GrepDocs\n...", "message": "typo fix" }
```

## Search

**Proposed** — no route, handler, or index exists yet.

| Method | Path      | Auth | Description                              |
| ------ | --------- | ---- | ------------------------------------------- |
| GET    | `/search` | Y    | Full-text search across all tracked docs    |

`GET /api/search?q=oauth&repo=acme/docs&group=backend&provider=github&page=1&size=50`

Filters: `q` (required), `repo` (repo id or full name), `group`, `provider`, plus the standard
pagination params.

Result item — snippet with match highlighting (S5.3):

```json
{
  "document_id": 9,
  "repository": "acme/docs",
  "path": "docs/README.md",
  "snippet": "…supports <mark>OAuth</mark> login…",
  "line": 12
}
```

## Groups

**Proposed** — no route, handler, or database table exists yet.

| Method | Path                                | Auth | Description                          |
| ------ | ------------------------------------ | ---- | --------------------------------------- |
| GET    | `/groups`                            | Y    | List groups (with repo counts)          |
| POST   | `/groups`                            | Y    | Create group                            |
| GET    | `/groups/{id}`                       | Y    | Group detail incl. assigned repos       |
| PATCH  | `/groups/{id}`                       | Y    | Rename                                  |
| DELETE | `/groups/{id}`                       | Y    | Delete group (repos kept)               |
| PUT    | `/groups/{id}/repositories/{repoId}` | Y    | Assign repo to group (idempotent)       |
| DELETE | `/groups/{id}/repositories/{repoId}` | Y    | Unassign repo                           |

`POST /api/groups` body: `{ "name": "Backend" }`

---

## Appendix A: user-story coverage

See `docs/user-stories.md` for the full stories. Endpoints without a checked box above are
Proposed, so most of this table currently maps to work not yet started.

| Story                                  | Endpoints                                                                                   |
| --------------------------------------- | -------------------------------------------------------------------------------------------- |
| S1.1 Google auth                        | `GET /auth/google/login`, `GET /auth/google/callback`, `POST /auth/logout`, `GET /users/me`  |
| S1.2/S1.3 Link provider                 | `GET /accounts/{provider}/login`, `GET /accounts/{provider}/callback`                        |
| S1.4 Unlink                             | `DELETE /accounts/{id}`                                                                      |
| S1.5 View linked accounts               | `GET /accounts`, `GET /providers`                                                            |
| S2.1/S2.2 Available repos               | `GET /accounts/{provider}/repositories?q=&private=`                                          |
| S2.3/S2.4 Track/untrack                 | `POST /repositories`, `DELETE /repositories/{id}`                                            |
| S2.5 Branch selection                   | `PATCH /repositories/{id}`                                                                   |
| S2.6 Pull latest                        | `POST /repositories/{id}/sync`                                                               |
| S3.1 Browse files                       | `GET /repositories/{id}/tree`                                                                |
| S3.2–S3.4 Select/exclude tracked files  | `GET`/`PUT /repositories/{id}/tracking`                                                      |
| S4.1/S4.2 Rendered / raw                | `GET /documents/{id}/rendered`, `GET /documents/{id}/raw`                                    |
| S4.3 Navigate                           | `GET /repositories/{id}/tree`, `GET /documents`                                              |
| S4.4 Origin (repo + branch)             | fields on document DTO                                                                        |
| S5.1–S5.3 Search + filter + highlight   | `GET /search`                                                                                 |
| S6.1/S6.2 Edit + preview                | `PUT /documents/{id}`, `GET /documents/{id}/rendered`                                        |
| S6.3 Commit w/ message                  | `POST /repositories/{id}/commits`                                                             |
| S6.4 Diff                               | `GET /documents/{id}/diff`                                                                    |
| S6.5 Conflicts                          | `409` on commit when upstream changed since the last sync                                     |
| S7.1–S7.4 Groups                        | `GET`/`POST`/`PATCH`/`DELETE /groups` + membership routes                                     |
| S8.1/S8.2 Sync + status                 | `POST /repositories/{id}/sync`, fields on repo DTO                                             |
| S8.3 Sync failure warning               | `sync_status`/`last_sync_at` fields on repo DTO                                                |
| S8.4 Auto-sync toggle                   | `PATCH /repositories/{id}` (`auto_sync`)                                                      |

## Appendix B: out of scope for v1

Deliberately excluded: public user profiles, roles/permissions, webhooks for provider events, and
OAuth token refresh endpoints (handled internally by the provider layer, not exposed as an API).
