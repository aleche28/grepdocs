# Database migrations

Schema changes are SQL migrations in `src/api/database/migrations/`, run with
[golang-migrate](https://github.com/golang-migrate/migrate). The API binary embeds them and applies
the pending ones itself, so a release image upgrades its own database. The golang-migrate CLI is
only a development tool, behind `make migrate-*`.

## How the API applies them

- **At startup**, before it serves requests, the API applies every embedded migration the database
  doesn't have yet, and logs the result (`Database schema migrated from version 5 to 8`). Set
  `MIGRATE_ON_STARTUP=false` to turn this off ([configuration](../configuration.md)).
- **The version** is recorded in the `schema_migrations` table: one row, with the version and a
  `dirty` flag. The CLI and the API share it, so either can pick up where the other left off.
- **Several instances starting at once** take turns: a Postgres advisory lock lets one migrate
  while the others wait (up to a minute), then find nothing left to do.
- **One transaction per file.** Each migration file is sent as one batch of statements, which
  Postgres runs in a single transaction. A migration that fails leaves no change behind, but its
  version stays recorded as dirty (see [below](#a-dirty-database)).
- **The API refuses to start** on a database that is dirty, or newer than the binary (one a later
  GrepDocs has migrated, typically after rolling back to an older image). Each error says what to
  do.

## Writing a migration

```bash
make migrate-new NAME=create_foo
```

creates the next `NNNNNN_create_foo.up.sql` and `.down.sql` (agents follow
`.agents/skills/migration-generator/SKILL.md` instead). Then add the queries to
`src/api/database/queries.sql` and run `make sqlc-generate`: `sqlc.yaml` reads the migrations as its
schema.

Rules:

- **Never edit a migration that has been merged**: databases have already run it, and won't run
  it again. Add a new one (`000003` fixes `000002`).
- **Forward-only in releases.** Down files are for development; an operator never rolls back.
- **No `BEGIN`/`COMMIT`** in a file: it already runs in a transaction, and an explicit `COMMIT`
  would end it early, so a failure after it leaves the database half-migrated. For the same reason,
  avoid statements that cannot run inside a transaction, such as `CREATE INDEX CONCURRENTLY`.

## During development

- `make run` applies pending migrations when the API starts. `make migrate-up` applies them
  without starting it.
- `make migrate-down [COUNT=n]` rolls back with the CLI. The next `make run` applies them again:
  set `MIGRATE_ON_STARTUP=false` in `src/api/.env` while you work on a down migration.
- `make migrate-*` read `DATABASE_URL` from `src/api/.env` and need its `postgres://` URL form. The
  CLI is in the dev container, at the version pinned in `.devcontainer/Dockerfile`.
- See what was applied with `make run`'s log line, `go run . migrate version` from `src/api`, or:

  ```sql
  SELECT * FROM schema_migrations;
  ```

## The `migrate` command

The binary (and so the image, whose entrypoint it is) has a `migrate` command. It reads only
`DATABASE_URL`, so a migration job needs none of the other settings.

| Command                       | What it does                                                                               |
| ----------------------------- | ------------------------------------------------------------------------------------------ |
| `grepdocs migrate`            | Apply pending migrations, then exit.                                                       |
| `grepdocs migrate version`    | Print the schema version: `8`, `7 (dirty)` or `none`.                                      |
| `grepdocs migrate force <v>`  | Record version `<v>` as clean **without running anything**; `-1` records no version.      |
| `grepdocs help`               | Print the usage.                                                                           |

In the image, pass the command after the image name (`docker run --rm -e DATABASE_URL=… <image>
migrate version`), or after the service name with `docker compose run --rm`. From a checkout, run
`go run . migrate …` in `src/api`, which reads `src/api/.env` like `make run`.

To migrate as a separate step instead of at startup, for example when the API's database role
should not be allowed to change the schema: set `MIGRATE_ON_STARTUP=false` on the API, and run
`grepdocs migrate` with a role that may, before each new version starts (a compose service that
runs once, or a Kubernetes Job).

## A dirty database

Dirty means a migration started but did not complete: it failed, or the process was killed while
it ran. The API then refuses to start with an error like:

```
database is dirty at version 8: that migration did not complete. Check that the schema is still
at the version before it, then run "grepdocs migrate force 7" and start GrepDocs again
```

1. Find out why it failed: the log of the run that left it dirty has the database error.
2. Check the schema is still at the version before. Thanks to the transaction, it should be:
   the tables or columns that migration adds are not there.
3. Run the `force` command the error names. It only clears the flag and records the version
   before, so the migration runs again at the next start.
4. Fix the cause (often data the migration did not expect), then start GrepDocs again.

Never `force` the dirty version itself: that records a migration as applied when it never ran.
