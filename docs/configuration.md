# Configuration reference

The API is configured only through environment variables. Locally, `make env` copies
`src/api/.env.example` to `src/api/.env`, which the API loads when it starts; elsewhere, set the
variables in the environment (a container, a compose file, a service manager) and leave out the
file. A variable already set in the environment wins over the same one in `.env`.

To run the release image with Docker Compose, follow the [self-hosting guide](howto/self-hosting.md):
its `deploy/compose.yaml` sets the database, Redis, URL and proxy settings, and passes on every other
setting in a `.env` next to it.

The API checks every setting before it connects to anything. If any is missing or invalid, it stops
and lists all of them at once, naming each variable and the problem, never its value.

`grepdocs migrate` and its subcommands read only `DATABASE_URL`, so a separate migration job needs
none of the other settings.

## Settings

| Variable               | Required | Default                 | Description                                                                                                       |
| ---------------------- | -------- | ----------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`         | yes      |                         | Postgres connection string, in the URL or the keyword/value form. `make migrate-*` (the golang-migrate CLI) needs the `postgres://` URL form. |
| `TOKEN_ENCRYPTION_KEY` | yes      |                         | Base64 of 32 random bytes, the AES-256 key that encrypts provider tokens at rest. See [below](#token-encryption-key). |
| `GOOGLE_CLIENT_ID`     | yes      |                         | Google OAuth client ID, for sign-in ([setup](howto/setup-google-auth.md)).                                        |
| `GOOGLE_CLIENT_SECRET` | yes      |                         | Google OAuth client secret.                                                                                       |
| `GOOGLE_REDIRECT_URL`  | yes      |                         | Absolute `http(s)` URL of `/api/auth/google/callback`, as registered with Google.                                |
| `GITHUB_CLIENT_ID`     | yes      |                         | Client ID of the GitHub App accounts are linked through ([setup](howto/setup-github-app.md)).                     |
| `GITHUB_CLIENT_SECRET` | yes      |                         | Client secret of the GitHub App.                                                                                  |
| `GITHUB_REDIRECT_URL`  | yes      |                         | Absolute `http(s)` URL of `/api/accounts/github/callback`, as registered with the GitHub App.                    |
| `GITHUB_APP_SLUG`      | no       | none                    | The app's slug (`https://github.com/apps/<slug>`), for its install link. Unset, the link is omitted.             |
| `FRONTEND_URL`         | no       | `http://localhost:5173` | Origin of the UI that sign-in and account linking redirect back to: scheme and host, no path. A trailing `/` is ignored. When the API serves the UI itself (a binary built after `make ui-embed`, as the release image is), this is the API's own public origin. It is also the only other origin whose pages may call the API. See [below](#cross-origin-requests). |
| `REDIS_ADDR`           | no       | `localhost:6379`        | Redis `host:port` for the session store and the rate limit counters.                                              |
| `ENV`                  | no       | empty                   | `production`, `development` or empty. `production` marks session cookies `Secure` (HTTPS only) and turns off the Swagger UI at `/api/docs`. Any other value is an error. |
| `ALLOWED_EMAIL_DOMAINS` | no     | none                    | Comma-separated email domains whose Google accounts may sign in, such as `example.com,example.org`. Matched exactly, ignoring case: a subdomain must be listed itself, and a wildcard is an error. See [below](#who-can-sign-in). |
| `ALLOWED_EMAILS`       | no       | none                    | Comma-separated email addresses that may sign in, in addition to `ALLOWED_EMAIL_DOMAINS`. See [below](#who-can-sign-in). |
| `MIGRATE_ON_STARTUP`   | no       | `true`                  | `true` or `false`, in any case. `true` applies pending database migrations at startup, before the API serves requests; several instances starting at once take turns. Set `false` only when migrations are applied another way. Any other value is an error. |
| `TRUSTED_PROXIES`      | no       | none                    | Comma-separated IP addresses and CIDR ranges of the reverse proxies in front of the API, such as `10.0.0.1,172.16.0.0/12`. The client IP is read from `X-Forwarded-For` only on connections from them. See [below](#running-behind-a-reverse-proxy). |
| `RATE_LIMIT_AUTH`      | no       | `30`                    | Requests a minute each client IP may make to `/api/auth` (sign-in and logout). `0` turns the limit off. See [below](#rate-limits). |
| `RATE_LIMIT_API`       | no       | `300`                   | Requests a minute each signed-in user, or each client IP without a session, may make to `/api`. `0` turns the limit off. See [below](#rate-limits). |

Leading and trailing spaces are removed from every value.

## Who can sign in

With `ALLOWED_EMAIL_DOMAINS` and `ALLOWED_EMAILS` both unset, any Google account that can reach the
instance can sign in, and every signed-in user can link accounts through your GitHub App. On a
self-hosted instance, set at least one of them.

When either is set, a Google account signs in only if Google reports its email as verified, and
either the address is in `ALLOWED_EMAILS` or its domain (the part after `@`) is in
`ALLOWED_EMAIL_DOMAINS`. Both comparisons ignore case. Domains match exactly: `example.com` does
not let in `ada@eu.example.com`, so list `eu.example.com` too if you want it. A refused account
sees a message on the login page, and no user is created for it. The API logs at startup whether
sign-in is open or restricted.

The list is checked when someone signs in. Removing a domain or an address does not end sessions
that already exist: those users stay signed in until their session expires (after an hour without
a request, and at most 12 hours after sign-in). A user who signed in before is not deleted, and
can sign in again if the list lets them back in.

## Running behind a reverse proxy

Behind a reverse proxy (nginx, Traefik, Caddy, a cloud load balancer), every connection to the API
comes from the proxy, so the API needs `X-Forwarded-For` to know the client's IP address, which the
request log shows. Anyone can set that header, so the API reads it only on connections from an
address in `TRUSTED_PROXIES`. Unset, the header is always ignored and the
client is the connection's address, which is right when nothing sits in front of the API.

Set `TRUSTED_PROXIES` to the addresses your proxies connect to the API from: their own addresses
(not the public address clients reach). With Docker, that is the proxy container's address on the
network it shares with the API. List it, or that network's range (shown by
`docker network inspect`). Each proxy must append the address it got the request from to
`X-Forwarded-For`, as nginx's `$proxy_add_x_forwarded_for` and Traefik and Caddy by default do.

The API walks the header from the right and takes the first address that is not a trusted proxy,
so with several proxies in a row, list each of them. Addresses left of that one are ignored: a
client can put anything there. If every address is trusted, the client is the left-most one.

Do not trust a range that clients can connect from, such as `0.0.0.0/0`, unless the API cannot be
reached except through the proxy: any client could then choose its own IP address. `Forwarded`
(RFC 7239) and `X-Real-IP` are not read.

## Cross-origin requests

The UI the release image serves comes from the API itself, and in development the Vite dev server
forwards `/api` to the API, so the UI's requests are same-origin and no cross-origin setting is
needed. When you serve the UI from another origin than the API instead, set `FRONTEND_URL` to that
origin: its pages may then call the API with the session cookie (CORS), and pages from any other
origin may not read the API's responses.

Pages from other origins cannot change anything either: a `POST`, `PATCH` or `DELETE` that a
browser sends from another origin than the API's own or `FRONTEND_URL` is refused with
`403 cross_origin`, whatever its content type. Requests without a browser's `Sec-Fetch-Site` or
`Origin` header, such as `curl` or a script, are not affected. Browsers older than 2023 send no
`Sec-Fetch-Site`; for them, the API compares the `Origin` header with `Host`, so a reverse proxy in
front of such users must pass the original `Host` on (nginx: `proxy_set_header Host $host;`).

## Rate limits

Each client gets a budget of requests per minute, and a request over it is answered
`429 too_many_requests` with a `Retry-After` header saying how many seconds are left until the next
minute starts. There are two budgets:

- `RATE_LIMIT_AUTH` (default 30) for `/api/auth`, per client IP: signing in costs a call to Google
  and a database write, and no user is known yet. A sign-in takes two requests.
- `RATE_LIMIT_API` (default 300) for every request under `/api`, `/api/auth` included, per signed-in
  user, or per client IP for a request without a session. Users behind the same address (an
  office network) each have their own budget once signed in.

An IPv6 client is counted by its `/64` network, since one client usually holds a whole `/64`.
Behind a reverse proxy, set `TRUSTED_PROXIES`: otherwise every request seems to come from the
proxy, and all anonymous clients share one budget. The health probes (`/api/health`) and the UI's
own files are never limited.

The counters are in Redis, so every API instance using the same Redis shares them, and they survive
a restart. Each minute is a fixed window, so a client can make up to twice its budget across the
turn of a minute. If Redis cannot be reached, requests are let through rather than refused, and
the API logs the error. Set a limit to `0` to turn it off, for example when a proxy in front of the
API already limits requests. The API logs both limits at startup.

## Token encryption key

Generate it once with `openssl rand -base64 32` and keep it with your other secrets. It must stay the
same for the life of the database: with a different key, every stored provider token becomes
unreadable and every linked account has to be re-linked. Never commit it.
