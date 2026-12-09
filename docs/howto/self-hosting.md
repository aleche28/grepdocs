# Self-hosting GrepDocs

This guide runs GrepDocs on your own server, behind HTTPS, with Docker Compose. You need:

- A Linux server with Docker Engine 25 or later and the Compose plugin (`docker compose version`
  works),
  reachable from the internet on ports 80 and 443.
- A domain name, such as `docs.example.com`, with a DNS `A` (and `AAAA`, if the server has IPv6)
  record pointing at the server.
- A Google account, to create the OAuth client people sign in with.
- A GitHub account or organization, to own the GitHub App that GrepDocs reads repositories
  through.

GrepDocs runs as four containers: the app, Postgres, Redis, and Caddy, which gets a certificate
from Let's Encrypt and serves HTTPS. If you already run a reverse proxy, you can leave Caddy out
([below](#use-your-own-reverse-proxy)).

The examples use `docs.example.com`: replace it with your domain everywhere.

## 1. Download the files

```bash
mkdir grepdocs && cd grepdocs
curl -fsSL --remote-name-all \
  https://raw.githubusercontent.com/aleche28/grepdocs/main/deploy/{compose.yaml,Caddyfile,.env.example}
cp .env.example .env
chmod 600 .env
```

- `compose.yaml` defines the containers.
- `Caddyfile` configures Caddy.
- `.env` holds your settings and secrets. Compose reads it from the folder you run it in.

Compose names the containers, volumes and network after the project, `grepdocs`. If the server
also runs the GrepDocs development setup (`make infra-up`), that project has the same name: add
`COMPOSE_PROJECT_NAME=grepdocs-prod` to `.env`. Otherwise Compose takes over the development
containers, and the new Postgres starts on the development database.

## 2. Generate the secrets

```bash
openssl rand -hex 24     # POSTGRES_PASSWORD
openssl rand -base64 32  # TOKEN_ENCRYPTION_KEY
```

Put each value in `.env`. Set `GREPDOCS_DOMAIN` to your domain and `GREPDOCS_VERSION` to the
release you want to run, such as `0.1.0` (see the
[releases](https://github.com/aleche28/grepdocs/releases)).

`TOKEN_ENCRYPTION_KEY` encrypts the GitHub tokens that GrepDocs stores. **Back it up, and never
change it.** If you lose it or change it, the stored tokens can no longer be read, and every user
has to link their GitHub account again. A database backup is useless without it.

## 3. Create the Google OAuth client

People sign in to GrepDocs with Google.

1. Open the [Google Cloud console](https://console.cloud.google.com/), and create a project or
   pick one.
2. Go to **APIs & Services** → **OAuth consent screen** (also called **Google Auth Platform**), and
   set up the app name and support email.
3. Under **Audience**, choose who can sign in:
   - **Internal**, if you have Google Workspace and only its users will sign in.
   - **External** otherwise. Then **Publish app**: while the app is in *Testing*, only the test
     users you list can sign in. GrepDocs asks only for the user's email address and basic
     profile, so publishing needs no verification by Google.
4. Go to **Clients** (or **Credentials**) → **Create client** → **Web application**, and add this
   **Authorized redirect URI**:

   ```text
   https://docs.example.com/api/auth/google/callback
   ```

5. Copy the client ID and secret into `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` in `.env`.
   Copy the secret now: Google may show it only once.

## 4. Create the GitHub App

GrepDocs reads repositories through a GitHub App that you own. Users link their GitHub account
to it, and install it on the accounts and organizations whose repositories they want to read.

1. Open [GitHub → Settings → Developer settings → GitHub Apps](https://github.com/settings/apps)
   and click **New GitHub App**. To have an organization own the app, use the organization's
   settings instead.
2. Fill in the form:

   | Field | Value |
   | --- | --- |
   | GitHub App name | Any name that is unique on GitHub, such as `GrepDocs (Example Corp)` |
   | Homepage URL | `https://docs.example.com` |
   | Callback URL | `https://docs.example.com/api/accounts/github/callback` |
   | Expire user authorization tokens | Checked |
   | Request user authorization (OAuth) during installation | Checked |
   | Webhook → Active | Unchecked |
   | Repository permissions → Contents | Read and write |
   | Repository permissions → Metadata | Read-only |
   | Where can this GitHub App be installed? | **Any account**, unless every repository is owned by the account that owns the app |

   Leave every other permission at *No access*.
3. Click **Create GitHub App**. On its page, copy the **Client ID** into `GITHUB_CLIENT_ID`. Then
   click **Generate a new client secret** and copy the secret into `GITHUB_CLIENT_SECRET`.
4. Set `GITHUB_APP_SLUG` to the last part of the app's public page URL,
   `https://github.com/apps/<slug>`. GrepDocs uses it to link to the install page.

[Setting up the GitHub App](setup-github-app.md) explains each choice, and lists the errors you
might see when the app is not installed on an account.

## 5. Choose who can sign in

If you leave both lists empty, **any Google account can sign in** and use your GitHub App. Set at
least one of them in `.env`:

```bash
ALLOWED_EMAIL_DOMAINS=example.com
ALLOWED_EMAILS=ada@gmail.com,grace@gmail.com
```

Domains must match exactly. For example, `example.com` does not let in `eu.example.com`. See
[who can sign in](../configuration.md#who-can-sign-in) for the details.

## 6. Start GrepDocs

Check that your DNS record already points at the server, then run:

```bash
docker compose up -d
docker compose ps
```

The first start pulls the images, creates the database, and has Caddy request a certificate. After
a minute or so, every container should show `healthy` or `running`. Then check the instance:

```bash
curl https://docs.example.com/api/health/ready
```

It returns `200` when GrepDocs can reach Postgres and Redis. Open `https://docs.example.com` and
sign in with Google. Then go to the accounts page, link your GitHub account, install the app, and
track a repository.

If `https://docs.example.com` answers `502`, the app is not ready yet. If it does not become
ready, read its log: it names each missing or invalid setting and what is wrong with it.

```bash
docker compose logs grepdocs
```

## Configuration

`compose.yaml` sets the database, Redis, URL and proxy settings for you, and passes every other
setting in `.env` to GrepDocs. The [configuration reference](../configuration.md) describes every
setting that GrepDocs reads: to set one that `.env.example` does not list, add it to `.env`.

`.env` values need no quotes. If a value contains `$`, wrap it in single quotes, or Compose tries
to substitute a variable.

## Upgrading

GrepDocs updates its database by itself when a new version starts. These database migrations only
go forward, so **back up the database first** (see the next section). Then:

1. Read the [release notes](https://github.com/aleche28/grepdocs/releases) of every version from
   yours to the new one. A change that you must act on is marked **BREAKING CHANGE**, along with
   what to do.
2. Download `compose.yaml`, `Caddyfile` and `.env.example` again from the release's tag (step 1,
   with `main` replaced by the tag, such as `v0.2.0`). Then compare `.env.example` with your `.env`
   for new settings.
3. Set `GREPDOCS_VERSION` in `.env` to the new version, then run:

   ```bash
   docker compose pull
   docker compose up -d
   ```

Before 1.0, a minor version tag such as `0.1` only moves to versions without breaking changes.
Setting `GREPDOCS_VERSION=0.1` therefore gets you fixes on every `pull`, and never a change you
would have to act on.

An older image refuses to start on a database that a newer version has migrated. To go back to an
older version, restore the backup you took before upgrading. If a migration fails partway, the
app stops at startup and its log says how to recover; see
[database migrations](database-migrations.md#a-dirty-database).

To apply migrations as a separate step instead, set `MIGRATE_ON_STARTUP=false` in `.env`, and run
this before starting each new version:

```bash
docker compose run --rm grepdocs migrate
```

### Postgres versions

`compose.yaml` pins Postgres 18. Updates within 18 arrive with a new `compose.yaml`. Moving to a new
major version means dumping the database, starting an empty one on the new version, and restoring
the dump into it. Do not change the major version in place: the new Postgres cannot read the old
data folder.

## Backups

Postgres holds everything that matters: users, linked accounts, tracked repositories, and the
documents synced from them. Back it up together with `.env`. Redis holds only sessions and rate
limit counters, and Caddy renews its certificates itself, so neither needs a backup.

```bash
docker compose exec -T postgres pg_dump -U grepdocs -Fc grepdocs > grepdocs-$(date +%F).dump
```

Run it every day from cron, and copy the dumps off the server. `docker compose` finds
`compose.yaml` and `.env` only in the folder it runs in, so the cron line changes to the folder from
step 1 first (here `~/grepdocs`). Cron needs `%` written as `\%`:

```text
15 3 * * * cd "$HOME/grepdocs" && mkdir -p backups && docker compose exec -T postgres pg_dump -U grepdocs -Fc grepdocs > backups/grepdocs-$(date +\%F).dump
```

To restore a dump into a running instance:

```bash
docker compose stop grepdocs
docker compose exec -T postgres pg_restore -U grepdocs -d grepdocs --clean --if-exists < grepdocs-2026-12-08.dump
docker compose start grepdocs
```

Restore with the same `TOKEN_ENCRYPTION_KEY`, or users will have to link their GitHub accounts
again.

## Use your own reverse proxy

If nginx, Traefik or another proxy already serves HTTPS on the server, use it instead of Caddy:

1. Remove `COMPOSE_PROFILES=caddy` from `.env`.
2. Publish the app's port on the loopback only, in a `compose.override.yaml` next to
   `compose.yaml`. Compose reads that file too, and it survives replacing `compose.yaml` when you
   upgrade.

   ```yaml
   services:
     grepdocs:
       ports:
         - "127.0.0.1:3000:3000"
   ```

3. Point your proxy at `http://127.0.0.1:3000` for `docs.example.com`. The proxy must pass the
   original `Host` header, and append the client's address to `X-Forwarded-For`. For example, in
   nginx:

   ```nginx
   location / {
       proxy_pass http://127.0.0.1:3000;
       proxy_set_header Host $host;
       proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
       proxy_set_header X-Forwarded-Proto $scheme;
   }
   ```

The proxy's connections reach the app from the Docker network's gateway, inside `GREPDOCS_SUBNET`,
which `TRUSTED_PROXIES` already trusts. Publish the port on `127.0.0.1` only, never on every
address: otherwise clients can reach the app without going through the proxy. If your proxy runs
in a container, attach it to the project's network instead (`grepdocs_default`, or
`<COMPOSE_PROJECT_NAME>_default` if you set one), and point it at
`http://grepdocs:3000`. See [running behind a reverse proxy](../configuration.md#running-behind-a-reverse-proxy)
for how the app decides which client address to use.

GrepDocs needs HTTPS: the image sets `ENV=production`, which makes browsers send the session cookie
only over HTTPS.

## Without Compose

The image is `ghcr.io/aleche28/grepdocs`. It listens on port 3000, runs as a non-root user, and
needs Postgres and Redis. Two things to watch for when you run it some other way:

- `docker run --env-file` does not strip quotes: `DATABASE_URL="postgres://…"` reaches the app with
  the quotes, and the app cannot connect. Write the values in that file without quotes.
- In a container, `localhost` is the container itself. Point `DATABASE_URL` and `REDIS_ADDR` at the
  Postgres and Redis host names, not at `localhost`.

`grepdocs healthcheck` (the image's `HEALTHCHECK`) checks that the app is ready. For Kubernetes,
probe `/api/health/live` for liveness and `/api/health/ready` for readiness.

## Verify the image

Each release is signed with [cosign](https://docs.sigstore.dev/cosign/). The "Container image"
section of each [release's notes](https://github.com/aleche28/grepdocs/releases) gives the image's
digest and the `cosign verify` command that checks it.

## Troubleshooting

| Symptom | Cause |
| --- | --- |
| `docker compose up` stops with `required variable … is missing a value` | `GREPDOCS_VERSION`, `GREPDOCS_DOMAIN` or `POSTGRES_PASSWORD` is empty in `.env`. |
| On a server that also runs the development setup, the app logs `password authentication failed`, or the development Postgres and Redis containers were replaced | Both setups use the Compose project name `grepdocs`. Set `COMPOSE_PROJECT_NAME=grepdocs-prod` in `.env` ([step 1](#1-download-the-files)), start again, and run `make infra-up` to restore the development containers. |
| `Pool overlaps with other one on this address space` | Another Docker network already uses `172.31.250.0/24`. Set `GREPDOCS_SUBNET` in `.env` to a free range. |
| Caddy logs certificate errors, and HTTPS does not work | The DNS record does not point at the server yet, or ports 80 and 443 are closed. Caddy keeps retrying. |
| The site answers `502` for more than a minute | The app is not ready: read `docker compose logs grepdocs`. |
| `redirect_uri_mismatch` from Google | The OAuth client's redirect URI is not exactly `https://<GREPDOCS_DOMAIN>/api/auth/google/callback`. |
| GitHub shows a `redirect_uri` error | The app's Callback URL is not exactly `https://<GREPDOCS_DOMAIN>/api/accounts/github/callback`. |
| Google says the app is in testing, or "access blocked" | The consent screen is *External* and not published, and your account is not a test user. |
| The login page says your account is not allowed | Its email is not in `ALLOWED_EMAILS`, and its domain is not in `ALLOWED_EMAIL_DOMAINS`. |
| Signing in returns to the login page | The page is not served over HTTPS, so the browser drops the session cookie. |
| In a browser older than 2023, tracking a repository or unlinking an account fails with `403 cross_origin` | Your own proxy does not pass the original `Host` header. |
| Every user hits `429 too_many_requests` together | The app sees every client as the proxy: the proxy connects from outside `TRUSTED_PROXIES`. |
| Linked GitHub accounts fail after a restore or a move | `TOKEN_ENCRYPTION_KEY` differs from the one the tokens were stored with. |
